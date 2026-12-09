package company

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
	api.GET("/company", ctrl.getCompany)
	api.POST("/company/pause", ctrl.pauseCompany)
	api.POST("/company/resume", ctrl.resumeCompany)
	api.GET("/channels", ctrl.listChannels)
}

func (ctrl *Controller) getCompany(c *gin.Context) {
	comp, err := ctrl.repo.GetCompany(c.Request.Context())
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "company not found"})
		return
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load company"})
		return
	}

	c.JSON(http.StatusOK, comp)
}

func (ctrl *Controller) pauseCompany(c *gin.Context) {
	ctrl.setStatus(c, "paused")
}

func (ctrl *Controller) resumeCompany(c *gin.Context) {
	ctrl.setStatus(c, "running")
}

func (ctrl *Controller) setStatus(c *gin.Context, status string) {
	comp, err := ctrl.repo.GetCompany(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load company"})
		return
	}

	if err := ctrl.repo.UpdateStatus(c.Request.Context(), comp.ID, status); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update company status"})
		return
	}

	comp.Status = status
	c.JSON(http.StatusOK, comp)
}

func (ctrl *Controller) listChannels(c *gin.Context) {
	channels, err := ctrl.repo.ListChannels(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list channels"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"channels": channels})
}
