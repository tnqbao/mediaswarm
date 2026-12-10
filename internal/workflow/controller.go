package workflow

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

type Controller struct {
	service *Service
}

func NewController(service *Service) *Controller {
	return &Controller{service: service}
}

func (ctrl *Controller) RegisterRoutes(api *gin.RouterGroup) {
	api.GET("/workflows", ctrl.listWorkflows)
	api.GET("/workflows/:id", ctrl.getWorkflow)
	api.POST("/workflows/:id/approvals", ctrl.recordApproval)
	api.GET("/events", ctrl.listEvents)
}

func (ctrl *Controller) listWorkflows(c *gin.Context) {
	workflows, err := ctrl.service.ListWorkflows(c.Request.Context(), 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list workflows"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"workflows": workflows})
}

func (ctrl *Controller) getWorkflow(c *gin.Context) {
	wf, err := ctrl.service.GetWorkflow(c.Request.Context(), c.Param("id"))
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "workflow not found"})
		return
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load workflow"})
		return
	}

	c.JSON(http.StatusOK, wf)
}

func (ctrl *Controller) recordApproval(c *gin.Context) {
	var input ApprovalInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}

	// Derive operator identity from authenticated context; reject unauthenticated requests.
	operatorID := c.GetString("operator_id")
	if operatorID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	input.OperatorID = operatorID

	wf, err := ctrl.service.RecordApproval(c.Request.Context(), c.Param("id"), input)
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "workflow or revision not found"})
		return
	}

	if errors.Is(err, ErrDigestMismatch) || errors.Is(err, ErrInvalidTransition) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}

	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "approval rejected"})
		return
	}

	c.JSON(http.StatusOK, wf)
}

func (ctrl *Controller) listEvents(c *gin.Context) {
	afterSeq, _ := strconv.ParseInt(c.Query("after"), 10, 64)
	events, err := ctrl.service.ListEvents(c.Request.Context(), afterSeq, 100)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list events"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"events": events})
}
