package config

import "testing"

func TestLoad_RejectsMalformedIntegers(t *testing.T) {
	t.Setenv("MEDIASWARM_AGY_CONCURRENCY", "not-a-number")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for malformed MEDIASWARM_AGY_CONCURRENCY")
	}

	t.Setenv("MEDIASWARM_AGY_CONCURRENCY", "1")
	t.Setenv("MEDIASWARM_TELEGRAM_OWNER_ID", "abc")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for malformed MEDIASWARM_TELEGRAM_OWNER_ID")
	}
}
