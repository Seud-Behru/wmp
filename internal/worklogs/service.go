package worklogs

import (
	"context"
	"math"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
	"wmp/internal/rbac"
)

// BlockedNotifyHook alerts team leads when a work log reports BLOCKED and notifies interns on review.
type BlockedNotifyHook interface {
	NotifyBlockedWorkLog(ctx context.Context, orgID, taskID, actorID string) error
	NotifyWorkLogReviewed(ctx context.Context, orgID, recipientID, workLogID, decision, note string) error
}

// Service enforces FR-LOG-01..06, BR-05, daily 24h caps, 0.25h steps, edit/backfill windows,
// work-period locks, and missing-log detection.
type Service struct {
	store      Store
	rbac       *rbac.Service
	audit      audit.Recorder
	notifyHook BlockedNotifyHook
	nowFn      func() time.Time
	loc        *time.Location
}

func (s *Service) SetNotifyHook(hook BlockedNotifyHook) {
	s.notifyHook = hook
}

func NewService(store Store, rbacSvc *rbac.Service, aud audit.Recorder) *Service {
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	return &Service{
		store: store,
		rbac:  rbacSvc,
		audit: aud,
		nowFn: func() time.Time { return time.Now().UTC() },
		loc:   loc,
	}
}

func (s *Service) SetClock(fn func() time.Time) {
	s.nowFn = fn
}

// --- Work Logs ---

func (s *Service) ListWorkLogs(ctx context.Context, orgID, viewerID, taskID, filterUserID, fromDate, toDate string, lp helpers.ListParams) (helpers.PagedResult[WorkLog], error) {
	if taskID != "" && !helpers.IsValidUUID(taskID) {
		return helpers.PagedResult[WorkLog]{}, NewValidationError("taskId must be a valid UUID.")
	}
	if filterUserID != "" && !helpers.IsValidUUID(filterUserID) {
		return helpers.PagedResult[WorkLog]{}, NewValidationError("userId must be a valid UUID.")
	}
	if fromDate != "" {
		if _, err := time.Parse("2006-01-02", fromDate); err != nil {
			return helpers.PagedResult[WorkLog]{}, NewValidationError("from must be YYYY-MM-DD.")
		}
	}
	if toDate != "" {
		if _, err := time.Parse("2006-01-02", toDate); err != nil {
			return helpers.PagedResult[WorkLog]{}, NewValidationError("to must be YYYY-MM-DD.")
		}
	}

	scopeLevel, err := s.resolveReadScope(ctx, orgID, viewerID)
	if err != nil {
		return helpers.PagedResult[WorkLog]{}, err
	}
	if scopeLevel == "" {
		return helpers.PagedResult[WorkLog]{}, ErrForbidden
	}

	items, total, err := s.store.ListWorkLogs(ctx, orgID, viewerID, scopeLevel, taskID, filterUserID, fromDate, toDate, lp)
	if err != nil {
		return helpers.PagedResult[WorkLog]{}, err
	}
	return helpers.PagedResult[WorkLog]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) ListMyWorkLogs(ctx context.Context, orgID, userID, taskID, fromDate, toDate string, lp helpers.ListParams) (helpers.PagedResult[WorkLog], error) {
	if taskID != "" && !helpers.IsValidUUID(taskID) {
		return helpers.PagedResult[WorkLog]{}, NewValidationError("taskId must be a valid UUID.")
	}
	items, total, err := s.store.ListWorkLogs(ctx, orgID, userID, "OWN", taskID, userID, fromDate, toDate, lp)
	if err != nil {
		return helpers.PagedResult[WorkLog]{}, err
	}
	return helpers.PagedResult[WorkLog]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) CreateWorkLog(ctx context.Context, orgID, actorID string, in CreateWorkLogInput, meta RequestMeta) (*WorkLog, error) {
	if !helpers.IsValidUUID(in.TaskID) {
		return nil, NewValidationError("taskId must be a valid UUID.")
	}
	in.Activity = strings.TrimSpace(in.Activity)
	if len([]rune(in.Activity)) < 20 {
		return nil, NewValidationError("activity must be at least 20 characters.")
	}
	if !IsValidQuarterHour(in.Hours) {
		return nil, NewValidationError("hours must be between 0 and 24 in 0.25 steps.")
	}
	in.Status = strings.ToUpper(strings.TrimSpace(in.Status))
	if !isValidStatus(in.Status) {
		return nil, NewValidationError("status must be TODO, IN_PROGRESS, BLOCKED, or DONE.")
	}

	settings, err := s.store.GetOrgLogSettings(ctx, orgID)
	if err != nil {
		return nil, err
	}
	loc := s.resolveLoc(settings.Timezone)
	if err := ValidateLogDate(in.LogDate, s.nowFn(), settings.BackfillDays, loc); err != nil {
		return nil, err
	}

	isIntern, err := s.store.IsInternOnly(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}
	approvalStatus := ApprovalApproved
	if isIntern {
		approvalStatus = ApprovalPending
	}

	wl, err := s.store.CreateWorkLog(ctx, orgID, actorID, in, approvalStatus, s.nowFn())
	if err != nil {
		return nil, err
	}
	if wl.Status == "BLOCKED" {
		_ = s.store.AlertTeamLeadOnBlocked(ctx, orgID, wl.TaskID, actorID)
		if s.notifyHook != nil {
			_ = s.notifyHook.NotifyBlockedWorkLog(ctx, orgID, wl.TaskID, actorID)
		}
	}
	s.recordAudit(ctx, orgID, actorID, meta, "worklogs.created", "work_log", wl.ID, nil, wl)
	return wl, nil
}

func (s *Service) UpdateWorkLog(ctx context.Context, orgID, actorID, id string, in UpdateWorkLogInput, meta RequestMeta) (*WorkLog, error) {
	if in.Version <= 0 {
		return nil, NewValidationError("version is required for optimistic concurrency.")
	}
	before, err := s.store.GetWorkLog(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	if before.UserID != actorID {
		canDept, err := s.canDeptUpdate(ctx, orgID, actorID)
		if err != nil {
			return nil, err
		}
		if !canDept {
			return nil, ErrForbidden
		}
	}

	if in.Activity != nil {
		a := strings.TrimSpace(*in.Activity)
		if len([]rune(a)) < 20 {
			return nil, NewValidationError("activity must be at least 20 characters.")
		}
		in.Activity = &a
	}
	if in.Hours != nil && !IsValidQuarterHour(*in.Hours) {
		return nil, NewValidationError("hours must be between 0 and 24 in 0.25 steps.")
	}
	if in.Status != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.Status))
		if !isValidStatus(st) {
			return nil, NewValidationError("status must be TODO, IN_PROGRESS, BLOCKED, or DONE.")
		}
		in.Status = &st
	}

	settings, err := s.store.GetOrgLogSettings(ctx, orgID)
	if err != nil {
		return nil, err
	}
	loc := s.resolveLoc(settings.Timezone)
	if err := ValidateLogDate(before.LogDate, s.nowFn(), settings.EditWindowDays, loc); err != nil {
		return nil, err
	}

	isIntern, err := s.store.IsInternOnly(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}

	after, err := s.store.UpdateWorkLog(ctx, orgID, id, in, isIntern, s.nowFn())
	if err != nil {
		return nil, err
	}
	if after.Status == "BLOCKED" && before.Status != "BLOCKED" {
		_ = s.store.AlertTeamLeadOnBlocked(ctx, orgID, after.TaskID, actorID)
		if s.notifyHook != nil {
			_ = s.notifyHook.NotifyBlockedWorkLog(ctx, orgID, after.TaskID, actorID)
		}
	}
	s.recordAudit(ctx, orgID, actorID, meta, "worklogs.updated", "work_log", id, before, after)
	return after, nil
}

func (s *Service) DeleteWorkLog(ctx context.Context, orgID, actorID, id string, expectedVersion int, meta RequestMeta) error {
	if expectedVersion <= 0 {
		return NewValidationError("version is required for optimistic concurrency.")
	}
	before, err := s.store.GetWorkLog(ctx, orgID, id)
	if err != nil {
		return err
	}
	if before.UserID != actorID {
		canDept, err := s.canDeptUpdate(ctx, orgID, actorID)
		if err != nil {
			return err
		}
		if !canDept {
			return ErrForbidden
		}
	}
	isIntern, err := s.store.IsInternOnly(ctx, orgID, before.UserID)
	if err != nil {
		return err
	}
	settings, err := s.store.GetOrgLogSettings(ctx, orgID)
	if err != nil {
		return err
	}
	loc := s.resolveLoc(settings.Timezone)
	if err := ValidateLogDate(before.LogDate, s.nowFn(), settings.EditWindowDays, loc); err != nil {
		return err
	}

	if err := s.store.DeleteWorkLog(ctx, orgID, id, expectedVersion, isIntern); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "worklogs.deleted", "work_log", id, before, nil)
	return nil
}

func (s *Service) ListReviewQueue(ctx context.Context, orgID, reviewerID, status, teamID, deptID, filterUserID, fromDate, toDate string, lp helpers.ListParams) (helpers.PagedResult[WorkLog], error) {
	status = strings.ToUpper(strings.TrimSpace(status))
	if status == "" {
		status = ApprovalPending
	}
	if status != ApprovalPending && status != ApprovalRejected && status != ApprovalApproved {
		return helpers.PagedResult[WorkLog]{}, NewValidationError("status must be PENDING_REVIEW, APPROVED, or REJECTED.")
	}
	if teamID != "" && !helpers.IsValidUUID(teamID) {
		return helpers.PagedResult[WorkLog]{}, NewValidationError("teamId must be a valid UUID.")
	}
	if deptID != "" && !helpers.IsValidUUID(deptID) {
		return helpers.PagedResult[WorkLog]{}, NewValidationError("departmentId must be a valid UUID.")
	}
	if filterUserID != "" && !helpers.IsValidUUID(filterUserID) {
		return helpers.PagedResult[WorkLog]{}, NewValidationError("userId must be a valid UUID.")
	}

	items, total, err := s.store.ListReviewQueue(ctx, orgID, reviewerID, status, teamID, deptID, filterUserID, fromDate, toDate, lp)
	if err != nil {
		return helpers.PagedResult[WorkLog]{}, err
	}
	return helpers.PagedResult[WorkLog]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) ApproveWorkLog(ctx context.Context, orgID, reviewerID, id string, in ApproveWorkLogInput, meta RequestMeta) (*WorkLog, error) {
	return s.reviewWorkLog(ctx, orgID, reviewerID, id, ApprovalApproved, strings.TrimSpace(in.Note), in.Version, meta)
}

func (s *Service) RejectWorkLog(ctx context.Context, orgID, reviewerID, id string, in RejectWorkLogInput, meta RequestMeta) (*WorkLog, error) {
	note := strings.TrimSpace(in.Note)
	if note == "" {
		return nil, NewValidationError("note is required when rejecting a work log.")
	}
	return s.reviewWorkLog(ctx, orgID, reviewerID, id, ApprovalRejected, note, in.Version, meta)
}

func (s *Service) reviewWorkLog(ctx context.Context, orgID, reviewerID, id, decision, note string, expectedVersion int, meta RequestMeta) (*WorkLog, error) {
	before, err := s.store.GetWorkLog(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	// A reviewer can never review their own work log.
	if before.UserID == reviewerID {
		return nil, ErrForbidden
	}
	allowed, err := s.store.CanReviewUser(ctx, orgID, reviewerID, before.UserID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrForbidden
	}

	after, err := s.store.ReviewWorkLog(ctx, orgID, reviewerID, id, decision, note, expectedVersion, s.nowFn())
	if err != nil {
		return nil, err
	}

	action := "worklogs.approved"
	if decision == ApprovalRejected {
		action = "worklogs.rejected"
	}
	s.recordAudit(ctx, orgID, reviewerID, meta, action, "work_log", id, before, after)
	if s.notifyHook != nil {
		_ = s.notifyHook.NotifyWorkLogReviewed(ctx, orgID, after.UserID, after.ID, decision, note)
	}
	return after, nil
}

func (s *Service) ListMyMissingLogs(ctx context.Context, orgID, userID, fromStr, toStr string) (*MissingLogsResponse, error) {
	settings, err := s.store.GetOrgLogSettings(ctx, orgID)
	if err != nil {
		return nil, err
	}
	loc := s.resolveLoc(settings.Timezone)
	localNow := s.nowFn().In(loc)
	today := localNow.Format("2006-01-02")

	if toStr == "" {
		toStr = today
	}
	if fromStr == "" {
		fromStr = localNow.AddDate(0, 0, -6).Format("2006-01-02")
	}
	fromParsed, err := time.Parse("2006-01-02", fromStr)
	if err != nil {
		return nil, NewValidationError("from must be YYYY-MM-DD.")
	}
	toParsed, err := time.Parse("2006-01-02", toStr)
	if err != nil {
		return nil, NewValidationError("to must be YYYY-MM-DD.")
	}
	if toParsed.Before(fromParsed) {
		return nil, NewValidationError("to date cannot be earlier than from date.")
	}
	if toParsed.Sub(fromParsed) > 90*24*time.Hour {
		return nil, NewValidationError("Missing logs query range cannot exceed 90 days.")
	}
	if toStr > today {
		toStr = today
	}

	assigned, logged, err := s.store.GetMissingLogInputs(ctx, orgID, userID, fromStr, toStr)
	if err != nil {
		return nil, err
	}
	days := ComputeMissingWorkDays(fromStr, toStr, settings.WorkDays, settings.Holidays, assigned, logged)
	return &MissingLogsResponse{
		From:  fromStr,
		To:    toStr,
		Days:  days,
		Total: len(days),
	}, nil
}

// --- Time Entries ---

func (s *Service) ListTimeEntries(ctx context.Context, orgID, viewerID, taskID, filterUserID string, lp helpers.ListParams) (helpers.PagedResult[TimeEntry], error) {
	if taskID != "" && !helpers.IsValidUUID(taskID) {
		return helpers.PagedResult[TimeEntry]{}, NewValidationError("taskId must be a valid UUID.")
	}
	if filterUserID != "" && !helpers.IsValidUUID(filterUserID) {
		return helpers.PagedResult[TimeEntry]{}, NewValidationError("userId must be a valid UUID.")
	}
	scopeLevel, err := s.resolveReadScope(ctx, orgID, viewerID)
	if err != nil {
		return helpers.PagedResult[TimeEntry]{}, err
	}
	if scopeLevel == "" {
		return helpers.PagedResult[TimeEntry]{}, ErrForbidden
	}
	items, total, err := s.store.ListTimeEntries(ctx, orgID, viewerID, scopeLevel, taskID, filterUserID, lp)
	if err != nil {
		return helpers.PagedResult[TimeEntry]{}, err
	}
	return helpers.PagedResult[TimeEntry]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) CreateTimeEntry(ctx context.Context, orgID, actorID string, in CreateTimeEntryInput, meta RequestMeta) (*TimeEntry, error) {
	if !helpers.IsValidUUID(in.TaskID) {
		return nil, NewValidationError("taskId must be a valid UUID.")
	}
	te, err := s.store.CreateTimeEntry(ctx, orgID, actorID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "worklogs.timer_started", "time_entry", te.ID, nil, te)
	return te, nil
}

func (s *Service) UpdateTimeEntry(ctx context.Context, orgID, actorID, id string, in UpdateTimeEntryInput, meta RequestMeta) (*TimeEntry, error) {
	if in.Version <= 0 {
		return nil, NewValidationError("version is required for optimistic concurrency.")
	}
	before, err := s.store.GetTimeEntry(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	if before.UserID != actorID {
		canDept, err := s.canDeptUpdate(ctx, orgID, actorID)
		if err != nil {
			return nil, err
		}
		if !canDept {
			return nil, ErrForbidden
		}
	}
	after, err := s.store.UpdateTimeEntry(ctx, orgID, id, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "worklogs.timer_updated", "time_entry", id, before, after)
	return after, nil
}

// --- Work Periods ---

func (s *Service) ListWorkPeriods(ctx context.Context, orgID string, lp helpers.ListParams) (helpers.PagedResult[WorkPeriod], error) {
	items, total, err := s.store.ListWorkPeriods(ctx, orgID, lp)
	if err != nil {
		return helpers.PagedResult[WorkPeriod]{}, err
	}
	return helpers.PagedResult[WorkPeriod]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) CreateWorkPeriod(ctx context.Context, orgID, actorID string, in CreateWorkPeriodInput, meta RequestMeta) (*WorkPeriod, error) {
	in.Name = strings.TrimSpace(in.Name)
	if len(in.Name) < 2 || len(in.Name) > 120 {
		return nil, NewValidationError("Work period name must be between 2 and 120 characters.")
	}
	sd, err := time.Parse("2006-01-02", in.StartDate)
	if err != nil {
		return nil, NewValidationError("startDate must be YYYY-MM-DD.")
	}
	ed, err := time.Parse("2006-01-02", in.EndDate)
	if err != nil {
		return nil, NewValidationError("endDate must be YYYY-MM-DD.")
	}
	if ed.Before(sd) {
		return nil, NewValidationError("endDate cannot be earlier than startDate.")
	}

	wp, err := s.store.CreateWorkPeriod(ctx, orgID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "worklogs.period_created", "work_period", wp.ID, nil, wp)
	return wp, nil
}

func (s *Service) UpdateWorkPeriod(ctx context.Context, orgID, actorID, id string, in UpdateWorkPeriodInput, meta RequestMeta) (*WorkPeriod, error) {
	if in.Version <= 0 {
		return nil, NewValidationError("version is required for optimistic concurrency.")
	}
	in.Status = strings.ToUpper(strings.TrimSpace(in.Status))
	if in.Status != PeriodOpen && in.Status != PeriodInReview && in.Status != PeriodFinalized {
		return nil, NewValidationError("status must be OPEN, IN_REVIEW, or FINALIZED.")
	}
	before, err := s.store.GetWorkPeriod(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	if before.Status == PeriodFinalized && in.Status != PeriodFinalized {
		if in.ReopenReason == nil || strings.TrimSpace(*in.ReopenReason) == "" {
			return nil, NewValidationError("reopenReason is required when reopening a finalized work period.")
		}
		trimmed := strings.TrimSpace(*in.ReopenReason)
		in.ReopenReason = &trimmed
	}
	after, err := s.store.UpdateWorkPeriod(ctx, orgID, actorID, id, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "worklogs.period_updated", "work_period", id, before, after)
	return after, nil
}

// --- Pure Business Validation Functions ---

// IsValidQuarterHour enforces FR-LOG-03: 0..24 hours in 0.25 increments.
func IsValidQuarterHour(hours float64) bool {
	if math.IsNaN(hours) || math.IsInf(hours, 0) || hours < 0 || hours > 24 {
		return false
	}
	return math.Abs(hours*4-math.Round(hours*4)) < 1e-9
}

// ValidateLogDate enforces FR-LOG-02: no future dates in org timezone and within configurable windowDays.
func ValidateLogDate(logDate string, now time.Time, windowDays int, loc *time.Location) error {
	if loc == nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	parsed, err := time.Parse("2006-01-02", logDate)
	if err != nil {
		return NewValidationError("logDate must be in YYYY-MM-DD format.")
	}
	localNow := now.In(loc)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC)
	target := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC)
	if target.After(today) {
		return NewValidationError("Work log date cannot be in the future.")
	}
	if windowDays >= 0 {
		diffDays := int(today.Sub(target) / (24 * time.Hour))
		if diffDays > windowDays {
			return NewValidationError("Work log date is outside the permitted edit/backfill window.")
		}
	}
	return nil
}

// ComputeMissingWorkDays returns working dates (excluding holidays/non-work-days) with active assigned tasks and no logs (FR-LOG-05).
func ComputeMissingWorkDays(fromDate, toDate string, workDays []int, holidays map[string]bool, assigned []MissingTaskRef, loggedDates map[string]bool) []MissingLogDay {
	wdSet := make(map[int]bool, len(workDays))
	for _, d := range workDays {
		wdSet[d] = true
	}
	if len(wdSet) == 0 {
		for d := 1; d <= 5; d++ {
			wdSet[d] = true
		}
	}
	start, err1 := time.Parse("2006-01-02", fromDate)
	end, err2 := time.Parse("2006-01-02", toDate)
	if err1 != nil || err2 != nil || end.Before(start) {
		return []MissingLogDay{}
	}

	var out []MissingLogDay
	for cur := start; !cur.After(end); cur = cur.AddDate(0, 0, 1) {
		isoDow := int(cur.Weekday())
		if isoDow == 0 {
			isoDow = 7
		}
		if !wdSet[isoDow] {
			continue
		}
		dStr := cur.Format("2006-01-02")
		if holidays[dStr] || loggedDates[dStr] {
			continue
		}
		var activeForDay []MissingTaskRef
		for _, t := range assigned {
			if t.CreatedOn == "" || t.CreatedOn <= dStr {
				activeForDay = append(activeForDay, t)
			}
		}
		if len(activeForDay) > 0 {
			out = append(out, MissingLogDay{
				Date:          dStr,
				AssignedTasks: activeForDay,
			})
		}
	}
	if out == nil {
		out = []MissingLogDay{}
	}
	return out
}

// --- Helpers ---

func isValidStatus(s string) bool {
	return s == "TODO" || s == "IN_PROGRESS" || s == "BLOCKED" || s == "DONE"
}

func (s *Service) resolveReadScope(ctx context.Context, orgID, userID string) (string, error) {
	if s.rbac == nil {
		return "OWN", nil
	}
	checks := []struct {
		scopeType string
		label     string
	}{
		{rbac.ScopeOrganization, "ORGANIZATION"},
		{rbac.ScopeDepartment, "DEPARTMENT"},
		{rbac.ScopeTeam, "TEAM"},
		{rbac.ScopeOwn, "OWN"},
	}
	for _, c := range checks {
		ok, err := s.rbac.Can(ctx, userID, "read", "work_logs", rbac.Scope{OrgID: orgID, Type: c.scopeType})
		if err != nil {
			return "", err
		}
		if ok {
			return c.label, nil
		}
	}
	return "", nil
}

func (s *Service) canDeptUpdate(ctx context.Context, orgID, userID string) (bool, error) {
	if s.rbac == nil {
		return false, nil
	}
	return s.rbac.Can(ctx, userID, "update", "work_logs", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment})
}

func (s *Service) resolveLoc(tz string) *time.Location {
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return s.loc
}

func (s *Service) recordAudit(ctx context.Context, orgID, userID string, meta RequestMeta, action, entity, entityID string, before, after any) {
	if s.audit == nil {
		return
	}
	ch := meta.Channel
	if ch == "" {
		ch = "web"
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID:     &orgID,
		UserID:    &userID,
		Channel:   ch,
		Action:    action,
		Entity:    entity,
		EntityID:  &entityID,
		Before:    before,
		After:     after,
		IP:        meta.IP,
		RequestID: meta.RequestID,
	})
}
