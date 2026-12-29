package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB abstracts *pgxpool.Pool and pgx.Tx for AI store queries.
type DB interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Settings holds per-organization AI configuration from ai_settings.
type Settings struct {
	OrgID                string   `json:"orgId"`
	Enabled              bool     `json:"enabled"`
	Provider             string   `json:"provider"`
	Model                string   `json:"model"`
	EnabledFeatures      []string `json:"enabledFeatures"`
	MonthlyTokenBudget   int64    `json:"monthlyTokenBudget"`
	PerUserDailyRequests int      `json:"perUserDailyRequests"`
	AllowedDataClasses   []string `json:"allowedDataClasses"`
	StoreContent         bool     `json:"storeContent"`
	RetentionDays        int      `json:"retentionDays"`
}

// RequestRecord represents a row in ai_requests.
type RequestRecord struct {
	ID               string
	OrgID            string
	UserID           string
	Provider         string
	Model            string
	PromptText       string
	AnswerText       string
	StoreContent     bool
	RetentionDays    int
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	ToolCallsCount   int
	Status           string // OK | ERROR | TIMEOUT | RATE_LIMITED | BUDGET_EXCEEDED
	ErrorCode        string
}

// Store persists AI settings and request/usage logs in PostgreSQL.
type Store struct {
	DB DB
}

// DefaultSettings returns safe disabled defaults when an org has no ai_settings row.
func DefaultSettings(orgID string) Settings {
	return Settings{
		OrgID:                orgID,
		Enabled:              false,
		Provider:             "openai_compatible",
		EnabledFeatures:      []string{"chat", "read_tools", "proposals"},
		MonthlyTokenBudget:   1_000_000,
		PerUserDailyRequests: 50,
		AllowedDataClasses:   []string{"tasks", "projects", "work_logs", "dashboards"},
		StoreContent:         false,
		RetentionDays:        30,
	}
}

// GetSettings loads ai_settings for orgID, falling back to disabled defaults when absent.
func (s *Store) GetSettings(ctx context.Context, orgID string) (Settings, error) {
	if s == nil || s.DB == nil {
		return DefaultSettings(orgID), nil
	}
	var out Settings
	var featuresRaw, dataClassesRaw []byte
	err := s.DB.QueryRow(ctx, `
		SELECT org_id::text, enabled, provider, model, enabled_features,
		       monthly_token_budget, per_user_daily_requests, allowed_data_classes,
		       store_content, retention_days
		FROM ai_settings
		WHERE org_id = $1
	`, orgID).Scan(
		&out.OrgID, &out.Enabled, &out.Provider, &out.Model, &featuresRaw,
		&out.MonthlyTokenBudget, &out.PerUserDailyRequests, &dataClassesRaw,
		&out.StoreContent, &out.RetentionDays,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultSettings(orgID), nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("query ai_settings: %w", err)
	}
	_ = json.Unmarshal(featuresRaw, &out.EnabledFeatures)
	_ = json.Unmarshal(dataClassesRaw, &out.AllowedDataClasses)
	return out, nil
}

// RecordRequest inserts an AI request log into ai_requests, storing prompt/answer only when StoreContent is true.
func (s *Store) RecordRequest(ctx context.Context, rec RequestRecord) (string, error) {
	if s == nil || s.DB == nil {
		return "", nil
	}
	status := rec.Status
	if status == "" {
		status = "OK"
	}
	var promptArg, answerArg, expiresArg any
	if rec.StoreContent {
		promptArg = rec.PromptText
		answerArg = rec.AnswerText
		days := rec.RetentionDays
		if days <= 0 {
			days = 30
		}
		expiresArg = time.Now().UTC().AddDate(0, 0, days)
	}
	var errCodeArg any
	if rec.ErrorCode != "" {
		errCodeArg = rec.ErrorCode
	}

	var id string
	err := s.DB.QueryRow(ctx, `
		INSERT INTO ai_requests (
			org_id, user_id, provider, model,
			prompt_text, answer_text,
			prompt_tokens, completion_tokens, total_tokens,
			tool_calls_count, status, error_code, expires_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id::text
	`,
		rec.OrgID, rec.UserID, rec.Provider, rec.Model,
		promptArg, answerArg,
		rec.PromptTokens, rec.CompletionTokens, rec.TotalTokens,
		rec.ToolCallsCount, status, errCodeArg, expiresArg,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("insert ai_requests: %w", err)
	}
	return id, nil
}

// UsageSummary returns daily request count for a user and monthly token usage for an org.
func (s *Store) UsageSummary(ctx context.Context, orgID, userID string) (dailyRequests int, monthlyTokens int64, err error) {
	if s == nil || s.DB == nil {
		return 0, 0, nil
	}
	err = s.DB.QueryRow(ctx, `
		SELECT
			COALESCE((
				SELECT COUNT(*)
				FROM ai_requests
				WHERE org_id = $1
				  AND user_id = $2
				  AND created_at >= date_trunc('day', now() AT TIME ZONE 'UTC')
				  AND status IN ('OK', 'ERROR', 'TIMEOUT')
			), 0),
			COALESCE((
				SELECT SUM(total_tokens)
				FROM ai_requests
				WHERE org_id = $1
				  AND created_at >= date_trunc('month', now() AT TIME ZONE 'UTC')
			), 0)
	`, orgID, userID).Scan(&dailyRequests, &monthlyTokens)
	if err != nil {
		return 0, 0, fmt.Errorf("query ai usage: %w", err)
	}
	return dailyRequests, monthlyTokens, nil
}

// ProposalRecord is the input to create a pending AI proposal.
type ProposalRecord struct {
	OrgID     string
	UserID    string
	Action    string
	Payload   any
	Preview   any
	ExpiresAt time.Time
}

// Proposal represents a stored row in ai_proposals.
type Proposal struct {
	ID          string          `json:"id"`
	OrgID       string          `json:"orgId"`
	UserID      string          `json:"userId"`
	Action      string          `json:"action"`
	Payload     json.RawMessage `json:"payload"`
	Preview     json.RawMessage `json:"preview"`
	Status      string          `json:"status"`
	ExpiresAt   time.Time       `json:"expiresAt"`
	ConfirmedAt *time.Time      `json:"confirmedAt,omitempty"`
	RejectedAt  *time.Time      `json:"rejectedAt,omitempty"`
	CreatedAt   time.Time       `json:"createdAt"`
}

// IsUserOptedOut checks users.ai_opt_out for the given org and user.
func (s *Store) IsUserOptedOut(ctx context.Context, orgID, userID string) (bool, error) {
	if s == nil || s.DB == nil {
		return false, nil
	}
	var optOut bool
	err := s.DB.QueryRow(ctx, `
		SELECT ai_opt_out FROM users WHERE id = $1 AND org_id = $2
	`, userID, orgID).Scan(&optOut)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query user ai_opt_out: %w", err)
	}
	return optOut, nil
}

// IsProjectExternalAIBlocked checks projects.no_external_ai for the given org and project.
func (s *Store) IsProjectExternalAIBlocked(ctx context.Context, orgID, projectID string) (bool, error) {
	if s == nil || s.DB == nil || projectID == "" {
		return false, nil
	}
	var blocked bool
	err := s.DB.QueryRow(ctx, `
		SELECT no_external_ai FROM projects WHERE id = $1 AND org_id = $2
	`, projectID, orgID).Scan(&blocked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query project no_external_ai: %w", err)
	}
	return blocked, nil
}

// BlockedProjectIDs returns the set of project IDs in orgID with no_external_ai = true.
func (s *Store) BlockedProjectIDs(ctx context.Context, orgID string) (map[string]bool, error) {
	out := make(map[string]bool)
	if s == nil || s.DB == nil {
		return out, nil
	}
	rows, err := s.DB.Query(ctx, `
		SELECT id::text FROM projects WHERE org_id = $1 AND no_external_ai = true
	`, orgID)
	if err != nil {
		return nil, fmt.Errorf("query blocked projects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan blocked project id: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// CreateProposal persists a PENDING proposal in ai_proposals without mutating domain tables.
func (s *Store) CreateProposal(ctx context.Context, rec ProposalRecord) (*Proposal, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("ai store not configured")
	}
	payloadJSON, err := json.Marshal(rec.Payload)
	if err != nil {
		return nil, fmt.Errorf("marshal proposal payload: %w", err)
	}
	previewJSON, err := json.Marshal(rec.Preview)
	if err != nil {
		return nil, fmt.Errorf("marshal proposal preview: %w", err)
	}

	var p Proposal
	err = s.DB.QueryRow(ctx, `
		INSERT INTO ai_proposals (org_id, user_id, action, payload, preview, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, 'PENDING', $6)
		RETURNING id::text, org_id::text, user_id::text, action, payload, preview, status, expires_at, created_at
	`, rec.OrgID, rec.UserID, rec.Action, payloadJSON, previewJSON, rec.ExpiresAt).Scan(
		&p.ID, &p.OrgID, &p.UserID, &p.Action, &p.Payload, &p.Preview, &p.Status, &p.ExpiresAt, &p.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert ai_proposals: %w", err)
	}
	return &p, nil
}

// UpdateSettingsInput holds mutable fields for PATCH/PUT /ai/settings.
type UpdateSettingsInput struct {
	OrgID                *string  `json:"orgId,omitempty"` // ignored; org_id always comes from verified token
	Enabled              *bool    `json:"enabled,omitempty"`
	Provider             *string  `json:"provider,omitempty"`
	Model                *string  `json:"model,omitempty"`
	EnabledFeatures      []string `json:"enabledFeatures,omitempty"`
	MonthlyTokenBudget   *int64   `json:"monthlyTokenBudget,omitempty"`
	PerUserDailyRequests *int     `json:"perUserDailyRequests,omitempty"`
	AllowedDataClasses   []string `json:"allowedDataClasses,omitempty"`
	StoreContent         *bool    `json:"storeContent,omitempty"`
	RetentionDays        *int     `json:"retentionDays,omitempty"`
}

// UsageReport summarizes org AI usage for GET /ai/usage.
type UsageReport struct {
	OrgID               string `json:"orgId"`
	MonthlyTokensUsed   int64  `json:"monthlyTokensUsed"`
	MonthlyTokenBudget  int64  `json:"monthlyTokenBudget"`
	TotalRequestsMonth  int    `json:"totalRequestsMonth"`
	FailedRequestsMonth int    `json:"failedRequestsMonth"`
}

// UpsertSettings updates or inserts ai_settings for orgID.
func (s *Store) UpsertSettings(ctx context.Context, orgID, updatedBy string, in UpdateSettingsInput) (Settings, error) {
	cur, err := s.GetSettings(ctx, orgID)
	if err != nil {
		return Settings{}, err
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.Provider != nil {
		cur.Provider = *in.Provider
	}
	if in.Model != nil {
		cur.Model = *in.Model
	}
	if in.EnabledFeatures != nil {
		cur.EnabledFeatures = in.EnabledFeatures
	}
	if in.MonthlyTokenBudget != nil {
		cur.MonthlyTokenBudget = *in.MonthlyTokenBudget
	}
	if in.PerUserDailyRequests != nil {
		cur.PerUserDailyRequests = *in.PerUserDailyRequests
	}
	if in.AllowedDataClasses != nil {
		cur.AllowedDataClasses = in.AllowedDataClasses
	}
	if in.StoreContent != nil {
		cur.StoreContent = *in.StoreContent
	}
	if in.RetentionDays != nil {
		cur.RetentionDays = *in.RetentionDays
	}

	featuresJSON, _ := json.Marshal(cur.EnabledFeatures)
	dataClassesJSON, _ := json.Marshal(cur.AllowedDataClasses)
	var updatedByArg any
	if updatedBy != "" {
		updatedByArg = updatedBy
	}

	_, err = s.DB.Exec(ctx, `
		INSERT INTO ai_settings (
			org_id, enabled, provider, model, enabled_features,
			monthly_token_budget, per_user_daily_requests, allowed_data_classes,
			store_content, retention_days, updated_at, updated_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now(), $11)
		ON CONFLICT (org_id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			provider = EXCLUDED.provider,
			model = EXCLUDED.model,
			enabled_features = EXCLUDED.enabled_features,
			monthly_token_budget = EXCLUDED.monthly_token_budget,
			per_user_daily_requests = EXCLUDED.per_user_daily_requests,
			allowed_data_classes = EXCLUDED.allowed_data_classes,
			store_content = EXCLUDED.store_content,
			retention_days = EXCLUDED.retention_days,
			updated_at = now(),
			updated_by = EXCLUDED.updated_by
	`, orgID, cur.Enabled, cur.Provider, cur.Model, featuresJSON,
		cur.MonthlyTokenBudget, cur.PerUserDailyRequests, dataClassesJSON,
		cur.StoreContent, cur.RetentionDays, updatedByArg)
	if err != nil {
		return Settings{}, fmt.Errorf("upsert ai_settings: %w", err)
	}
	return cur, nil
}

// GetUsageReport returns monthly token and request counts for an organization.
func (s *Store) GetUsageReport(ctx context.Context, orgID string) (UsageReport, error) {
	settings, err := s.GetSettings(ctx, orgID)
	if err != nil {
		return UsageReport{}, err
	}
	rep := UsageReport{
		OrgID:              orgID,
		MonthlyTokenBudget: settings.MonthlyTokenBudget,
	}
	if s == nil || s.DB == nil {
		return rep, nil
	}
	err = s.DB.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(total_tokens), 0),
			COUNT(*),
			COUNT(*) FILTER (WHERE status <> 'OK')
		FROM ai_requests
		WHERE org_id = $1
		  AND created_at >= date_trunc('month', now() AT TIME ZONE 'UTC')
	`, orgID).Scan(&rep.MonthlyTokensUsed, &rep.TotalRequestsMonth, &rep.FailedRequestsMonth)
	if err != nil {
		return UsageReport{}, fmt.Errorf("query ai usage report: %w", err)
	}
	return rep, nil
}

// SubmitFeedback records thumbs-up/down (+1/-1) and an optional note on an owned ai_requests row.
func (s *Store) SubmitFeedback(ctx context.Context, orgID, userID, requestID string, rating int, note string) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("ai store not configured")
	}
	tag, err := s.DB.Exec(ctx, `
		UPDATE ai_requests
		SET feedback_rating = $4, feedback_note = $5
		WHERE id = $1 AND org_id = $2 AND user_id = $3
	`, requestID, orgID, userID, rating, note)
	if err != nil {
		return fmt.Errorf("update ai_requests feedback: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRequestNotFound
	}
	return nil
}

var (
	ErrRequestNotFound  = errors.New("ai request not found")
	ErrProposalNotFound = errors.New("ai proposal not found")
)

// GetProposalForOwner returns a proposal only if it belongs to orgID and userID.
func (s *Store) GetProposalForOwner(ctx context.Context, orgID, userID, proposalID string) (*Proposal, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("ai store not configured")
	}
	var p Proposal
	err := s.DB.QueryRow(ctx, `
		SELECT id::text, org_id::text, user_id::text, action, payload, preview, status, expires_at, confirmed_at, rejected_at, created_at
		FROM ai_proposals
		WHERE id = $1 AND org_id = $2 AND user_id = $3
	`, proposalID, orgID, userID).Scan(
		&p.ID, &p.OrgID, &p.UserID, &p.Action, &p.Payload, &p.Preview, &p.Status,
		&p.ExpiresAt, &p.ConfirmedAt, &p.RejectedAt, &p.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrProposalNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("query ai_proposals: %w", err)
	}
	return &p, nil
}

// ClaimProposalConfirmed atomically transitions PENDING -> CONFIRMED if not expired.
func (s *Store) ClaimProposalConfirmed(ctx context.Context, orgID, userID, proposalID string, now time.Time) (bool, error) {
	tag, err := s.DB.Exec(ctx, `
		UPDATE ai_proposals
		SET status = 'CONFIRMED', confirmed_at = $4
		WHERE id = $1 AND org_id = $2 AND user_id = $3 AND status = 'PENDING' AND expires_at > $4
	`, proposalID, orgID, userID, now)
	if err != nil {
		return false, fmt.Errorf("confirm ai_proposal: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// MarkProposalExpired transitions a PENDING proposal to EXPIRED.
func (s *Store) MarkProposalExpired(ctx context.Context, orgID, userID, proposalID string) error {
	_, err := s.DB.Exec(ctx, `
		UPDATE ai_proposals
		SET status = 'EXPIRED'
		WHERE id = $1 AND org_id = $2 AND user_id = $3 AND status = 'PENDING'
	`, proposalID, orgID, userID)
	return err
}

// RejectProposal atomically transitions PENDING -> REJECTED for the owner.
func (s *Store) RejectProposal(ctx context.Context, orgID, userID, proposalID string, now time.Time) (bool, error) {
	tag, err := s.DB.Exec(ctx, `
		UPDATE ai_proposals
		SET status = 'REJECTED', rejected_at = $4
		WHERE id = $1 AND org_id = $2 AND user_id = $3 AND status = 'PENDING'
	`, proposalID, orgID, userID, now)
	if err != nil {
		return false, fmt.Errorf("reject ai_proposal: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
