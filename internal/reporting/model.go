package reporting

type InsightMetric struct {
	Metric      string   `json:"metric"`
	Value       *float64 `json:"value"`
	Period      string   `json:"period"`
	CollectedAt string   `json:"collected_at"`
}

type ChannelReport struct {
	ChannelID           string          `json:"channel_id"`
	ChannelKey          string          `json:"channel_key"`
	DailyTarget         int             `json:"daily_target"`
	WorkflowsCreated    int             `json:"workflows_created"`
	PendingApprovals    int             `json:"pending_approvals"`
	PublishedConfirmed  int             `json:"published_confirmed"`
	ProcessingOrUnknown int             `json:"processing_or_unknown"`
	FailedOrBlocked     int             `json:"failed_or_blocked"`
	Insights            []InsightMetric `json:"insights,omitempty"`
}

type UsageBucket struct {
	Provider      string   `json:"provider"`
	UsageType     string   `json:"usage_type"`
	Unit          string   `json:"unit"`
	MeasuredTotal *float64 `json:"measured_total"`
	UnknownCount  int      `json:"unknown_count"`
}

type DailyReport struct {
	ID             string          `json:"id,omitempty"`
	CompanyID      string          `json:"company_id"`
	CompanyStatus  string          `json:"company_status"`
	ReportType     string          `json:"report_type"`
	LocalDate      string          `json:"local_date"`
	Timezone       string          `json:"timezone"`
	WindowStartUTC string          `json:"window_start_utc"`
	WindowEndUTC   string          `json:"window_end_utc"`
	DeliveryStatus string          `json:"delivery_status,omitempty"`
	Channels       []ChannelReport `json:"channels"`
	Usage          []UsageBucket   `json:"usage"`
}
