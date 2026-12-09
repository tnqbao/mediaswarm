// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

type persistedMuseJob struct {
	ProviderJobID   string             `json:"provider_job_id"`
	ClientRequestID string             `json:"client_request_id,omitempty"`
	WorkflowID      string             `json:"workflow_id,omitempty"`
	RevisionID      string             `json:"revision_id,omitempty"`
	Type            provider.MediaType `json:"type"`
	Status          string             `json:"status"`
	StagedFile      string             `json:"staged_file,omitempty"`
	MIME            string             `json:"mime,omitempty"`
	Error           string             `json:"error,omitempty"`
	SubmittedAt     time.Time          `json:"submitted_at"`
	CompletedAt     *time.Time         `json:"completed_at,omitempty"`
}

func (j persistedMuseJob) toGenerationJob() provider.GenerationJob {
	var mediaURL string
	if j.StagedFile != "" {
		mediaURL = stagedScheme + j.ProviderJobID
	}

	return provider.GenerationJob{
		ProviderJobID: j.ProviderJobID,
		Status:        j.Status,
		MediaURL:      mediaURL,
		Error:         j.Error,
		SubmittedAt:   j.SubmittedAt,
		CompletedAt:   j.CompletedAt,
	}
}

func (d *BrowserDriver) loadAndReconcileJobs() error {
	entries, err := os.ReadDir(d.jobsDir)
	if err != nil {
		return fmt.Errorf("read muse jobs dir: %w", err)
	}

	now := time.Now().UTC()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		raw, readErr := os.ReadFile(filepath.Join(d.jobsDir, entry.Name()))
		if readErr != nil {
			continue
		}

		var rec persistedMuseJob
		if jsonErr := json.Unmarshal(raw, &rec); jsonErr != nil || rec.ProviderJobID == "" {
			continue
		}

		if rec.Status == "queued" || rec.Status == "running" {
			rec.Status = "failed"
			rec.Error = "OUTCOME_UNKNOWN: interrupted by server restart; reconcile manually before retrying"
			rec.CompletedAt = &now
			_ = d.writeJobFile(rec)
		}

		d.jobs[rec.ProviderJobID] = rec
		if rec.ClientRequestID != "" {
			d.byClientReq[rec.ClientRequestID] = rec.ProviderJobID
		}
	}

	return nil
}

func (d *BrowserDriver) markRunning(jobID string) {
	d.mu.Lock()
	rec, ok := d.jobs[jobID]
	if ok {
		rec.Status = "running"
		d.jobs[jobID] = rec
	}
	d.mu.Unlock()

	if ok {
		_ = d.writeJobFile(rec)
	}
}

func (d *BrowserDriver) failJob(jobID string, err error) {
	now := time.Now().UTC()
	d.mu.Lock()
	rec, ok := d.jobs[jobID]
	if ok {
		rec.Status = "failed"
		rec.Error = err.Error()
		rec.CompletedAt = &now
		d.jobs[jobID] = rec
	}
	d.mu.Unlock()

	if ok {
		_ = d.writeJobFile(rec)
	}
}

func (d *BrowserDriver) saveJob(rec persistedMuseJob) error {
	d.mu.Lock()
	d.jobs[rec.ProviderJobID] = rec
	if rec.ClientRequestID != "" {
		d.byClientReq[rec.ClientRequestID] = rec.ProviderJobID
	}
	d.mu.Unlock()

	return d.writeJobFile(rec)
}

func (d *BrowserDriver) writeJobFile(rec persistedMuseJob) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}

	target := filepath.Join(d.jobsDir, rec.ProviderJobID+".json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}

	return os.Rename(tmp, target)
}
