package reporting

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/company"
)

const (
	ReportTypeDailySummary = "daily_summary"
)

type Service struct {
	db        *sql.DB
	companies *company.Repository
}

func NewService(db *sql.DB, companies *company.Repository) *Service {
	return &Service{db: db, companies: companies}
}

func (s *Service) BuildDailyReport(ctx context.Context, reportType, localDate, tz string) (DailyReport, error) {
	if strings.TrimSpace(reportType) == "" {
		reportType = ReportTypeDailySummary
	}

	comp, err := s.companies.GetCompany(ctx)
	if err != nil {
		return DailyReport{}, err
	}

	if strings.TrimSpace(tz) == "" {
		tz = comp.Timezone
	}
	if strings.TrimSpace(tz) == "" {
		tz = "UTC"
	}

	loc, err := time.LoadLocation(tz)
	if err != nil {
		return DailyReport{}, fmt.Errorf("invalid report timezone %q: %w", tz, err)
	}

	if strings.TrimSpace(localDate) == "" {
		localDate = time.Now().In(loc).Format("2006-01-02")
	}

	dayStartLocal, err := time.ParseInLocation("2006-01-02", localDate, loc)
	if err != nil {
		return DailyReport{}, fmt.Errorf("invalid local_date %q (expected YYYY-MM-DD): %w", localDate, err)
	}
	dayStartUTC := dayStartLocal.UTC().Format(time.RFC3339)
	dayEndUTC := dayStartLocal.AddDate(0, 0, 1).UTC().Format(time.RFC3339)

	channels, err := s.companies.ListChannels(ctx)
	if err != nil {
		return DailyReport{}, err
	}

	chReports := make([]ChannelReport, 0, len(channels))
	for _, ch := range channels {
		cr := ChannelReport{
			ChannelID:   ch.ID,
			ChannelKey:  ch.Key,
			DailyTarget: ch.DailyTarget,
		}

		_ = s.db.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM workflows WHERE channel_id = ? AND created_at >= ? AND created_at < ?`,
			ch.ID, dayStartUTC, dayEndUTC,
		).Scan(&cr.WorkflowsCreated)

		_ = s.db.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM workflows WHERE channel_id = ? AND state IN ('IDEA_REVIEW_PENDING', 'FINAL_REVIEW_PENDING')`,
			ch.ID,
		).Scan(&cr.PendingApprovals)

		_ = s.db.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM publications p JOIN workflows w ON w.id = p.workflow_id
			 WHERE p.channel_id = ? AND p.state = 'published' AND w.updated_at >= ? AND w.updated_at < ?`,
			ch.ID, dayStartUTC, dayEndUTC,
		).Scan(&cr.PublishedConfirmed)

		_ = s.db.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM publications WHERE channel_id = ? AND state IN ('publishing', 'processing', 'unknown')`,
			ch.ID,
		).Scan(&cr.ProcessingOrUnknown)

		_ = s.db.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM workflows WHERE channel_id = ? AND state IN ('BLOCKED', 'FAILED', 'PUBLISH_UNKNOWN') AND updated_at >= ? AND updated_at < ?`,
			ch.ID, dayStartUTC, dayEndUTC,
		).Scan(&cr.FailedOrBlocked)

		cr.Insights = s.loadChannelInsights(ctx, ch.ID, dayStartUTC, dayEndUTC)
		chReports = append(chReports, cr)
	}

	usage := s.loadUsageSummary(ctx, dayStartUTC, dayEndUTC)

	return DailyReport{
		CompanyID:      comp.ID,
		CompanyStatus:  comp.Status,
		ReportType:     reportType,
		LocalDate:      localDate,
		Timezone:       tz,
		WindowStartUTC: dayStartUTC,
		WindowEndUTC:   dayEndUTC,
		Channels:       chReports,
		Usage:          usage,
	}, nil
}

// PersistSnapshot idempotently persists the daily report keyed by (company_id, report_type, local_date).
func (s *Service) PersistSnapshot(ctx context.Context, report DailyReport) (DailyReport, error) {
	payload, err := json.Marshal(report)
	if err != nil {
		return DailyReport{}, fmt.Errorf("marshal daily report: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	id := uuid.NewString()
	_, err = s.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO daily_reports (id, company_id, report_type, local_date, timezone, payload_json, delivery_status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?)`,
		id, report.CompanyID, report.ReportType, report.LocalDate, report.Timezone, string(payload), now, now,
	)
	if err != nil {
		return DailyReport{}, fmt.Errorf("insert daily report: %w", err)
	}

	var storedID, storedStatus, storedPayload string
	err = s.db.QueryRowContext(
		ctx,
		`SELECT id, delivery_status, payload_json FROM daily_reports WHERE company_id = ? AND report_type = ? AND local_date = ?`,
		report.CompanyID, report.ReportType, report.LocalDate,
	).Scan(&storedID, &storedStatus, &storedPayload)
	if errors.Is(err, sql.ErrNoRows) {
		return DailyReport{}, fmt.Errorf("daily report missing after insert")
	}
	if err != nil {
		return DailyReport{}, fmt.Errorf("reload daily report: %w", err)
	}

	var out DailyReport
	_ = json.Unmarshal([]byte(storedPayload), &out)
	out.ID = storedID
	out.DeliveryStatus = storedStatus
	return out, nil
}

func (s *Service) MarkDeliveryStatus(ctx context.Context, reportID, status, deliveryErr string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(
		ctx,
		`UPDATE daily_reports SET delivery_status = ?, delivery_error = ?, updated_at = ? WHERE id = ?`,
		status, deliveryErr, now, reportID,
	)
	if err != nil {
		return fmt.Errorf("update report delivery status: %w", err)
	}

	return nil
}

func FormatTelegramSummary(r DailyReport) string {
	statusLabel := "⏸ Đang tạm dừng"
	if r.CompanyStatus == "running" {
		statusLabel = "🟢 Đang hoạt động"
	}

	var totalPublished, totalPending, totalInFlight, totalBlocked int
	var activeLines []string
	idleChannels := 0

	for _, ch := range r.Channels {
		totalPublished += ch.PublishedConfirmed
		totalPending += ch.PendingApprovals
		totalInFlight += ch.ProcessingOrUnknown
		totalBlocked += ch.FailedOrBlocked

		hasActivity := ch.WorkflowsCreated > 0 || ch.PublishedConfirmed > 0 || ch.PendingApprovals > 0 || ch.ProcessingOrUnknown > 0 || ch.FailedOrBlocked > 0 || len(ch.Insights) > 0
		if !hasActivity {
			idleChannels++
			continue
		}

		line := fmt.Sprintf("• %s — %d/%d bài đã đăng", ch.ChannelKey, ch.PublishedConfirmed, ch.DailyTarget)
		if ch.PendingApprovals > 0 {
			line += fmt.Sprintf(" | %d chờ duyệt", ch.PendingApprovals)
		}
		if ch.ProcessingOrUnknown > 0 {
			line += fmt.Sprintf(" | %d đang xử lý", ch.ProcessingOrUnknown)
		}
		if ch.FailedOrBlocked > 0 {
			line += fmt.Sprintf(" | %d lỗi", ch.FailedOrBlocked)
		}
		for _, ins := range ch.Insights {
			val := "chưa có dữ liệu"
			if ins.Value != nil {
				val = fmt.Sprintf("%.0f lượt xem", *ins.Value)
			}
			line += fmt.Sprintf("\n   ↳ %s", val)
		}
		activeLines = append(activeLines, line)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📊 BÁO CÁO NGÀY %s (%s)\nTrạng thái: %s\n", r.LocalDate, r.Timezone, statusLabel)
	fmt.Fprintf(&b, "\n📌 Tổng quan hôm nay:\n• Đã đăng: %d bài\n• Chờ duyệt: %d bài\n• Đang xử lý: %d bài\n• Lỗi/tạm chặn: %d bài",
		totalPublished, totalPending, totalInFlight, totalBlocked)

	b.WriteString("\n\n📺 Theo kênh:\n")
	if len(activeLines) > 0 {
		b.WriteString(strings.Join(activeLines, "\n"))
	}
	if idleChannels > 0 {
		if len(activeLines) > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "• %d kênh khác chưa có bài hôm nay", idleChannels)
	}

	if len(r.Usage) > 0 {
		b.WriteString("\n\n⚙️ Tài nguyên đã dùng:")
		for _, u := range r.Usage {
			if u.MeasuredTotal != nil {
				fmt.Fprintf(&b, "\n• %s (%s): %.0f %s", u.Provider, u.UsageType, *u.MeasuredTotal, u.Unit)
			}
			if u.UnknownCount > 0 {
				fmt.Fprintf(&b, " (+%d chưa rõ)", u.UnknownCount)
			}
		}
	}

	return b.String()
}

func (s *Service) loadChannelInsights(ctx context.Context, channelID, startUTC, endUTC string) []InsightMetric {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT metric, value, period, collected_at FROM insights
		 WHERE channel_id = ? AND collected_at >= ? AND collected_at < ?
		 ORDER BY collected_at DESC LIMIT 5`,
		channelID, startUTC, endUTC,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []InsightMetric
	for rows.Next() {
		var m InsightMetric
		if err := rows.Scan(&m.Metric, &m.Value, &m.Period, &m.CollectedAt); err == nil {
			out = append(out, m)
		}
	}

	return out
}

func (s *Service) loadUsageSummary(ctx context.Context, startUTC, endUTC string) []UsageBucket {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT provider, usage_type, unit,
		        SUM(CASE WHEN observed_amount IS NOT NULL THEN observed_amount ELSE 0 END),
		        SUM(CASE WHEN observed_amount IS NOT NULL THEN 1 ELSE 0 END),
		        SUM(CASE WHEN observed_amount IS NULL THEN 1 ELSE 0 END)
		 FROM usage_records
		 WHERE recorded_at >= ? AND recorded_at < ?
		 GROUP BY provider, usage_type, unit`,
		startUTC, endUTC,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []UsageBucket
	for rows.Next() {
		var u UsageBucket
		var sum float64
		var knownCount int
		if err := rows.Scan(&u.Provider, &u.UsageType, &u.Unit, &sum, &knownCount, &u.UnknownCount); err == nil {
			if knownCount > 0 {
				v := sum
				u.MeasuredTotal = &v
			}
			out = append(out, u)
		}
	}

	return out
}
