package publishing

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type Controller struct {
	svc *Service
}

func NewController(svc *Service) *Controller {
	return &Controller{svc: svc}
}

func (ctl *Controller) RegisterRoutes(api *gin.RouterGroup) {
	api.POST("/publishing/pages", ctl.connectPage)
	api.GET("/publishing/pages", ctl.listPages)
	api.POST("/publishing/workflows/:id/publish", ctl.publishWorkflow)
	api.POST("/publishing/publications/:id/reconcile", ctl.reconcilePublication)
	api.POST("/publishing/publications/:id/insights", ctl.collectInsights)
}

func (ctl *Controller) connectPage(c *gin.Context) {
	var input ConnectPageInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}

	conn, err := ctl.svc.ConnectPage(c.Request.Context(), input)
	if err != nil {
		c.JSON(statusForErr(err), gin.H{"error": safeErrorMessage(err)})
		return
	}

	c.JSON(http.StatusOK, conn)
}

func (ctl *Controller) listPages(c *gin.Context) {
	pages, err := ctl.svc.ListPages(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list connected pages"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"data": pages})
}

func (ctl *Controller) publishWorkflow(c *gin.Context) {
	var input PublishInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}

	input.WorkflowID = c.Param("id")
	pub, err := ctl.svc.PublishApproved(c.Request.Context(), input)
	if err != nil {
		c.JSON(statusForErr(err), gin.H{"error": safeErrorMessage(err)})
		return
	}

	c.JSON(http.StatusOK, pub)
}

func (ctl *Controller) reconcilePublication(c *gin.Context) {
	pub, err := ctl.svc.ReconcilePublication(c.Request.Context(), c.Param("id"))
	if err != nil {
		c.JSON(statusForErr(err), gin.H{"error": safeErrorMessage(err)})
		return
	}

	c.JSON(http.StatusOK, pub)
}

func (ctl *Controller) collectInsights(c *gin.Context) {
	records, err := ctl.svc.CollectInsights(c.Request.Context(), c.Param("id"))
	if err != nil {
		c.JSON(statusForErr(err), gin.H{"error": safeErrorMessage(err)})
		return
	}

	c.JSON(http.StatusOK, gin.H{"data": records})
}

func statusForErr(err error) int {
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrPageNotConnected) {
		return http.StatusNotFound
	}

	if errors.Is(err, ErrAlreadyPublished) || errors.Is(err, ErrApprovalMismatch) || errors.Is(err, ErrArtifactTampered) || errors.Is(err, ErrCaptionMismatch) || errors.Is(err, ErrWrongPage) {
		return http.StatusConflict
	}

	var pErr *provider.ProviderError
	if errors.As(err, &pErr) {
		switch pErr.Class {
		case provider.ErrAuthRequired:
			return http.StatusUnauthorized
		case provider.ErrPermissionDenied:
			return http.StatusForbidden
		case provider.ErrInvalidInput:
			return http.StatusBadRequest
		case provider.ErrRateLimited:
			return http.StatusTooManyRequests
		default:
			return http.StatusBadGateway
		}
	}

	return http.StatusBadRequest
}

func safeErrorMessage(err error) string {
	var pErr *provider.ProviderError
	if errors.As(err, &pErr) {
		return pErr.Message
	}

	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrPageNotConnected) || errors.Is(err, ErrAlreadyPublished) || errors.Is(err, ErrApprovalMismatch) || errors.Is(err, ErrArtifactTampered) || errors.Is(err, ErrCaptionMismatch) || errors.Is(err, ErrWrongPage) {
		return err.Error()
	}

	return "publishing operation failed"
}
