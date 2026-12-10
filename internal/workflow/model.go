package workflow

type Workflow struct {
	ID           string  `json:"id"`
	DailyRunID   *string `json:"daily_run_id,omitempty"`
	ChannelID    string  `json:"channel_id"`
	State        State   `json:"state"`
	Version      int     `json:"version"`
	NextActionAt *string `json:"next_action_at,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
}

type Revision struct {
	ID          string  `json:"id"`
	WorkflowID  string  `json:"workflow_id"`
	Kind        string  `json:"kind"`
	ParentID    *string `json:"parent_id,omitempty"`
	RevisionNo  int     `json:"revision_no"`
	PayloadJSON string  `json:"payload_json"`
	Digest      string  `json:"digest"`
	CreatedAt   string  `json:"created_at"`
}

type ApprovalInput struct {
	Gate       string `json:"gate"`
	RevisionID string `json:"revision_id"`
	Digest     string `json:"digest"`
	Decision   string `json:"decision"`
	OperatorID string `json:"-"`
	Reason     string `json:"reason"`
}

type Event struct {
	Sequence      int64  `json:"sequence"`
	AggregateType string `json:"aggregate_type"`
	AggregateID   string `json:"aggregate_id"`
	EventType     string `json:"event_type"`
	PayloadJSON   string `json:"payload_json"`
	CreatedAt     string `json:"created_at"`
}
