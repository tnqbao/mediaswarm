package company

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrNotFound = errors.New("company not found")

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) EnsureSeeded(ctx context.Context, channelKeys ...string) error {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM companies`).Scan(&count); err != nil {
		return fmt.Errorf("count companies: %w", err)
	}

	if count > 0 {
		return nil
	}

	if len(channelKeys) == 0 {
		channelKeys = []string{"main"}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	compID := uuid.NewString()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin seed tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO companies (id, name, timezone, settings, status, created_at, updated_at) VALUES (?, 'MediaSwarm', 'UTC', '{}', 'paused', ?, ?)`,
		compID, now, now,
	)
	if err != nil {
		return fmt.Errorf("insert default company: %w", err)
	}

	if err := seedDepartments(ctx, tx, compID); err != nil {
		return err
	}

	if err := seedChannels(ctx, tx, compID, now, channelKeys); err != nil {
		return err
	}

	return tx.Commit()
}

func (r *Repository) GetCompany(ctx context.Context) (Company, error) {
	var c Company
	err := r.db.QueryRowContext(ctx, `SELECT id, name, timezone, status FROM companies LIMIT 1`).
		Scan(&c.ID, &c.Name, &c.Timezone, &c.Status)

	if errors.Is(err, sql.ErrNoRows) {
		return Company{}, ErrNotFound
	}

	if err != nil {
		return Company{}, fmt.Errorf("get company: %w", err)
	}

	return c, nil
}

func (r *Repository) UpdateStatus(ctx context.Context, id, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE companies SET status = ?, updated_at = ? WHERE id = ?`,
		status, now, id,
	)
	if err != nil {
		return fmt.Errorf("update company status: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}

	if affected == 0 {
		return ErrNotFound
	}

	return nil
}

type channelLocaleJSON struct {
	DisplayName     string   `json:"display_name,omitempty"`
	Platform        string   `json:"platform,omitempty"`
	ContentMode     string   `json:"content_mode,omitempty"`
	EditorialPrompt string   `json:"editorial_prompt,omitempty"`
	Tone            string   `json:"tone,omitempty"`
	Locale          string   `json:"locale,omitempty"`
	MediaType       string   `json:"media_type,omitempty"`
	AspectRatio     string   `json:"aspect_ratio,omitempty"`
	SourceURLs      []string `json:"source_urls,omitempty"`
}

type channelScheduleJSON struct {
	Timezone       string   `json:"timezone,omitempty"`
	PublishingMode string   `json:"publishing_mode,omitempty"`
	PostingTimes   []string `json:"posting_times,omitempty"`
}

func encodeChannelConfig(cfg ChannelConfig) (string, string, error) {
	cfg = cfg.WithDefaults()
	locBytes, err := json.Marshal(channelLocaleJSON{
		DisplayName:     cfg.DisplayName,
		Platform:        cfg.Platform,
		ContentMode:     cfg.ContentMode,
		EditorialPrompt: cfg.EditorialPrompt,
		Tone:            cfg.Tone,
		Locale:          cfg.Locale,
		MediaType:       cfg.MediaType,
		AspectRatio:     cfg.AspectRatio,
		SourceURLs:      cfg.SourceURLs,
	})
	if err != nil {
		return "", "", fmt.Errorf("marshal locale_config: %w", err)
	}

	schedBytes, err := json.Marshal(channelScheduleJSON{
		Timezone:       cfg.Timezone,
		PublishingMode: cfg.PublishingMode,
		PostingTimes:   cfg.PostingTimes,
	})
	if err != nil {
		return "", "", fmt.Errorf("marshal schedule_config: %w", err)
	}

	return string(locBytes), string(schedBytes), nil
}

func decodeChannelConfig(localeRaw, scheduleRaw string) ChannelConfig {
	var loc channelLocaleJSON
	var sched channelScheduleJSON
	_ = json.Unmarshal([]byte(localeRaw), &loc)
	_ = json.Unmarshal([]byte(scheduleRaw), &sched)

	return ChannelConfig{
		DisplayName:     loc.DisplayName,
		Platform:        loc.Platform,
		ContentMode:     loc.ContentMode,
		EditorialPrompt: loc.EditorialPrompt,
		Tone:            loc.Tone,
		Locale:          loc.Locale,
		MediaType:       loc.MediaType,
		AspectRatio:     loc.AspectRatio,
		SourceURLs:      loc.SourceURLs,
		Timezone:        sched.Timezone,
		PublishingMode:  sched.PublishingMode,
		PostingTimes:    sched.PostingTimes,
	}.WithDefaults()
}

func (r *Repository) ListChannels(ctx context.Context) ([]Channel, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, company_id, key, topic, locale_config, schedule_config, daily_target, enabled FROM channels ORDER BY key ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	defer rows.Close()

	var out []Channel
	for rows.Next() {
		var ch Channel
		var localeRaw, schedRaw string
		var enabled int
		if err := rows.Scan(&ch.ID, &ch.CompanyID, &ch.Key, &ch.Topic, &localeRaw, &schedRaw, &ch.DailyTarget, &enabled); err != nil {
			return nil, fmt.Errorf("scan channel: %w", err)
		}

		ch.Enabled = enabled == 1
		ch.Config = decodeChannelConfig(localeRaw, schedRaw)
		out = append(out, ch)
	}

	return out, rows.Err()
}

func (r *Repository) GetChannel(ctx context.Context, id string) (Channel, error) {
	var ch Channel
	var localeRaw, schedRaw string
	var enabled int

	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, company_id, key, topic, locale_config, schedule_config, daily_target, enabled FROM channels WHERE id = ?`,
		id,
	).Scan(&ch.ID, &ch.CompanyID, &ch.Key, &ch.Topic, &localeRaw, &schedRaw, &ch.DailyTarget, &enabled)

	if errors.Is(err, sql.ErrNoRows) {
		return Channel{}, ErrNotFound
	}

	if err != nil {
		return Channel{}, fmt.Errorf("get channel: %w", err)
	}

	ch.Enabled = enabled == 1
	ch.Config = decodeChannelConfig(localeRaw, schedRaw)
	return ch, nil
}

func (r *Repository) CreateChannel(ctx context.Context, input CreateChannelInput) (Channel, error) {
	key := strings.TrimSpace(input.Key)
	if key == "" {
		return Channel{}, fmt.Errorf("%w: channel key is required", ErrInvalidInput)
	}

	topic := strings.TrimSpace(input.Topic)
	if topic == "" {
		topic = "Editorial channel " + key
	}

	dailyTarget := input.DailyTarget
	if dailyTarget <= 0 {
		dailyTarget = 1
	}

	cfg := input.Config.WithDefaults()
	if err := cfg.Validate(); err != nil {
		return Channel{}, err
	}

	comp, err := r.GetCompany(ctx)
	if err != nil {
		return Channel{}, err
	}

	locJSON, schedJSON, err := encodeChannelConfig(cfg)
	if err != nil {
		return Channel{}, err
	}

	enabled := 1
	if input.Enabled != nil && !*input.Enabled {
		enabled = 0
	}

	id := uuid.NewString()
	now := time.Now().UTC().Format(time.RFC3339)

	_, err = r.db.ExecContext(
		ctx,
		`INSERT INTO channels (id, company_id, key, topic, locale_config, schedule_config, daily_target, enabled, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, comp.ID, key, topic, locJSON, schedJSON, dailyTarget, enabled, now, now,
	)
	if err != nil {
		return Channel{}, fmt.Errorf("create channel: %w", err)
	}

	return r.GetChannel(ctx, id)
}

func (r *Repository) UpdateChannel(ctx context.Context, id string, input UpdateChannelInput) (Channel, error) {
	ch, err := r.GetChannel(ctx, id)
	if err != nil {
		return Channel{}, err
	}

	if input.Topic != nil {
		topic := strings.TrimSpace(*input.Topic)
		if topic == "" {
			return Channel{}, fmt.Errorf("%w: topic cannot be empty", ErrInvalidInput)
		}
		ch.Topic = topic
	}

	if input.DailyTarget != nil {
		if *input.DailyTarget <= 0 {
			return Channel{}, fmt.Errorf("%w: daily_target must be positive", ErrInvalidInput)
		}
		ch.DailyTarget = *input.DailyTarget
	}

	if input.Enabled != nil {
		ch.Enabled = *input.Enabled
	}

	if input.Config != nil {
		cfg := input.Config.WithDefaults()
		if err := cfg.Validate(); err != nil {
			return Channel{}, err
		}
		ch.Config = cfg
	}

	locJSON, schedJSON, err := encodeChannelConfig(ch.Config)
	if err != nil {
		return Channel{}, err
	}

	enabled := 0
	if ch.Enabled {
		enabled = 1
	}

	now := time.Now().UTC().Format(time.RFC3339)
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE channels SET topic = ?, locale_config = ?, schedule_config = ?, daily_target = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		ch.Topic, locJSON, schedJSON, ch.DailyTarget, enabled, now, id,
	)
	if err != nil {
		return Channel{}, fmt.Errorf("update channel: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return Channel{}, fmt.Errorf("update channel rows affected: %w", err)
	}

	if affected == 0 {
		return Channel{}, ErrNotFound
	}

	return r.GetChannel(ctx, id)
}

func (r *Repository) DeleteChannel(ctx context.Context, id string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete channel tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, _ = tx.ExecContext(ctx, `DELETE FROM channel_connections WHERE channel_id = ?`, id)
	_, _ = tx.ExecContext(ctx, `DELETE FROM daily_runs WHERE channel_id = ?`, id)

	res, err := tx.ExecContext(ctx, `DELETE FROM channels WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete channel rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}

	return tx.Commit()
}

func seedDepartments(ctx context.Context, tx *sql.Tx, compID string) error {
	depts := []struct{ key, name string }{
		{"research", "Research"},
		{"creative", "Creative"},
		{"production", "Production"},
		{"qc", "Quality Control"},
		{"publishing", "Publishing"},
		{"growth", "Growth"},
	}

	for _, d := range depts {
		_, err := tx.ExecContext(
			ctx,
			`INSERT INTO departments (id, company_id, key, name) VALUES (?, ?, ?, ?)`,
			uuid.NewString(), compID, d.key, d.name,
		)
		if err != nil {
			return fmt.Errorf("seed department %s: %w", d.key, err)
		}
	}

	return nil
}

func seedChannels(ctx context.Context, tx *sql.Tx, compID, now string, keys []string) error {
	for _, key := range keys {
		_, err := tx.ExecContext(
			ctx,
			`INSERT INTO channels (id, company_id, key, topic, locale_config, schedule_config, daily_target, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, '{}', '{}', 1, 1, ?, ?)`,
			uuid.NewString(), compID, key, "Editorial channel "+key, now, now,
		)
		if err != nil {
			return fmt.Errorf("seed channel %s: %w", key, err)
		}
	}

	return nil
}
