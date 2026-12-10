package publishing

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

var (
	ErrNotFound           = errors.New("publishing record not found")
	ErrAlreadyPublished   = errors.New("workflow revision already has a publication record")
	ErrPageNotConnected   = errors.New("no Facebook Page connected for channel")
	ErrApprovalMismatch   = errors.New("revision is not the latest Gate 2 approved revision")
	ErrArtifactTampered   = errors.New("artifact hash does not match approved revision")
	ErrCaptionMismatch    = errors.New("caption does not match Gate 2 approved revision")
	ErrWrongPage          = errors.New("destination Page does not match channel connection")
	ErrIncompleteManifest = errors.New("approved revision manifest is missing mandatory fields")
	ErrPublishBlocked     = errors.New("publishing blocked: company paused or channel disabled")
	ErrScheduledInFuture  = errors.New("publication is scheduled for a future time")
	ErrScheduleExpired    = errors.New("publication schedule expired; explicit rescheduling required")
)

type Repository struct {
	db   *sql.DB
	aead cipher.AEAD
}

func NewRepository(db *sql.DB, masterKey []byte) (*Repository, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("publishing repository requires a 32-byte master key, got %d", len(masterKey))
	}

	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("init aes cipher: %w", err)
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init aes-gcm: %w", err)
	}

	return &Repository{db: db, aead: aead}, nil
}

func (r *Repository) CheckPublishAllowed(ctx context.Context, channelID string) error {
	var compStatus string
	var chEnabled int

	err := r.db.QueryRowContext(
		ctx,
		`SELECT co.status, ch.enabled FROM channels ch JOIN companies co ON co.id = ch.company_id WHERE ch.id = ?`,
		channelID,
	).Scan(&compStatus, &chEnabled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("check publish allowed: %w", err)
	}

	if compStatus != "running" || chEnabled != 1 {
		return ErrPublishBlocked
	}

	return nil
}

func (r *Repository) UpsertPageConnection(ctx context.Context, channelID, externalPageID, accessToken string, caps provider.Capabilities) (PageConnection, error) {
	sealedToken, err := r.encryptToken(accessToken)
	if err != nil {
		return PageConnection{}, err
	}

	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return PageConnection{}, fmt.Errorf("marshal capabilities: %w", err)
	}

	id := uuid.NewString()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return PageConnection{}, fmt.Errorf("begin page connection tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Keep channel -> Facebook Page mapping deterministic (one active Page per channel).
	if _, err := tx.ExecContext(ctx, `DELETE FROM channel_connections WHERE channel_id = ? AND platform = 'facebook' AND external_page_id != ?`, channelID, externalPageID); err != nil {
		return PageConnection{}, fmt.Errorf("clear previous channel page mapping: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO channel_connections (id, channel_id, platform, external_page_id, credential_ref, capability_snapshot)
		 VALUES (?, ?, 'facebook', ?, ?, ?)
		 ON CONFLICT (platform, external_page_id) DO UPDATE SET
		   channel_id = excluded.channel_id,
		   credential_ref = excluded.credential_ref,
		   capability_snapshot = excluded.capability_snapshot`,
		id, channelID, externalPageID, sealedToken, string(capsJSON),
	)
	if err != nil {
		return PageConnection{}, fmt.Errorf("upsert channel connection: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return PageConnection{}, fmt.Errorf("commit page connection: %w", err)
	}

	return r.GetPageByChannel(ctx, channelID)
}

func (r *Repository) GetPageByChannel(ctx context.Context, channelID string) (PageConnection, error) {
	var conn PageConnection
	var capsRaw string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, channel_id, platform, external_page_id, capability_snapshot
		 FROM channel_connections WHERE channel_id = ? AND platform = 'facebook' LIMIT 1`,
		channelID,
	).Scan(&conn.ID, &conn.ChannelID, &conn.Platform, &conn.ExternalPageID, &capsRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return PageConnection{}, ErrPageNotConnected
	}
	if err != nil {
		return PageConnection{}, fmt.Errorf("get page connection: %w", err)
	}

	_ = json.Unmarshal([]byte(capsRaw), &conn.Capabilities)
	return conn, nil
}

func (r *Repository) GetProviderChannel(ctx context.Context, channelID string) (provider.Channel, error) {
	var ch provider.Channel
	var sealedToken string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT channel_id, external_page_id, credential_ref
		 FROM channel_connections WHERE channel_id = ? AND platform = 'facebook' LIMIT 1`,
		channelID,
	).Scan(&ch.ID, &ch.ExternalPageID, &sealedToken)
	if errors.Is(err, sql.ErrNoRows) {
		return provider.Channel{}, ErrPageNotConnected
	}
	if err != nil {
		return provider.Channel{}, fmt.Errorf("load channel credentials: %w", err)
	}

	token, err := r.decryptToken(sealedToken)
	if err != nil {
		return provider.Channel{}, err
	}

	ch.AccessToken = token
	return ch, nil
}

func (r *Repository) ListPages(ctx context.Context) ([]PageConnection, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, channel_id, platform, external_page_id, capability_snapshot
		 FROM channel_connections WHERE platform = 'facebook' ORDER BY external_page_id ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list page connections: %w", err)
	}
	defer rows.Close()

	var out []PageConnection
	for rows.Next() {
		var conn PageConnection
		var capsRaw string
		if err := rows.Scan(&conn.ID, &conn.ChannelID, &conn.Platform, &conn.ExternalPageID, &capsRaw); err != nil {
			return nil, fmt.Errorf("scan page connection: %w", err)
		}
		_ = json.Unmarshal([]byte(capsRaw), &conn.Capabilities)
		out = append(out, conn)
	}

	return out, rows.Err()
}

func (r *Repository) LoadGate2Approved(ctx context.Context, workflowID, revisionID string) (ApprovedRevision, error) {
	var latestID string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id FROM content_revisions WHERE workflow_id = ? AND kind = 'final' ORDER BY revision_no DESC LIMIT 1`,
		workflowID,
	).Scan(&latestID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && latestID != revisionID) {
		return ApprovedRevision{}, ErrApprovalMismatch
	}
	if err != nil {
		return ApprovedRevision{}, fmt.Errorf("load latest final revision: %w", err)
	}

	var approved ApprovedRevision
	err = r.db.QueryRowContext(
		ctx,
		`SELECT r.id, r.payload_json, r.digest
		 FROM approvals a
		 JOIN content_revisions r ON r.id = a.revision_id
		 WHERE a.workflow_id = ? AND a.gate = 'gate2' AND a.decision = 'approve' AND a.revision_id = ? AND a.digest = r.digest
		 ORDER BY a.decided_at DESC LIMIT 1`,
		workflowID, revisionID,
	).Scan(&approved.RevisionID, &approved.PayloadJSON, &approved.Digest)
	if errors.Is(err, sql.ErrNoRows) {
		return ApprovedRevision{}, ErrApprovalMismatch
	}
	if err != nil {
		return ApprovedRevision{}, fmt.Errorf("load gate2 approval: %w", err)
	}

	artErr := r.db.QueryRowContext(
		ctx,
		`SELECT storage_key, sha256 FROM artifacts WHERE revision_id = ? ORDER BY created_at DESC LIMIT 1`,
		revisionID,
	).Scan(&approved.ArtifactPath, &approved.ArtifactSHA256)
	if artErr != nil && !errors.Is(artErr, sql.ErrNoRows) {
		return ApprovedRevision{}, fmt.Errorf("load approved artifact: %w", artErr)
	}

	return approved, nil
}

func (r *Repository) CreatePublicationAndAttempt(ctx context.Context, workflowID, revisionID, channelID, phase string) (Publication, string, error) {
	pubID := uuid.NewString()
	attemptID := uuid.NewString()
	now := time.Now().UTC().Format(time.RFC3339)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Publication{}, "", fmt.Errorf("begin publication tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO publications (id, workflow_id, final_revision_id, channel_id, state, remote_ids_json)
		 VALUES (?, ?, ?, ?, 'publishing', '{}')`,
		pubID, workflowID, revisionID, channelID,
	)
	if err != nil {
		return Publication{}, "", fmt.Errorf("%w: %v", ErrAlreadyPublished, err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO publication_attempts (id, publication_id, attempt_no, request_id, phase, outcome, created_at)
		 VALUES (?, ?, 1, ?, ?, 'in_flight', ?)`,
		attemptID, pubID, attemptID, phase, now,
	)
	if err != nil {
		return Publication{}, "", fmt.Errorf("insert publication attempt: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Publication{}, "", fmt.Errorf("commit publication tx: %w", err)
	}

	return Publication{
		ID:              pubID,
		WorkflowID:      workflowID,
		FinalRevisionID: revisionID,
		ChannelID:       channelID,
		State:           "publishing",
	}, attemptID, nil
}

func (r *Repository) UpdatePublicationResult(ctx context.Context, pubID, attemptID, state, remoteID, permalink, outcome string) error {
	remoteMeta, _ := json.Marshal(map[string]string{
		"remote_id": remoteID,
		"permalink": permalink,
	})

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update publication tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(
		ctx,
		`UPDATE publications SET state = ?, remote_ids_json = ? WHERE id = ?`,
		state, string(remoteMeta), pubID,
	)
	if err != nil {
		return fmt.Errorf("update publication: %w", err)
	}

	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrNotFound
	}

	if attemptID != "" {
		_, err = tx.ExecContext(
			ctx,
			`UPDATE publication_attempts SET remote_id = ?, outcome = ? WHERE id = ?`,
			remoteID, outcome, attemptID,
		)
		if err != nil {
			return fmt.Errorf("update publication attempt: %w", err)
		}
	}

	return tx.Commit()
}

// BeginPublicationAtomic persists the publication intent, attempt record, and workflow
// transition to PUBLISHING inside a single SQLite transaction before any external HTTP call.
func (r *Repository) BeginPublicationAtomic(ctx context.Context, wf workflow.Workflow, revisionID, channelID, phase string) (Publication, string, workflow.Workflow, error) {
	pubID := uuid.NewString()
	attemptID := uuid.NewString()
	now := time.Now().UTC().Format(time.RFC3339)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Publication{}, "", workflow.Workflow{}, fmt.Errorf("begin atomic publication tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO publications (id, workflow_id, final_revision_id, channel_id, state, remote_ids_json)
		 VALUES (?, ?, ?, ?, 'publishing', '{}')`,
		pubID, wf.ID, revisionID, channelID,
	)
	if err != nil {
		return Publication{}, "", workflow.Workflow{}, fmt.Errorf("%w: %v", ErrAlreadyPublished, err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO publication_attempts (id, publication_id, attempt_no, request_id, phase, outcome, created_at)
		 VALUES (?, ?, 1, ?, ?, 'in_flight', ?)`,
		attemptID, pubID, attemptID, phase, now,
	)
	if err != nil {
		return Publication{}, "", workflow.Workflow{}, fmt.Errorf("insert publication attempt: %w", err)
	}

	if wf.State == workflow.StateFinalApproved {
		wf, err = workflow.TransitionTx(ctx, tx, wf.ID, wf.Version, workflow.StateScheduled)
		if err != nil {
			return Publication{}, "", workflow.Workflow{}, fmt.Errorf("transition workflow to SCHEDULED: %w", err)
		}
	}

	wf, err = workflow.TransitionTx(ctx, tx, wf.ID, wf.Version, workflow.StatePublishing)
	if err != nil {
		return Publication{}, "", workflow.Workflow{}, fmt.Errorf("transition workflow to PUBLISHING: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Publication{}, "", workflow.Workflow{}, fmt.Errorf("commit atomic publication intent: %w", err)
	}

	return Publication{
		ID:              pubID,
		WorkflowID:      wf.ID,
		FinalRevisionID: revisionID,
		ChannelID:       channelID,
		State:           "publishing",
	}, attemptID, wf, nil
}

// CompletePublicationAtomic persists the publication outcome, preserves any previously known
// remote_id, updates the workflow state, and enqueues follow-up reconcile/insights tasks atomically.
func (r *Repository) CompletePublicationAtomic(ctx context.Context, wf workflow.Workflow, pubID, attemptID, state, remoteID, permalink, outcome string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin complete publication tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var prevRaw string
	if err := tx.QueryRowContext(ctx, `SELECT remote_ids_json FROM publications WHERE id = ?`, pubID).Scan(&prevRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("load existing publication remote_ids: %w", err)
	}

	var prev map[string]string
	_ = json.Unmarshal([]byte(prevRaw), &prev)
	if remoteID == "" && prev != nil {
		remoteID = prev["remote_id"]
	}
	if permalink == "" && prev != nil {
		permalink = prev["permalink"]
	}

	remoteMeta, _ := json.Marshal(map[string]string{
		"remote_id": remoteID,
		"permalink": permalink,
	})

	if _, err := tx.ExecContext(ctx, `UPDATE publications SET state = ?, remote_ids_json = ? WHERE id = ?`, state, string(remoteMeta), pubID); err != nil {
		return fmt.Errorf("update publication: %w", err)
	}

	if attemptID != "" {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE publication_attempts SET remote_id = COALESCE(NULLIF(?, ''), remote_id), outcome = ? WHERE id = ?`,
			remoteID, outcome, attemptID,
		); err != nil {
			return fmt.Errorf("update publication attempt: %w", err)
		}
	}

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	var nextWFState workflow.State
	switch state {
	case "published":
		nextWFState = workflow.StatePublished
	case "unknown":
		nextWFState = workflow.StatePublishUnknown
	case "failed":
		nextWFState = workflow.StateRetryWait
	}

	if nextWFState != "" && wf.ID != "" && wf.State != nextWFState {
		if _, err := workflow.TransitionTx(ctx, tx, wf.ID, wf.Version, nextWFState); err != nil {
			return fmt.Errorf("transition workflow to %s: %w", nextWFState, err)
		}
	}

	if state == "processing" && wf.ID != "" {
		if err := enqueueDedupTaskTx(ctx, tx, wf.ID, "reconcile", 5, now.Add(30*time.Second), nowStr, false); err != nil {
			return err
		}
	}

	if state == "published" && wf.ID != "" {
		if err := enqueueDedupTaskTx(ctx, tx, wf.ID, "insights", 1, now.Add(5*time.Minute), nowStr, true); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func enqueueDedupTaskTx(ctx context.Context, tx *sql.Tx, workflowID, taskType string, priority int, runAfter time.Time, nowStr string, blockIfRunning bool) error {
	query := `SELECT COUNT(1) FROM tasks WHERE workflow_id = ? AND type = ? AND status = 'queued'`
	if blockIfRunning {
		query = `SELECT COUNT(1) FROM tasks WHERE workflow_id = ? AND type = ? AND status IN ('queued', 'running')`
	}

	var existing int
	if err := tx.QueryRowContext(ctx, query, workflowID, taskType).Scan(&existing); err != nil {
		return fmt.Errorf("check duplicate %s task: %w", taskType, err)
	}

	if existing > 0 {
		return nil
	}

	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO tasks (id, workflow_id, agent_id, type, status, priority, attempts, run_after, created_at, updated_at)
		 VALUES (?, ?, NULL, ?, 'queued', ?, 0, ?, ?, ?)`,
		uuid.NewString(), workflowID, taskType, priority, runAfter.UTC().Format(time.RFC3339), nowStr, nowStr,
	)
	if err != nil {
		return fmt.Errorf("enqueue %s task: %w", taskType, err)
	}

	return nil
}

func (r *Repository) GetPublicationByWorkflow(ctx context.Context, workflowID string) (Publication, error) {
	var pubID string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id FROM publications WHERE workflow_id = ? ORDER BY rowid DESC LIMIT 1`,
		workflowID,
	).Scan(&pubID)
	if errors.Is(err, sql.ErrNoRows) {
		return Publication{}, ErrNotFound
	}
	if err != nil {
		return Publication{}, fmt.Errorf("lookup publication by workflow: %w", err)
	}

	return r.GetPublication(ctx, pubID)
}

func (r *Repository) GetPublication(ctx context.Context, pubID string) (Publication, error) {
	var pub Publication
	var remoteRaw string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, workflow_id, final_revision_id, channel_id, schedule_at, state, remote_ids_json
		 FROM publications WHERE id = ?`,
		pubID,
	).Scan(&pub.ID, &pub.WorkflowID, &pub.FinalRevisionID, &pub.ChannelID, &pub.ScheduleAt, &pub.State, &remoteRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return Publication{}, ErrNotFound
	}
	if err != nil {
		return Publication{}, fmt.Errorf("get publication: %w", err)
	}

	var meta struct {
		RemoteID  string `json:"remote_id"`
		Permalink string `json:"permalink"`
	}
	_ = json.Unmarshal([]byte(remoteRaw), &meta)
	pub.RemoteID = meta.RemoteID
	pub.Permalink = meta.Permalink

	return pub, nil
}

func (r *Repository) SaveInsights(ctx context.Context, pubID, channelID string, snap provider.InsightsSnapshot) ([]InsightRecord, error) {
	collected := snap.CollectedAt.UTC().Format(time.RFC3339)
	period := snap.Period
	if period == "" {
		period = "lifetime"
	}

	var records []InsightRecord
	for metric, val := range snap.Metrics {
		rec := InsightRecord{
			ID:            uuid.NewString(),
			PublicationID: pubID,
			ChannelID:     channelID,
			Metric:        metric,
			Value:         val,
			Period:        period,
			CollectedAt:   collected,
		}

		_, err := r.db.ExecContext(
			ctx,
			`INSERT INTO insights (id, publication_id, channel_id, metric, value, period, collected_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			rec.ID, rec.PublicationID, rec.ChannelID, rec.Metric, rec.Value, rec.Period, rec.CollectedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("insert insight %s: %w", metric, err)
		}

		records = append(records, rec)
	}

	return records, nil
}

func (r *Repository) encryptToken(plaintext string) (string, error) {
	nonce := make([]byte, r.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate token nonce: %w", err)
	}

	sealed := r.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (r *Repository) decryptToken(encoded string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("decode encrypted page token: %w", err)
	}

	nonceSize := r.aead.NonceSize()
	if len(raw) < nonceSize {
		return "", fmt.Errorf("corrupted encrypted page token")
	}

	plain, err := r.aead.Open(nil, raw[:nonceSize], raw[nonceSize:], nil)
	if err != nil {
		return "", fmt.Errorf("decrypt page token: %w", err)
	}

	return string(plain), nil
}
