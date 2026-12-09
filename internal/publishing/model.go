package publishing

import "github.com/tnqbao/mediaswarm/internal/provider"

type PageConnection struct {
	ID             string                `json:"id"`
	ChannelID      string                `json:"channel_id"`
	Platform       string                `json:"platform"`
	ExternalPageID string                `json:"external_page_id"`
	Capabilities   provider.Capabilities `json:"capabilities"`
}

type Publication struct {
	ID              string  `json:"id"`
	WorkflowID      string  `json:"workflow_id"`
	FinalRevisionID string  `json:"final_revision_id"`
	ChannelID       string  `json:"channel_id"`
	ScheduleAt      *string `json:"schedule_at,omitempty"`
	State           string  `json:"state"`
	RemoteID        string  `json:"remote_id,omitempty"`
	Permalink       string  `json:"permalink,omitempty"`
}

type InsightRecord struct {
	ID            string   `json:"id"`
	PublicationID string   `json:"publication_id"`
	ChannelID     string   `json:"channel_id"`
	Metric        string   `json:"metric"`
	Value         *float64 `json:"value"`
	Period        string   `json:"period"`
	CollectedAt   string   `json:"collected_at"`
}

type ConnectPageInput struct {
	ChannelID      string `json:"channel_id"`
	ExternalPageID string `json:"external_page_id"`
	AccessToken    string `json:"access_token"`
}

type PublishInput struct {
	WorkflowID     string `json:"workflow_id"`
	RevisionID     string `json:"revision_id"`
	ExternalPageID string `json:"external_page_id,omitempty"`
	Caption        string `json:"caption"`
	MediaPath      string `json:"media_path"`
	IsReel         bool   `json:"is_reel"`
}

type ApprovedRevision struct {
	RevisionID     string
	PayloadJSON    string
	Digest         string
	ArtifactPath   string
	ArtifactSHA256 string
}
