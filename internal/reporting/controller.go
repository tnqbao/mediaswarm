package reporting

import (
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
	api.GET("/reports/daily", ctrl.getDailyReport)
	api.POST("/reports/daily", ctrl.createDailyReport)
}

func (ctrl *Controller) getDailyReport(c *gin.Context) {
	report, err := ctrl.svc.BuildDailyReport(c.Request.Context(), ReportTypeDailySummary, c.Query("date"), c.Query("tz"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, report)
}

func (ctrl *Controller) createDailyReport(c *gin.Context) {
	var body struct {
		Date       string `json:"date"`
		Timezone   string `json:"timezone"`
		ReportType string `json:"report_type"`
	}
	_ = c.ShouldBindJSON(&body)

	report, err := ctrl.svc.BuildDailyReport(c.Request.Context(), body.ReportType, body.Date, body.Timezone)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	saved, err := ctrl.svc.PersistSnapshot(c.Request.Context(), report)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to persist daily report"})
		return
	}

	c.JSON(http.StatusCreated, saved)
}
