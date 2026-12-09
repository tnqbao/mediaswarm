package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type ReadinessChecker interface {
	Ping(ctx context.Context) error
}

type Server struct {
	addr      string
	engine    *gin.Engine
	ready     ReadinessChecker
	company   *company.Store
	workflows *workflow.Service
	logger    *slog.Logger
}

func New(addr string, ready ReadinessChecker, comp *company.Store, wf *workflow.Service, logger *slog.Logger) *Server {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.Use(gin.Recovery(), requestIDMiddleware())

	s := &Server{
		addr:      addr,
		engine:    engine,
		ready:     ready,
		company:   comp,
		workflows: wf,
		logger:    logger,
	}

	s.registerRoutes()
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

func (s *Server) registerRoutes() {
	api := s.engine.Group("/api/v1")
	api.GET("/health/live", s.healthLive)
	api.GET("/health/ready", s.healthReady)

	if s.company != nil {
		api.GET("/company", s.getCompany)
		api.POST("/company/pause", s.pauseCompany)
		api.POST("/company/resume", s.resumeCompany)
		api.GET("/channels", s.listChannels)
	}

	if s.workflows != nil {
		api.GET("/workflows", s.listWorkflows)
		api.GET("/workflows/:id", s.getWorkflow)
		api.POST("/workflows/:id/approvals", s.recordApproval)
		api.GET("/events", s.listEvents)
	}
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

func (s *Server) getCompany(c *gin.Context) {
	comp, err := s.company.GetCompany(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, comp)
}

func (s *Server) pauseCompany(c *gin.Context) {
	comp, err := s.company.SetStatus(c.Request.Context(), "paused")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, comp)
}

func (s *Server) resumeCompany(c *gin.Context) {
	comp, err := s.company.SetStatus(c.Request.Context(), "running")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, comp)
}

func (s *Server) listChannels(c *gin.Context) {
	channels, err := s.company.ListChannels(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"channels": channels})
}

func (s *Server) listWorkflows(c *gin.Context) {
	workflows, err := s.workflows.ListWorkflows(c.Request.Context(), 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"workflows": workflows})
}

func (s *Server) getWorkflow(c *gin.Context) {
	wf, err := s.workflows.GetWorkflow(c.Request.Context(), c.Param("id"))
	if errors.Is(err, workflow.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "workflow not found"})
		return
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, wf)
}

func (s *Server) recordApproval(c *gin.Context) {
	var input workflow.ApprovalInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}

	wf, err := s.workflows.RecordApproval(c.Request.Context(), c.Param("id"), input)
	if errors.Is(err, workflow.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "workflow or revision not found"})
		return
	}

	if errors.Is(err, workflow.ErrDigestMismatch) || errors.Is(err, workflow.ErrInvalidTransition) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}

	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, wf)
}

func (s *Server) listEvents(c *gin.Context) {
	afterSeq, _ := strconv.ParseInt(c.Query("after"), 10, 64)
	events, err := s.workflows.ListEvents(c.Request.Context(), afterSeq, 100)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"events": events})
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
