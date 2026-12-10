package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type ReadinessChecker interface {
	Ping(ctx context.Context) error
}

type RouteRegistrar interface {
	RegisterRoutes(api *gin.RouterGroup)
}

// AdminRouteRegistrar mounts routes under /admin, the path used by the muse2api Chrome extension.
type AdminRouteRegistrar interface {
	RegisterAdminRoutes(admin *gin.RouterGroup)
}

type Server struct {
	addr   string
	engine *gin.Engine
	ready  ReadinessChecker
	logger *slog.Logger
}

func New(addr string, adminToken string, ready ReadinessChecker, logger *slog.Logger, controllers ...RouteRegistrar) *Server {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.Use(gin.Recovery(), requestIDMiddleware())

	s := &Server{
		addr:   addr,
		engine: engine,
		ready:  ready,
		logger: logger,
	}

	s.engine.GET("/", s.serveAdminUI)

	api := s.engine.Group("/api/v1")
	api.GET("/health/live", s.healthLive)
	api.GET("/health/ready", s.healthReady)

	protected := api.Group("", OwnerAuth(adminToken))
	for _, ctrl := range controllers {
		if ctrl != nil {
			ctrl.RegisterRoutes(protected)
		}
	}

	return s
}

// MountAdmin registers /admin routes behind extension CORS and single-owner Bearer authentication.
func (s *Server) MountAdmin(adminToken string, registrars ...AdminRouteRegistrar) {
	admin := s.engine.Group("/admin", extensionCORS(), OwnerAuth(adminToken))
	admin.OPTIONS("/*path", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, reg := range registrars {
		if reg != nil {
			reg.RegisterAdminRoutes(admin)
		}
	}
}

// MountPublicAPI registers unauthenticated public callback routes (e.g. OAuth redirects protected by CSRF state) under /api/v1.
func (s *Server) MountPublicAPI(registrars ...RouteRegistrar) {
	api := s.engine.Group("/api/v1")
	for _, reg := range registrars {
		if reg != nil {
			reg.RegisterRoutes(api)
		}
	}
}

func (s *Server) Engine() *gin.Engine {
	return s.engine
}

func (s *Server) Start(ctx context.Context) error {
	httpSrv := &http.Server{
		Addr:              s.addr,
		Handler:           s.engine,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := httpSrv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("http server shutdown failed", "error", err)
		}
	}()

	s.logger.Info("mediaswarm http server listening", "addr", s.addr)

	err := httpSrv.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

func (s *Server) healthLive(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Server) healthReady(c *gin.Context) {
	if s.ready == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
		return
	}

	if err := s.ready.Ping(c.Request.Context()); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "ready"})
}

// extensionCORS only allows browser-extension origins and answers preflight before auth runs.
func extensionCORS() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if !strings.HasPrefix(origin, "chrome-extension://") {
			c.Next()
			return
		}

		h := c.Writer.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		h.Set("Vary", "Origin")

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := strings.TrimSpace(c.GetHeader("X-Request-ID"))
		if id == "" || len(id) > 128 {
			id = uuid.NewString()
		}

		c.Writer.Header().Set("X-Request-ID", id)
		c.Set("request_id", id)
		c.Next()
	}
}
