package agent

import (
	"errors"
	"fmt"
	"strings"
)

const (
	RoleCOO        = "coo"
	RoleResearch   = "research"
	RoleCreative   = "creative"
	RoleProduction = "production"
	RoleQC         = "qc"
	RolePublishing = "publishing"
	RoleGrowth     = "growth"
)

var (
	ErrNotFound      = errors.New("agent not found")
	ErrInvalidConfig = errors.New("invalid agent configuration")
	ErrAgentDisabled = errors.New("assigned agent is disabled")
)

type RoleSpec struct {
	DepartmentKey string
	DefaultName   string
	Provider      string
	AllowedCaps   []string
}

var RoleRegistry = map[string]RoleSpec{
	RoleCOO: {
		DepartmentKey: "executive",
		DefaultName:   "COO Coordinator",
		Provider:      "antigravity",
		AllowedCaps:   []string{"plan_propose", "daily_summary"},
	},
	RoleResearch: {
		DepartmentKey: "research",
		DefaultName:   "Research Analyst",
		Provider:      "antigravity",
		AllowedCaps:   []string{"rss_research", "proposal_draft"},
	},
	RoleCreative: {
		DepartmentKey: "creative",
		DefaultName:   "Creative Writer",
		Provider:      "antigravity",
		AllowedCaps:   []string{"creative_draft", "script_write"},
	},
	RoleProduction: {
		DepartmentKey: "production",
		DefaultName:   "Media Producer",
		Provider:      "muse",
		AllowedCaps:   []string{"media_generate", "ffmpeg_process"},
	},
	RoleQC: {
		DepartmentKey: "qc",
		DefaultName:   "Quality Reviewer",
		Provider:      "deterministic",
		AllowedCaps:   []string{"media_qc", "evidence_check"},
	},
	RolePublishing: {
		DepartmentKey: "publishing",
		DefaultName:   "Publishing Operator",
		Provider:      "facebook",
		AllowedCaps:   []string{"facebook_publish", "reconcile"},
	},
	RoleGrowth: {
		DepartmentKey: "growth",
		DefaultName:   "Growth Analyst",
		Provider:      "antigravity",
		AllowedCaps:   []string{"insights_read", "recommendation_propose"},
	},
}

type Department struct {
	ID             string  `json:"id"`
	CompanyID      string  `json:"company_id"`
	Key            string  `json:"key"`
	Name           string  `json:"name"`
	ManagerAgentID *string `json:"manager_agent_id,omitempty"`
}

type Agent struct {
	ID                  string   `json:"id"`
	DepartmentID        string   `json:"department_id"`
	DepartmentKey       string   `json:"department_key,omitempty"`
	Name                string   `json:"name"`
	Role                string   `json:"role"`
	InstructionsVersion string   `json:"instructions_version"`
	Provider            string   `json:"provider"`
	Model               string   `json:"model,omitempty"`
	Effort              string   `json:"effort,omitempty"`
	Capabilities        []string `json:"capabilities"`
	Enabled             bool     `json:"enabled"`
	ConcurrencyLimit    int      `json:"concurrency_limit"`
	Status              string   `json:"status"`
}

type Execution struct {
	ID            string `json:"id"`
	TaskID        string `json:"task_id,omitempty"`
	WorkflowID    string `json:"workflow_id,omitempty"`
	AgentID       string `json:"agent_id"`
	Role          string `json:"role"`
	Provider      string `json:"provider"`
	Model         string `json:"model,omitempty"`
	Effort        string `json:"effort,omitempty"`
	PromptVersion string `json:"prompt_version,omitempty"`
	InputHash     string `json:"input_hash,omitempty"`
	Status        string `json:"status"`
	DurationMS    int64  `json:"duration_ms"`
	ErrorClass    string `json:"error_class,omitempty"`
	StartedAt     string `json:"started_at"`
	CompletedAt   string `json:"completed_at"`
}

type CreateAgentInput struct {
	Name             string   `json:"name"`
	Role             string   `json:"role"`
	Model            string   `json:"model,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	Capabilities     []string `json:"capabilities,omitempty"`
	Enabled          *bool    `json:"enabled,omitempty"`
	ConcurrencyLimit int      `json:"concurrency_limit,omitempty"`
}

type UpdateAgentInput struct {
	Name             *string  `json:"name,omitempty"`
	Model            *string  `json:"model,omitempty"`
	Effort           *string  `json:"effort,omitempty"`
	Capabilities     []string `json:"capabilities,omitempty"`
	Enabled          *bool    `json:"enabled,omitempty"`
	ConcurrencyLimit *int     `json:"concurrency_limit,omitempty"`
}

func ValidateRoleAndCapabilities(role string, caps []string, effort string, conc int) (RoleSpec, []string, error) {
	spec, ok := RoleRegistry[strings.TrimSpace(role)]
	if !ok {
		return RoleSpec{}, nil, fmt.Errorf("%w: unsupported role %q", ErrInvalidConfig, role)
	}

	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "none", "low", "medium", "high", "xhigh", "max":
	default:
		return RoleSpec{}, nil, fmt.Errorf("%w: unsupported effort %q", ErrInvalidConfig, effort)
	}

	if conc < 1 || conc > 16 {
		return RoleSpec{}, nil, fmt.Errorf("%w: concurrency_limit must be between 1 and 16", ErrInvalidConfig)
	}

	if len(caps) == 0 {
		return spec, append([]string(nil), spec.AllowedCaps...), nil
	}

	allowed := make(map[string]struct{}, len(spec.AllowedCaps))
	for _, c := range spec.AllowedCaps {
		allowed[c] = struct{}{}
	}

	out := make([]string, 0, len(caps))
	for _, c := range caps {
		trimmed := strings.TrimSpace(c)
		if _, ok := allowed[trimmed]; !ok {
			return RoleSpec{}, nil, fmt.Errorf("%w: capability %q is not permitted for role %q", ErrInvalidConfig, trimmed, role)
		}
		out = append(out, trimmed)
	}

	return spec, out, nil
}
