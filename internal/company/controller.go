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
	api.POST("/channels", ctrl.createChannel)
	api.PATCH("/channels/:id", ctrl.updateChannel)
	api.DELETE("/channels/:id", ctrl.deleteChannel)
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

func (ctrl *Controller) createChannel(c *gin.Context) {
	var input CreateChannelInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	ch, err := ctrl.repo.CreateChannel(c.Request.Context(), input)
	if errors.Is(err, ErrInvalidInput) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create channel"})
		return
	}

	c.JSON(http.StatusCreated, ch)
}

func (ctrl *Controller) updateChannel(c *gin.Context) {
	var input UpdateChannelInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	ch, err := ctrl.repo.UpdateChannel(c.Request.Context(), c.Param("id"), input)
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "channel not found"})
		return
	}

	if errors.Is(err, ErrInvalidInput) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update channel"})
		return
	}

	c.JSON(http.StatusOK, ch)
}

func (ctrl *Controller) deleteChannel(c *gin.Context) {
	err := ctrl.repo.DeleteChannel(c.Request.Context(), c.Param("id"))
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "channel not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete channel"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
