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
