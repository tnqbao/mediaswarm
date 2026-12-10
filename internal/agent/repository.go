package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// EnsureSeeded idempotently adds the executive department and one logical agent per
// standard role on both fresh and upgraded databases without overwriting owner edits.
func (r *Repository) EnsureSeeded(ctx context.Context, companyID string) error {
	if strings.TrimSpace(companyID) == "" {
		return fmt.Errorf("company_id is required to seed agents")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin agent seed tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO departments (id, company_id, key, name) VALUES (?, ?, 'executive', 'Executive')`,
		uuid.NewString(), companyID,
	); err != nil {
		return fmt.Errorf("seed executive department: %w", err)
	}

	deptIDs := make(map[string]string)
	rows, err := tx.QueryContext(ctx, `SELECT id, key FROM departments WHERE company_id = ?`, companyID)
	if err != nil {
		return fmt.Errorf("load departments: %w", err)
	}
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			rows.Close()
			return fmt.Errorf("scan department: %w", err)
		}
		deptIDs[key] = id
	}
	rows.Close()

	roleOrder := []string{RoleCOO, RoleResearch, RoleCreative, RoleProduction, RoleQC, RolePublishing, RoleGrowth}
	for _, role := range roleOrder {
		spec := RoleRegistry[role]
		deptID, ok := deptIDs[spec.DepartmentKey]
		if !ok {
			continue
		}

		var count int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM agents a JOIN departments d ON d.id = a.department_id WHERE d.company_id = ? AND a.role = ?`,
			companyID, role,
		).Scan(&count); err != nil {
			return fmt.Errorf("check existing agent for role %s: %w", role, err)
		}
		if count > 0 {
			continue
		}

		capsJSON, _ := json.Marshal(spec.AllowedCaps)
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO agents (id, department_id, name, role, instructions_version, provider, capabilities, enabled, concurrency_limit, status, model, effort)
			 VALUES (?, ?, ?, ?, 'v1', ?, ?, 1, 1, 'idle', '', '')`,
			uuid.NewString(), deptID, spec.DefaultName, role, spec.Provider, string(capsJSON),
		); err != nil {
			return fmt.Errorf("seed agent %s: %w", role, err)
		}
	}

	return tx.Commit()
}

func (r *Repository) ListDepartments(ctx context.Context) ([]Department, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, company_id, key, name, manager_agent_id FROM departments ORDER BY key ASC`)
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}
	defer rows.Close()

	var out []Department
	for rows.Next() {
		var d Department
		if err := rows.Scan(&d.ID, &d.CompanyID, &d.Key, &d.Name, &d.ManagerAgentID); err != nil {
			return nil, fmt.Errorf("scan department: %w", err)
		}
		out = append(out, d)
	}

	return out, rows.Err()
}

func (r *Repository) ListAgents(ctx context.Context) ([]Agent, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT a.id, a.department_id, d.key, a.name, a.role, a.instructions_version, a.provider, a.model, a.effort, a.capabilities, a.enabled, a.concurrency_limit, a.status
		 FROM agents a JOIN departments d ON d.id = a.department_id ORDER BY a.role ASC, a.name ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	defer rows.Close()

	var out []Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}

	return out, rows.Err()
}

func (r *Repository) GetAgent(ctx context.Context, id string) (Agent, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT a.id, a.department_id, d.key, a.name, a.role, a.instructions_version, a.provider, a.model, a.effort, a.capabilities, a.enabled, a.concurrency_limit, a.status
		 FROM agents a JOIN departments d ON d.id = a.department_id WHERE a.id = ?`,
		id,
	)
	a, err := scanAgentRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, ErrNotFound
	}

	return a, err
}

func (r *Repository) GetAgentByRole(ctx context.Context, role string) (Agent, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT a.id, a.department_id, d.key, a.name, a.role, a.instructions_version, a.provider, a.model, a.effort, a.capabilities, a.enabled, a.concurrency_limit, a.status
		 FROM agents a JOIN departments d ON d.id = a.department_id WHERE a.role = ? ORDER BY a.enabled DESC, a.rowid ASC LIMIT 1`,
		role,
	)
	a, err := scanAgentRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, ErrNotFound
	}

	return a, err
}

func (r *Repository) CreateAgent(ctx context.Context, companyID string, input CreateAgentInput) (Agent, error) {
	conc := input.ConcurrencyLimit
	if conc == 0 {
		conc = 1
	}

	spec, caps, err := ValidateRoleAndCapabilities(input.Role, input.Capabilities, input.Effort, conc)
	if err != nil {
		return Agent{}, err
	}

	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = spec.DefaultName
	}

	var deptID string
	err = r.db.QueryRowContext(ctx, `SELECT id FROM departments WHERE company_id = ? AND key = ?`, companyID, spec.DepartmentKey).Scan(&deptID)
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, fmt.Errorf("%w: department %q not found", ErrInvalidConfig, spec.DepartmentKey)
	}
	if err != nil {
		return Agent{}, fmt.Errorf("lookup department: %w", err)
	}

	enabled := 1
	if input.Enabled != nil && !*input.Enabled {
		enabled = 0
	}

	id := uuid.NewString()
	capsJSON, _ := json.Marshal(caps)
	_, err = r.db.ExecContext(
		ctx,
		`INSERT INTO agents (id, department_id, name, role, instructions_version, provider, capabilities, enabled, concurrency_limit, status, model, effort)
		 VALUES (?, ?, ?, ?, 'v1', ?, ?, ?, ?, 'idle', ?, ?)`,
		id, deptID, name, input.Role, spec.Provider, string(capsJSON), enabled, conc, strings.TrimSpace(input.Model), strings.ToLower(strings.TrimSpace(input.Effort)),
	)
	if err != nil {
		return Agent{}, fmt.Errorf("insert agent: %w", err)
	}

	return r.GetAgent(ctx, id)
}

func (r *Repository) UpdateAgent(ctx context.Context, id string, input UpdateAgentInput) (Agent, error) {
	a, err := r.GetAgent(ctx, id)
	if err != nil {
		return Agent{}, err
	}

	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" {
			return Agent{}, fmt.Errorf("%w: name cannot be empty", ErrInvalidConfig)
		}
		a.Name = name
	}

	if input.Model != nil {
		a.Model = strings.TrimSpace(*input.Model)
	}

	if input.Effort != nil {
		a.Effort = strings.ToLower(strings.TrimSpace(*input.Effort))
	}

	if input.ConcurrencyLimit != nil {
		a.ConcurrencyLimit = *input.ConcurrencyLimit
	}

	if input.Enabled != nil {
		a.Enabled = *input.Enabled
	}

	capsToCheck := a.Capabilities
	if input.Capabilities != nil {
		capsToCheck = input.Capabilities
	}

	_, validCaps, err := ValidateRoleAndCapabilities(a.Role, capsToCheck, a.Effort, a.ConcurrencyLimit)
	if err != nil {
		return Agent{}, err
	}

	enabled := 0
	if a.Enabled {
		enabled = 1
	}
	capsJSON, _ := json.Marshal(validCaps)

	res, err := r.db.ExecContext(
		ctx,
		`UPDATE agents SET name = ?, model = ?, effort = ?, capabilities = ?, enabled = ?, concurrency_limit = ? WHERE id = ?`,
		a.Name, a.Model, a.Effort, string(capsJSON), enabled, a.ConcurrencyLimit, id,
	)
	if err != nil {
		return Agent{}, fmt.Errorf("update agent: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return Agent{}, ErrNotFound
	}

	return r.GetAgent(ctx, id)
}

func (r *Repository) RecordExecution(ctx context.Context, exec Execution) error {
	if exec.ID == "" {
		exec.ID = uuid.NewString()
	}
	if exec.StartedAt == "" {
		exec.StartedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if exec.CompletedAt == "" {
		exec.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	}

	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO agent_executions (id, task_id, workflow_id, agent_id, role, provider, model, effort, prompt_version, input_hash, status, duration_ms, error_class, started_at, completed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		exec.ID, exec.TaskID, exec.WorkflowID, exec.AgentID, exec.Role, exec.Provider, exec.Model, exec.Effort, exec.PromptVersion, exec.InputHash, exec.Status, exec.DurationMS, exec.ErrorClass, exec.StartedAt, exec.CompletedAt,
	)
	if err != nil {
		return fmt.Errorf("record agent execution: %w", err)
	}

	return nil
}

func (r *Repository) ListExecutions(ctx context.Context, limit int) ([]Execution, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, COALESCE(task_id,''), COALESCE(workflow_id,''), agent_id, role, provider, model, effort, prompt_version, input_hash, status, duration_ms, error_class, started_at, completed_at
		 FROM agent_executions ORDER BY started_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list agent executions: %w", err)
	}
	defer rows.Close()

	var out []Execution
	for rows.Next() {
		var e Execution
		if err := rows.Scan(&e.ID, &e.TaskID, &e.WorkflowID, &e.AgentID, &e.Role, &e.Provider, &e.Model, &e.Effort, &e.PromptVersion, &e.InputHash, &e.Status, &e.DurationMS, &e.ErrorClass, &e.StartedAt, &e.CompletedAt); err != nil {
			return nil, fmt.Errorf("scan agent execution: %w", err)
		}
		out = append(out, e)
	}

	return out, rows.Err()
}

func scanAgent(rows *sql.Rows) (Agent, error) {
	var a Agent
	var capsRaw string
	var enabled int
	if err := rows.Scan(&a.ID, &a.DepartmentID, &a.DepartmentKey, &a.Name, &a.Role, &a.InstructionsVersion, &a.Provider, &a.Model, &a.Effort, &capsRaw, &enabled, &a.ConcurrencyLimit, &a.Status); err != nil {
		return Agent{}, fmt.Errorf("scan agent: %w", err)
	}
	a.Enabled = enabled == 1
	_ = json.Unmarshal([]byte(capsRaw), &a.Capabilities)
	return a, nil
}

func scanAgentRow(row *sql.Row) (Agent, error) {
	var a Agent
	var capsRaw string
	var enabled int
	if err := row.Scan(&a.ID, &a.DepartmentID, &a.DepartmentKey, &a.Name, &a.Role, &a.InstructionsVersion, &a.Provider, &a.Model, &a.Effort, &capsRaw, &enabled, &a.ConcurrencyLimit, &a.Status); err != nil {
		return Agent{}, err
	}
	a.Enabled = enabled == 1
	_ = json.Unmarshal([]byte(capsRaw), &a.Capabilities)
	return a, nil
}
