package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

type stubChecker struct {
	err error
}

func (s stubChecker) Ping(_ context.Context) error {
	return s.err
}

func TestHealthEndpoints(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	srv := New(":0", stubChecker{}, nil, nil, logger)

	liveReq := httptest.NewRequest(http.MethodGet, "/api/v1/health/live", nil)
	liveRec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(liveRec, liveReq)

	if liveRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for live, got %d", liveRec.Code)
	}

	readyReq := httptest.NewRequest(http.MethodGet, "/api/v1/health/ready", nil)
	readyRec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(readyRec, readyReq)

	if readyRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for ready, got %d", readyRec.Code)
	}

	unhealthy := New(":0", stubChecker{err: errors.New("db down")}, nil, nil, logger)
	failRec := httptest.NewRecorder()
	unhealthy.Engine().ServeHTTP(failRec, readyReq)

	if failRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when db down, got %d", failRec.Code)
	}
}
