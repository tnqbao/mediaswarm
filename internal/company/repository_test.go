package company

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/database"
)

func TestChannelCRUDAndConfigValidation(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "company.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	repo := NewRepository(db.SQL())
	if err := repo.EnsureSeeded(ctx, "main"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	creativeCh, err := repo.CreateChannel(ctx, CreateChannelInput{
		Key:         "night-stories",
		Topic:       "Late night reflections",
		DailyTarget: 2,
		Config: ChannelConfig{
			ContentMode:     ContentModeCreative,
			EditorialPrompt: "Write poetic Vietnamese reflections.",
			Tone:            "reflective",
			Locale:          "vi-VN",
			MediaType:       "text_to_image",
			AspectRatio:     "4:5",
			Timezone:        "Asia/Ho_Chi_Minh",
			PublishingMode:  PublishingModeScheduled,
			PostingTimes:    []string{"21:30"},
		},
	})
	if err != nil {
		t.Fatalf("create creative channel: %v", err)
	}

	if creativeCh.Config.ContentMode != ContentModeCreative || creativeCh.Config.Timezone != "Asia/Ho_Chi_Minh" {
		t.Fatalf("unexpected channel config: %+v", creativeCh.Config)
	}

	newTopic := "Midnight stories"
	updated, err := repo.UpdateChannel(ctx, creativeCh.ID, UpdateChannelInput{
		Topic: &newTopic,
	})
	if err != nil {
		t.Fatalf("update channel: %v", err)
	}

	if updated.Topic != newTopic || updated.Config.ContentMode != ContentModeCreative {
		t.Fatalf("expected updated topic with preserved config, got %+v", updated)
	}

	_, err = repo.CreateChannel(ctx, CreateChannelInput{
		Key: "bad-mode",
		Config: ChannelConfig{
			ContentMode: "invalid",
		},
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid content_mode, got %v", err)
	}

	_, err = repo.CreateChannel(ctx, CreateChannelInput{
		Key: "bad-schedule",
		Config: ChannelConfig{
			PublishingMode: PublishingModeScheduled,
		},
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when posting_times is empty for scheduled mode, got %v", err)
	}
}
