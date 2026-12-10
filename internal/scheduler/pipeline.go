package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/approval"
	"github.com/tnqbao/mediaswarm/internal/production"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/publishing"
	"github.com/tnqbao/mediaswarm/internal/research"
	"github.com/tnqbao/mediaswarm/internal/task"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type Pipeline struct {
	db         *sql.DB
	workflows  *workflow.Service
	research   *research.Service
	intel      provider.IntelligenceProvider
	production *production.Service
	approvals  *approval.Service
	publishing *publishing.Service
	queue      *task.Queue
	feedURLs   []string
}

func NewPipeline(
	db *sql.DB,
	workflows *workflow.Service,
	resSvc *research.Service,
	intel provider.IntelligenceProvider,
	prodSvc *production.Service,
	apprSvc *approval.Service,
	pubSvc *publishing.Service,
	queue *task.Queue,
	feedURLs []string,
) *Pipeline {
	if len(feedURLs) == 0 {
		feedURLs = []string{"https://feeds.bbci.co.uk/news/technology/rss.xml"}
	}

	return &Pipeline{
		db:         db,
		workflows:  workflows,
		research:   resSvc,
		intel:      intel,
		production: prodSvc,
		approvals:  apprSvc,
		publishing: pubSvc,
		queue:      queue,
		feedURLs:   feedURLs,
	}
}

func (p *Pipeline) Handlers() map[string]TaskHandler {
	return map[string]TaskHandler{
		"research":  p.handleResearch,
		"produce":   p.handleProduce,
		"publish":   p.handlePublish,
		"reconcile": p.handleReconcile,
		"insights":  p.handleInsights,
	}
}

func (p *Pipeline) OnApproved(ctx context.Context, gate, workflowID, _ string) error {
	if gate == "gate1" {
		_, err := p.queue.Enqueue(ctx, workflowID, nil, "produce", 8, time.Now().UTC())
		return err
	}

	if gate == "gate2" {
		_, err := p.queue.Enqueue(ctx, workflowID, nil, "publish", 10, time.Now().UTC())
		return err
	}

	return nil
}

func (p *Pipeline) handleResearch(ctx context.Context, t task.Task) error {
	wf, err := p.workflows.GetWorkflow(ctx, t.WorkflowID)
	if err != nil {
		return err
	}

	prompt := fmt.Sprintf(`Return ONLY valid JSON with fields "title", "caption", "image_prompt" for channel %s. Write a short editorial Facebook caption and an English visual prompt.`, wf.ChannelID)
	res, err := p.intel.Execute(ctx, provider.AgentRequest{Prompt: prompt})
	if err != nil {
		return err
	}

	var brief struct {
		Title       string `json:"title"`
		Caption     string `json:"caption"`
		ImagePrompt string `json:"image_prompt"`
	}
	if err := json.Unmarshal([]byte(res.Text), &brief); err != nil {
		return provider.NewError("antigravity", provider.ErrUpstreamChanged, "invalid proposal JSON from agent", err)
	}

	propRev, err := p.research.Run(ctx, wf.ID, provider.ResearchRequest{
		FeedURLs: p.feedURLs,
		MaxItems: 3,
	}, research.Proposal{
		ChannelID: wf.ChannelID,
		Topic:     brief.Title,
		Angle:     brief.Caption,
		Format:    "photo",
		Locale:    "vi-VN",
		Rationale: brief.ImagePrompt,
	})
	if err != nil {
		return err
	}

	if p.approvals == nil {
		return nil
	}

	wf, _ = p.workflows.GetWorkflow(ctx, wf.ID)
	summary := fmt.Sprintf("Tiêu đề: %s\n\nCaption:\n%s", brief.Title, brief.Caption)
	return p.approvals.SendProposalApproval(ctx, wf, propRev, summary)
}

func (p *Pipeline) handleProduce(ctx context.Context, t task.Task) error {
	var propRevID, rawPayload string
	err := p.db.QueryRowContext(
		ctx,
		`SELECT id, payload_json FROM content_revisions WHERE workflow_id = ? AND kind = 'proposal' ORDER BY revision_no DESC LIMIT 1`,
		t.WorkflowID,
	).Scan(&propRevID, &rawPayload)
	if err != nil {
		return fmt.Errorf("load proposal revision: %w", err)
	}

	var prop struct {
		Topic      string   `json:"topic"`
		Angle      string   `json:"angle"`
		Locale     string   `json:"locale"`
		Rationale  string   `json:"rationale"`
		SourceRefs []string `json:"source_refs"`
	}
	if err := json.Unmarshal([]byte(rawPayload), &prop); err != nil {
		return fmt.Errorf("parse proposal revision: %w", err)
	}

	if len(prop.SourceRefs) == 0 {
		prop.SourceRefs = p.feedURLs
	}

	finalRev, qc, err := p.production.ProduceAndReview(ctx, t.WorkflowID, production.ContentBrief{
		ProposalRevisionID: propRevID,
		Title:              prop.Topic,
		Caption:            prop.Angle,
		Locale:             prop.Locale,
		MediaType:          provider.MediaImage,
		Prompt:             prop.Rationale,
		SourceRefs:         prop.SourceRefs,
	})
	if err != nil {
		return err
	}

	if !qc.Passed || p.approvals == nil {
		return nil
	}

	var artPath string
	_ = p.db.QueryRowContext(ctx, `SELECT storage_key FROM artifacts WHERE revision_id = ? ORDER BY created_at DESC LIMIT 1`, finalRev.ID).Scan(&artPath)

	wf, _ := p.workflows.GetWorkflow(ctx, t.WorkflowID)
	return p.approvals.SendFinalPreview(ctx, wf, finalRev, artPath, false, prop.Angle)
}

func (p *Pipeline) handlePublish(ctx context.Context, t task.Task) error {
	var finalRevID, rawPayload string
	err := p.db.QueryRowContext(
		ctx,
		`SELECT id, payload_json FROM content_revisions WHERE workflow_id = ? AND kind = 'final' ORDER BY revision_no DESC LIMIT 1`,
		t.WorkflowID,
	).Scan(&finalRevID, &rawPayload)
	if err != nil {
		return fmt.Errorf("load final revision: %w", err)
	}

	var payload struct {
		MediaType provider.MediaType `json:"media_type"`
	}
	_ = json.Unmarshal([]byte(rawPayload), &payload)
	isReel := payload.MediaType == provider.MediaTextToVideo || payload.MediaType == provider.MediaImageToVideo

	pub, err := p.publishing.PublishApproved(ctx, publishing.PublishInput{
		WorkflowID: t.WorkflowID,
		RevisionID: finalRevID,
		IsReel:     isReel,
	})
	if err != nil {
		return err
	}

	if strings.EqualFold(pub.State, "processing") {
		_, err = p.queue.Enqueue(ctx, t.WorkflowID, nil, "reconcile", 5, time.Now().UTC().Add(30*time.Second))
		return err
	}

	if strings.EqualFold(pub.State, "published") {
		_, err = p.queue.Enqueue(ctx, t.WorkflowID, nil, "insights", 1, time.Now().UTC().Add(5*time.Minute))
		return err
	}

	return nil
}

func (p *Pipeline) handleReconcile(ctx context.Context, t task.Task) error {
	pub, err := p.publishing.ReconcileByWorkflow(ctx, t.WorkflowID)
	if err != nil {
		return err
	}

	if strings.EqualFold(pub.State, "published") {
		_, err = p.queue.Enqueue(ctx, t.WorkflowID, nil, "insights", 1, time.Now().UTC().Add(5*time.Minute))
		return err
	}

	return nil
}

func (p *Pipeline) handleInsights(ctx context.Context, t task.Task) error {
	_, err := p.publishing.CollectInsightsByWorkflow(ctx, t.WorkflowID)
	return err
}
