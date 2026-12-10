package analytics

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

type Controller struct {
	svc *Service
}

func NewController(svc *Service) *Controller {
	return &Controller{svc: svc}
}

func (ctrl *Controller) RegisterRoutes(api *gin.RouterGroup) {
	api.POST("/growth/analyze/:channel_id", ctrl.analyzeChannel)
	api.GET("/growth/recommendations", ctrl.listRecommendations)
	api.POST("/coo/plans", ctrl.proposeCOOPlan)
	api.GET("/coo/plans", ctrl.listCOOPlans)
	api.POST("/coo/plans/:id/review", ctrl.reviewCOOPlan)
}

func (ctrl *Controller) analyzeChannel(c *gin.Context) {
	var body struct {
		WindowDays int `json:"window_days"`
		MinSamples int `json:"min_samples"`
	}
	_ = c.ShouldBindJSON(&body)

	rec, err := ctrl.svc.AnalyzeChannel(c.Request.Context(), c.Param("channel_id"), body.WindowDays, body.MinSamples)
	if errors.Is(err, ErrInvalidEvidence) || errors.Is(err, ErrInvalidChange) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, rec)
}

func (ctrl *Controller) listRecommendations(c *gin.Context) {
	recs, err := ctrl.svc.ListRecommendations(c.Request.Context(), c.Query("channel_id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list recommendations"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"recommendations": recs})
}

func (ctrl *Controller) proposeCOOPlan(c *gin.Context) {
	var body struct {
		Date              string   `json:"date"`
		Timezone          string   `json:"timezone"`
		RecommendationIDs []string `json:"recommendation_ids"`
	}
	_ = c.ShouldBindJSON(&body)

	plan, err := ctrl.svc.ProposeCOOPlan(c.Request.Context(), body.Date, body.Timezone, body.RecommendationIDs)
	if errors.Is(err, ErrInvalidChange) || errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, plan)
}

func (ctrl *Controller) listCOOPlans(c *gin.Context) {
	plans, err := ctrl.svc.ListCOOPlans(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list COO plans"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"plans": plans})
}

func (ctrl *Controller) reviewCOOPlan(c *gin.Context) {
	var body struct {
		Digest   string `json:"digest"`
		Decision string `json:"decision"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	plan, err := ctrl.svc.ReviewAndApplyPlan(c.Request.Context(), c.Param("id"), body.Digest, body.Decision, "owner")
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "plan not found"})
		return
	}
	if errors.Is(err, ErrDigestMismatch) || errors.Is(err, ErrInvalidChange) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, plan)
}
