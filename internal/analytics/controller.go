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
