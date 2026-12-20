package evaluations

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
	"wmp/internal/rbac"
)

type Store interface {
	ListScores(context.Context, string, string, string, string, string, string, string) ([]Score, error)
	UpsertScore(context.Context, string, string, string, string, CreateScoreInput, string, time.Time) (*Score, *Score, error)
	GetPeriod(context.Context, string, time.Time) (*PeriodState, error)
	UpdatePeriod(context.Context, string, string, UpdatePeriodInput, time.Time) (*PeriodState, *PeriodState, error)
	ListModels(context.Context, string) ([]ScoringModel, error)
	UpdateModel(context.Context, string, string, UpdateModelInput) (*ScoringModel, *ScoringModel, error)
	ListReportScores(context.Context, string, string, string, string, string) ([]ReportScore, error)
}

type Service struct {
	store Store
	rbac  *rbac.Service
	audit audit.Recorder
	nowFn func() time.Time
}

func NewService(store Store, rbacSvc *rbac.Service, aud audit.Recorder) *Service {
	return &Service{store: store, rbac: rbacSvc, audit: aud, nowFn: func() time.Time { return time.Now().UTC() }}
}

func (s *Service) SetClock(fn func() time.Time) { s.nowFn = fn }

func (s *Service) readScope(ctx context.Context, orgID, actorID string) (string, error) {
	if s.rbac == nil {
		return "", ErrForbidden
	}
	for _, scope := range []struct{ query, label string }{
		{rbac.ScopeOrganization, "ORGANIZATION"},
		{rbac.ScopeDepartment, "DEPARTMENT"},
	} {
		allowed, err := s.rbac.Can(ctx, actorID, "read", "evaluations", rbac.Scope{OrgID: orgID, Type: scope.query})
		if err != nil {
			return "", err
		}
		if allowed {
			return scope.label, nil
		}
	}
	allowed, err := s.rbac.Can(ctx, actorID, "create", "evaluations", rbac.Scope{OrgID: orgID, Type: rbac.ScopeTeam})
	if err != nil {
		return "", err
	}
	if allowed {
		return "TEAM", nil
	}
	return "", ErrForbidden
}

func (s *Service) writeScope(ctx context.Context, orgID, actorID string) (string, error) {
	if s.rbac == nil {
		return "", ErrForbidden
	}
	for _, grant := range []struct{ action, scope, label string }{
		{"update", rbac.ScopeOrganization, "ORGANIZATION"},
		{"update", rbac.ScopeDepartment, "DEPARTMENT"},
		{"create", rbac.ScopeTeam, "TEAM"},
	} {
		allowed, err := s.rbac.Can(ctx, actorID, grant.action, "evaluations", rbac.Scope{OrgID: orgID, Type: grant.scope})
		if err != nil {
			return "", err
		}
		if allowed {
			return grant.label, nil
		}
	}
	return "", ErrForbidden
}

func (s *Service) managerWrite(ctx context.Context, orgID, actorID string) error {
	if s.rbac == nil {
		return ErrForbidden
	}
	for _, scope := range []string{rbac.ScopeOrganization, rbac.ScopeDepartment} {
		allowed, err := s.rbac.Can(ctx, actorID, "update", "evaluations", rbac.Scope{OrgID: orgID, Type: scope})
		if err != nil {
			return err
		}
		if allowed {
			return nil
		}
	}
	return ErrForbidden
}

func (s *Service) ListScores(ctx context.Context, orgID, actorID, modelID, projectID, scoreDate, userID string) (*ScoreList, error) {
	scope, err := s.readScope(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}
	for name, value := range map[string]string{"modelId": modelID, "projectId": projectID, "userId": userID} {
		if value != "" && !helpers.IsValidUUID(value) {
			return nil, NewValidationError(name + " must be a valid UUID.")
		}
	}
	if scoreDate != "" {
		if _, err := time.Parse("2006-01-02", scoreDate); err != nil {
			return nil, NewValidationError("scoreDate must be YYYY-MM-DD.")
		}
	}
	items, err := s.store.ListScores(ctx, orgID, actorID, scope, modelID, projectID, scoreDate, userID)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []Score{}
	}
	return &ScoreList{Items: items}, nil
}

func (s *Service) UpsertScore(ctx context.Context, orgID, actorID string, in CreateScoreInput, meta RequestMeta) (*Score, error) {
	scope, err := s.writeScope(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}
	if !helpers.IsValidUUID(in.ModelID) || !helpers.IsValidUUID(in.TaskID) || !helpers.IsValidUUID(in.UserID) {
		return nil, NewValidationError("modelId, taskId, and userId must be valid UUIDs.")
	}
	if _, err := time.Parse("2006-01-02", in.ScoreDate); err != nil {
		return nil, NewValidationError("scoreDate must be YYYY-MM-DD.")
	}
	if math.IsNaN(in.Score) || math.IsInf(in.Score, 0) {
		return nil, NewValidationError("score must be a finite number.")
	}
	if in.Remark != nil {
		remark := strings.TrimSpace(*in.Remark)
		if len([]rune(remark)) > 2000 {
			return nil, NewValidationError("remark cannot exceed 2000 characters.")
		}
		in.Remark = &remark
	}
	state, err := s.store.GetPeriod(ctx, orgID, s.nowFn())
	if err != nil {
		return nil, err
	}
	if state.Status != "OPEN" {
		return nil, NewConflictError("PERIOD_CLOSED", "Scores can only be changed while the evaluation period is OPEN.")
	}
	before, after, err := s.store.UpsertScore(ctx, orgID, actorID, scope, in.UserID, in, actorID, s.nowFn())
	if err != nil {
		return nil, err
	}
	if err := s.recordAudit(ctx, orgID, actorID, meta, "evaluations.score_upserted", "score_entry", after.ID,
		map[string]bool{"exists": before != nil}, map[string]bool{"updated": true}); err != nil {
		return nil, fmt.Errorf("record evaluation score audit: %w", err)
	}
	return after, nil
}

func (s *Service) GetPeriod(ctx context.Context, orgID, actorID string) (*PeriodState, error) {
	if _, err := s.readScope(ctx, orgID, actorID); err != nil {
		return nil, err
	}
	return s.store.GetPeriod(ctx, orgID, s.nowFn())
}

func (s *Service) UpdatePeriod(ctx context.Context, orgID, actorID string, in UpdatePeriodInput, meta RequestMeta) (*PeriodState, error) {
	if _, err := s.writeScope(ctx, orgID, actorID); err != nil {
		return nil, err
	}
	in.Status = strings.ToUpper(strings.TrimSpace(in.Status))
	if in.Status != "OPEN" && in.Status != "IN_REVIEW" && in.Status != "FINALIZED" {
		return nil, NewValidationError("status must be OPEN, IN_REVIEW, or FINALIZED.")
	}
	if in.ReopenReason != nil {
		reason := strings.TrimSpace(*in.ReopenReason)
		if len([]rune(reason)) > 1000 {
			return nil, NewValidationError("reopenReason cannot exceed 1000 characters.")
		}
		in.ReopenReason = &reason
	}
	before, after, err := s.store.UpdatePeriod(ctx, orgID, actorID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	if err := s.recordAudit(ctx, orgID, actorID, meta, "evaluations.period_updated", "evaluation_period", orgID, before, after); err != nil {
		return nil, fmt.Errorf("record evaluation period audit: %w", err)
	}
	return after, nil
}

func (s *Service) ListModels(ctx context.Context, orgID, actorID string) (*ModelList, error) {
	if _, err := s.readScope(ctx, orgID, actorID); err != nil {
		return nil, err
	}
	items, err := s.store.ListModels(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []ScoringModel{}
	}
	return &ModelList{Items: items}, nil
}

func (s *Service) UpdateModel(ctx context.Context, orgID, actorID, id string, in UpdateModelInput, meta RequestMeta) (*ScoringModel, error) {
	if err := s.managerWrite(ctx, orgID, actorID); err != nil {
		return nil, err
	}
	if !helpers.IsValidUUID(id) {
		return nil, ErrNotFound
	}
	if in.Name != nil {
		v := strings.TrimSpace(*in.Name)
		if len([]rune(v)) < 2 || len([]rune(v)) > 120 {
			return nil, NewValidationError("name must contain between 2 and 120 characters.")
		}
		in.Name = &v
	}
	if in.Description != nil {
		v := strings.TrimSpace(*in.Description)
		if len([]rune(v)) > 2000 {
			return nil, NewValidationError("description cannot exceed 2000 characters.")
		}
		in.Description = &v
	}
	if in.CapPolicy != nil {
		v := strings.ToUpper(strings.TrimSpace(*in.CapPolicy))
		if v != "CAP" && v != "REJECT" {
			return nil, NewValidationError("capPolicy must be CAP or REJECT.")
		}
		in.CapPolicy = &v
	}
	for _, value := range []*float64{in.Min, in.Max, in.CapPerDay, in.MaxPerPeriod} {
		if value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0)) {
			return nil, NewValidationError("model limits must be finite numbers.")
		}
	}
	before, after, err := s.store.UpdateModel(ctx, orgID, id, in)
	if err != nil {
		return nil, err
	}
	if err := s.recordAudit(ctx, orgID, actorID, meta, "evaluations.model_updated", "scoring_model", id, before, after); err != nil {
		return nil, fmt.Errorf("record scoring model audit: %w", err)
	}
	return after, nil
}

func (s *Service) Reports(ctx context.Context, orgID, actorID string, in ScoreReportInput) (*ReportsResponse, error) {
	scope, err := s.readScope(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}
	if in.Date != "" {
		if _, err := time.Parse("2006-01-02", in.Date); err != nil {
			return nil, NewValidationError("date must be YYYY-MM-DD.")
		}
	}
	in.Period = strings.ToLower(strings.TrimSpace(in.Period))
	if in.Period != "" && in.Period != "day" && in.Period != "week" && in.Period != "month" && in.Period != "all" {
		return nil, NewValidationError("period must be day, week, month, or all.")
	}
	rows, err := s.store.ListReportScores(ctx, orgID, actorID, scope, in.Date, in.Period)
	if err != nil {
		return nil, err
	}
	return aggregateReports(rows, in.Date), nil
}

func aggregateReports(rows []ReportScore, anchor string) *ReportsResponse {
	type memberData struct {
		member        CohortMember
		rawByCategory map[string]float64
	}
	members := map[string]*memberData{}
	type dayKey struct{ user, date, model string }
	daily := map[dayKey]float64{}
	type categoryAgg struct{ total, max float64 }
	category := map[string]categoryAgg{}
	for _, row := range rows {
		m, ok := members[row.UserID]
		if !ok {
			m = &memberData{member: CohortMember{UserID: row.UserID, FullName: row.FullName}, rawByCategory: map[string]float64{}}
			members[row.UserID] = m
		}
		m.member.DayRawScore += row.Score
		daily[dayKey{row.UserID, row.ScoreDate, row.ModelID}] += row.Score
		percent := 0.0
		if row.Max > row.Min {
			percent = (row.Score - row.Min) / (row.Max - row.Min) * 100
		}
		percent = math.Max(0, math.Min(100, percent))
		m.rawByCategory[row.Category] += percent
		agg := category[row.Category]
		agg.total += percent
		agg.max++
		category[row.Category] = agg
	}
	caps := map[string]float64{}
	for _, row := range rows {
		caps[row.ModelID] = row.CapPerDay
	}
	for k, total := range daily {
		cap := caps[k.model]
		members[k.user].member.DayCappedScore += math.Min(total, cap)
	}
	anchorDate := time.Now().UTC()
	if anchor != "" {
		if parsed, err := time.Parse("2006-01-02", anchor); err == nil {
			anchorDate = parsed
		}
	}
	monthStart := time.Date(anchorDate.Year(), anchorDate.Month(), 1, 0, 0, 0, 0, time.UTC)
	week1End := monthStart.AddDate(0, 0, 7-int(monthStart.Weekday()+6)%7)
	if week1End.Equal(monthStart) {
		week1End = week1End.AddDate(0, 0, 7)
	}
	for _, row := range rows {
		rowDate, err := time.Parse("2006-01-02", row.ScoreDate)
		if err != nil || rowDate.Before(monthStart) || !rowDate.Before(week1End) {
			continue
		}
		m := members[row.UserID]
		if m.member.Week1Score == nil {
			score, estimated := 0.0, false
			m.member.Week1Score = &score
			m.member.Week1Estimated = &estimated
		}
		*m.member.Week1Score += row.Score
		*m.member.Week1Estimated = *m.member.Week1Estimated || row.IsEstimated
	}
	result := &ReportsResponse{CohortMembers: []CohortMember{}, SkillAnalytics: []SkillAnalytic{}}
	for _, data := range members {
		bestCategory := ""
		bestScore := math.Inf(-1)
		for name, score := range data.rawByCategory {
			if score > bestScore || (score == bestScore && name < bestCategory) {
				bestCategory, bestScore = name, score
			}
		}
		data.member.StrongestCategory = bestCategory
		result.CohortMembers = append(result.CohortMembers, data.member)
		result.GroupAverage += data.member.DayCappedScore
	}
	if len(result.CohortMembers) > 0 {
		result.GroupAverage /= float64(len(result.CohortMembers))
	}
	for name, agg := range category {
		result.SkillAnalytics = append(result.SkillAnalytics, SkillAnalytic{Category: name, AvgPercent: agg.total / agg.max})
	}
	sort.Slice(result.CohortMembers, func(i, j int) bool {
		if result.CohortMembers[i].FullName == result.CohortMembers[j].FullName {
			return result.CohortMembers[i].UserID < result.CohortMembers[j].UserID
		}
		return result.CohortMembers[i].FullName < result.CohortMembers[j].FullName
	})
	sort.Slice(result.SkillAnalytics, func(i, j int) bool {
		return result.SkillAnalytics[i].Category < result.SkillAnalytics[j].Category
	})
	return result
}

func (s *Service) recordAudit(ctx context.Context, orgID, actorID string, meta RequestMeta, action, entity, entityID string, before, after any) error {
	if s.audit == nil {
		return nil
	}
	channel := meta.Channel
	if channel == "" {
		channel = "web"
	}
	return s.audit.Record(ctx, audit.Entry{
		OrgID: &orgID, UserID: &actorID, Channel: channel, Action: action,
		Entity: entity, EntityID: &entityID, Before: before, After: after,
		IP: meta.IP, RequestID: meta.RequestID,
	})
}
