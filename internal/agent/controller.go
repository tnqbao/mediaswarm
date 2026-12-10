package agent

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/tnqbao/mediaswarm/internal/company"
)

type Controller struct {
	repo      *Repository
	companies *company.Repository
}

func NewController(repo *Repository, companies *company.Repository) *Controller {
	return &Controller{repo: repo, companies: companies}
}

func (ctrl *Controller) RegisterRoutes(api *gin.RouterGroup) {
	api.GET("/departments", ctrl.listDepartments)
	api.GET("/agents", ctrl.listAgents)
	api.POST("/agents", ctrl.createAgent)
	api.PATCH("/agents/:id", ctrl.updateAgent)
	api.GET("/agents/executions", ctrl.listExecutions)
	api.GET("/prompts/:key", ctrl.listPromptVersions)
	api.POST("/prompts/:key/versions", ctrl.createPromptVersion)
	api.POST("/prompts/:key/activate", ctrl.activatePromptVersion)
}

func (ctrl *Controller) listDepartments(c *gin.Context) {
	depts, err := ctrl.repo.ListDepartments(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list departments"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"departments": depts})
}

func (ctrl *Controller) listAgents(c *gin.Context) {
	agents, err := ctrl.repo.ListAgents(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list agents"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"agents": agents})
}

func (ctrl *Controller) createAgent(c *gin.Context) {
	var input CreateAgentInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	comp, err := ctrl.companies.GetCompany(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load company"})
		return
	}

	created, err := ctrl.repo.CreateAgent(c.Request.Context(), comp.ID, input)
	if errors.Is(err, ErrInvalidConfig) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create agent"})
		return
	}

	c.JSON(http.StatusCreated, created)
}

func (ctrl *Controller) updateAgent(c *gin.Context) {
	var input UpdateAgentInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	updated, err := ctrl.repo.UpdateAgent(c.Request.Context(), c.Param("id"), input)
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "agent not found"})
		return
	}
	if errors.Is(err, ErrInvalidConfig) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update agent"})
		return
	}

	c.JSON(http.StatusOK, updated)
}

func (ctrl *Controller) listExecutions(c *gin.Context) {
	execs, err := ctrl.repo.ListExecutions(c.Request.Context(), 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list executions"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"executions": execs})
}

func (ctrl *Controller) listPromptVersions(c *gin.Context) {
	versions, err := ctrl.repo.ListPromptVersions(c.Request.Context(), c.Param("key"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list prompt versions"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"versions": versions})
}

func (ctrl *Controller) createPromptVersion(c *gin.Context) {
	var body struct {
		Template      string `json:"template"`
		SchemaVersion string `json:"schema_version"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	pv, err := ctrl.repo.CreatePromptVersion(c.Request.Context(), c.Param("key"), body.Template, body.SchemaVersion, "owner")
	if errors.Is(err, ErrInvalidConfig) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create prompt version"})
		return
	}

	c.JSON(http.StatusCreated, pv)
}

func (ctrl *Controller) activatePromptVersion(c *gin.Context) {
	var body struct {
		Version int `json:"version"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Version < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "valid version number is required"})
		return
	}

	err := ctrl.repo.ActivatePromptVersion(c.Request.Context(), c.Param("key"), body.Version)
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "prompt version not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to activate prompt version"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"key": c.Param("key"), "active_version": body.Version})
}
