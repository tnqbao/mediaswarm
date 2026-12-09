package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

type stubChecker struct {
	err error
}

func (s stubChecker) Ping(_ context.Context) error {
	return s.err
}

type stubRoute struct{}

func (stubRoute) RegisterRoutes(api *gin.RouterGroup) {
	api.POST("/protected", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"operator": c.GetString("operator_id")})
	})
}

func TestHealthAndAuthEndpoints(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	srv := New(":0", "secret-admin-token", stubChecker{}, logger, stubRoute{})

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

	unhealthy := New(":0", "secret-admin-token", stubChecker{err: errors.New("db down")}, logger)
	failRec := httptest.NewRecorder()
	unhealthy.Engine().ServeHTTP(failRec, readyReq)

	if failRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when db down, got %d", failRec.Code)
	}

	// Unauthenticated protected request must be rejected with 401
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/protected", nil)
	unauthRec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(unauthRec, unauthReq)

	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated protected request, got %d", unauthRec.Code)
	}

	// Valid Bearer token succeeds
	authReq := httptest.NewRequest(http.MethodPost, "/api/v1/protected", nil)
	authReq.Header.Set("Authorization", "Bearer secret-admin-token")
	authRec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(authRec, authReq)

	if authRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authenticated request, got %d", authRec.Code)
	}
}
