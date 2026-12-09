package company

type Company struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
	Status   string `json:"status"`
}

type Channel struct {
	ID          string `json:"id"`
	CompanyID   string `json:"company_id"`
	Key         string `json:"key"`
	Topic       string `json:"topic"`
	DailyTarget int    `json:"daily_target"`
	Enabled     bool   `json:"enabled"`
}
