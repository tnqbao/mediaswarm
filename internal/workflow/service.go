package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type Service struct {
	repo *Repository
}

func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}

func (s *Service) CreateWorkflow(ctx context.Context, channelID string, dailyRunID *string) (Workflow, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	wf := Workflow{
		ID:         uuid.NewString(),
		DailyRunID: dailyRunID,
		ChannelID:  channelID,
		State:      StatePlanned,
		Version:    1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	if err := s.repo.CreateWorkflow(ctx, wf); err != nil {
		return Workflow{}, err
	}

	return wf, nil
}

func (s *Service) GetWorkflow(ctx context.Context, id string) (Workflow, error) {
	return s.repo.GetWorkflow(ctx, id)
}

func (s *Service) ListWorkflows(ctx context.Context, limit int) ([]Workflow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	return s.repo.ListWorkflows(ctx, limit)
}

func (s *Service) Transition(ctx context.Context, workflowID string, expectedVersion int, to State) (Workflow, error) {
	if to == StateIdeaApproved || to == StateFinalApproved {
		return Workflow{}, ErrApprovalRequired
	}

	return s.repo.Transition(ctx, workflowID, expectedVersion, to)
}

func (s *Service) LatestRevisionByKind(ctx context.Context, workflowID, kind string) (Revision, error) {
	return s.repo.LatestRevisionByKind(ctx, workflowID, kind)
}

func (s *Service) CreateRevision(ctx context.Context, workflowID, kind string, parentID *string, payloadJSON string) (Revision, error) {
	sum := sha256.Sum256([]byte(payloadJSON))
	rev := Revision{
		ID:          uuid.NewString(),
		WorkflowID:  workflowID,
		Kind:        kind,
		ParentID:    parentID,
		PayloadJSON: payloadJSON,
		Digest:      hex.EncodeToString(sum[:]),
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}

	return s.repo.CreateRevisionAtomic(ctx, rev)
}

func (s *Service) RecordApproval(ctx context.Context, workflowID string, input ApprovalInput) (Workflow, error) {
	if input.OperatorID == "" {
		return Workflow{}, fmt.Errorf("authenticated operator identity is required")
	}

	nextState, err := resolveApprovalTargetState(input.Gate, input.Decision)
	if err != nil {
		return Workflow{}, err
	}

	return s.repo.RecordApproval(ctx, workflowID, input, nextState)
}

func (s *Service) ListEvents(ctx context.Context, afterSeq int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	return s.repo.ListEvents(ctx, afterSeq, limit)
}

func resolveApprovalTargetState(gate, decision string) (State, error) {
	if gate == "gate1" {
		switch decision {
		case "approve":
			return StateIdeaApproved, nil
		case "revise":
			return StateResearching, nil
		case "reject":
			return StateRejected, nil
		}
	}

	if gate == "gate2" {
		switch decision {
		case "approve":
			return StateFinalApproved, nil
		case "revise":
			return StateCreating, nil
		case "reject":
			return StateRejected, nil
		}
	}

	return "", fmt.Errorf("invalid gate %q or decision %q", gate, decision)
}
