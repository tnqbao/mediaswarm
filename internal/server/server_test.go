package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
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

type stubAdmin struct{}

func (stubAdmin) RegisterAdminRoutes(admin *gin.RouterGroup) {
	admin.POST("/accounts", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
}

func TestAdminRoutesRequireOwnerTokenAndAllowExtensionPreflight(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := New(":0", "secret-admin-token", stubChecker{}, logger)
	srv.MountAdmin("secret-admin-token", stubAdmin{})

	preflight := httptest.NewRequest(http.MethodOptions, "/admin/accounts", nil)
	preflight.Header.Set("Origin", "chrome-extension://abcdef")
	preRec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(preRec, preflight)
	if preRec.Code != http.StatusNoContent || preRec.Header().Get("Access-Control-Allow-Origin") != "chrome-extension://abcdef" {
		t.Fatalf("expected extension preflight 204 with CORS, got %d %v", preRec.Code, preRec.Header())
	}

	web := httptest.NewRequest(http.MethodOptions, "/admin/accounts", nil)
	web.Header.Set("Origin", "https://evil.example")
	webRec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(webRec, web)
	if webRec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS must not be granted to web origins")
	}

	unauth := httptest.NewRequest(http.MethodPost, "/admin/accounts", nil)
	unRec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(unRec, unauth)
	if unRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", unRec.Code)
	}

	authed := httptest.NewRequest(http.MethodPost, "/admin/accounts", nil)
	authed.Header.Set("Authorization", "Bearer secret-admin-token")
	okRec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(okRec, authed)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with token, got %d", okRec.Code)
	}
}

func TestServerServesEmbeddedAdminUI(t *testing.T) {
	srv := New("127.0.0.1:0", "secret-admin-token", nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for embedded admin UI, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "MediaSwarm") {
		t.Fatal("expected embedded admin UI HTML content")
	}
}
