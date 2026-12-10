package budget

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

type Controller struct {
	repo *Repository
}

func NewController(repo *Repository) *Controller {
	return &Controller{repo: repo}
}

func (ctrl *Controller) RegisterRoutes(api *gin.RouterGroup) {
	api.GET("/budgets", ctrl.listLimits)
	api.PATCH("/budgets", ctrl.upsertLimit)
	api.GET("/usage", ctrl.queryUsage)
}

func (ctrl *Controller) listLimits(c *gin.Context) {
	limits, err := ctrl.repo.ListLimits(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list budget limits"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"limits": limits})
}

func (ctrl *Controller) upsertLimit(c *gin.Context) {
	var input UpsertLimitInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	limit, err := ctrl.repo.UpsertLimit(c.Request.Context(), input)
	if errors.Is(err, ErrInvalidLimit) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update budget limit"})
		return
	}

	c.JSON(http.StatusOK, limit)
}

func (ctrl *Controller) queryUsage(c *gin.Context) {
	records, err := ctrl.repo.QueryUsage(
		c.Request.Context(),
		c.Query("from"),
		c.Query("to"),
		c.Query("channel_id"),
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to query usage"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"usage": records})
}
