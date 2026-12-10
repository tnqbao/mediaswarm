package company

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	ContentModeResearch = "research"
	ContentModeCreative = "creative"

	PublishingModeImmediate = "immediate"
	PublishingModeScheduled = "scheduled"
)

var (
	ErrInvalidInput = errors.New("invalid channel configuration")
)

type Company struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
	Status   string `json:"status"`
}

type ChannelConfig struct {
	DisplayName     string   `json:"display_name,omitempty"`
	Platform        string   `json:"platform,omitempty"`
	ContentMode     string   `json:"content_mode"`
	EditorialPrompt string   `json:"editorial_prompt,omitempty"`
	Tone            string   `json:"tone,omitempty"`
	Locale          string   `json:"locale"`
	MediaType       string   `json:"media_type"`
	AspectRatio     string   `json:"aspect_ratio"`
	SourceURLs      []string `json:"source_urls,omitempty"`
	Timezone        string   `json:"timezone"`
	PublishingMode  string   `json:"publishing_mode"`
	PostingTimes    []string `json:"posting_times,omitempty"`
	StyleRefPath    string   `json:"style_ref_path,omitempty"`
	StyleRefNote    string   `json:"style_ref_note,omitempty"`
}

type Channel struct {
	ID          string        `json:"id"`
	CompanyID   string        `json:"company_id"`
	Key         string        `json:"key"`
	Topic       string        `json:"topic"`
	DailyTarget int           `json:"daily_target"`
	Enabled     bool          `json:"enabled"`
	Config      ChannelConfig `json:"config"`
}

type CreateChannelInput struct {
	Key         string        `json:"key"`
	Topic       string        `json:"topic"`
	DailyTarget int           `json:"daily_target"`
	Enabled     *bool         `json:"enabled,omitempty"`
	Config      ChannelConfig `json:"config"`
}

type UpdateChannelInput struct {
	Topic       *string        `json:"topic,omitempty"`
	DailyTarget *int           `json:"daily_target,omitempty"`
	Enabled     *bool          `json:"enabled,omitempty"`
	Config      *ChannelConfig `json:"config,omitempty"`
}

func DefaultChannelConfig() ChannelConfig {
	return ChannelConfig{
		ContentMode:    ContentModeResearch,
		Locale:         "vi-VN",
		MediaType:      "image",
		AspectRatio:    "1:1",
		Timezone:       "UTC",
		PublishingMode: PublishingModeImmediate,
	}
}

func (c ChannelConfig) WithDefaults() ChannelConfig {
	def := DefaultChannelConfig()
	if strings.TrimSpace(c.ContentMode) == "" {
		c.ContentMode = def.ContentMode
	}

	if strings.TrimSpace(c.Locale) == "" {
		c.Locale = def.Locale
	}

	if strings.TrimSpace(c.MediaType) == "" {
		c.MediaType = def.MediaType
	}

	if strings.TrimSpace(c.AspectRatio) == "" {
		c.AspectRatio = def.AspectRatio
	}

	if strings.TrimSpace(c.Timezone) == "" {
		c.Timezone = def.Timezone
	}

	if strings.TrimSpace(c.PublishingMode) == "" {
		c.PublishingMode = def.PublishingMode
	}

	return c
}

func (c ChannelConfig) Validate() error {
	c = c.WithDefaults()

	if c.ContentMode != ContentModeResearch && c.ContentMode != ContentModeCreative {
		return fmt.Errorf("%w: content_mode must be research or creative", ErrInvalidInput)
	}

	switch c.MediaType {
	case "image", "text_to_video", "image_to_video":
	default:
		return fmt.Errorf("%w: unsupported media_type %q", ErrInvalidInput, c.MediaType)
	}

	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("%w: invalid timezone %q: %v", ErrInvalidInput, c.Timezone, err)
	}

	if c.PublishingMode != PublishingModeImmediate && c.PublishingMode != PublishingModeScheduled {
		return fmt.Errorf("%w: publishing_mode must be immediate or scheduled", ErrInvalidInput)
	}

	if c.PublishingMode == PublishingModeScheduled && len(c.PostingTimes) == 0 {
		return fmt.Errorf("%w: posting_times is required when publishing_mode is scheduled", ErrInvalidInput)
	}

	for _, slot := range c.PostingTimes {
		if _, err := time.Parse("15:04", strings.TrimSpace(slot)); err != nil {
			return fmt.Errorf("%w: invalid posting_time %q (expected HH:MM)", ErrInvalidInput, slot)
		}
	}

	return nil
}
