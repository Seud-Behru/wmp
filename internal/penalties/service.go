package penalties

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
	"wmp/internal/rbac"
)

// NotificationHook dispatches due-soon, overdue, and proposed-penalty alerts via transactional outbox
// without leaking confidential totals.
type NotificationHook interface {
	NotifyDueSoon(ctx context.Context, orgID, userID, taskID, taskKey, taskTitle, dueDate string) error
	NotifyOverdue(ctx context.Context, orgID, userID, taskID, taskKey, taskTitle, dueDate string) error
	NotifyPenaltyProposed(ctx context.Context, orgID, evaluatorID, projectID string, count int) error
}

// Service enforces late-submission penalty policies, exemptions, nightly evaluation,
// evaluator apply/waive workflows, confidentiality masking, notifications, and audit logging.
type Service struct {
	store      Store
	rbac       *rbac.Service
	audit      audit.Recorder
	notifyHook NotificationHook
	nowFn      func() time.Time
	loc        *time.Location
}

func (s *Service) SetNotificationHook(hook NotificationHook) {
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

// --- Policy Management (Admin Only) ---

func (s *Service) ListPolicies(ctx context.Context, orgID string, lp helpers.ListParams) (helpers.PagedResult[PenaltyPolicy], error) {
	items, total, err := s.store.ListPolicies(ctx, orgID, lp)
	if err != nil {
		return helpers.PagedResult[PenaltyPolicy]{}, err
	}
	return helpers.PagedResult[PenaltyPolicy]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) ListPoliciesForActor(ctx context.Context, orgID, actorID string, lp helpers.ListParams) (helpers.PagedResult[PenaltyPolicy], error) {
	deptHeadID := ""
	if s.rbac != nil {
		canOrg, canDeptHead, err := s.policyActorCapabilities(ctx, orgID, actorID, "read")
		if err != nil {
			return helpers.PagedResult[PenaltyPolicy]{}, err
		}
		if !canOrg {
			if !canDeptHead {
				return helpers.PagedResult[PenaltyPolicy]{}, ErrForbidden
			}
			deptHeadID = actorID
		}
	}
	items, total, err := s.store.ListPoliciesScoped(ctx, orgID, deptHeadID, lp)
	if err != nil {
		return helpers.PagedResult[PenaltyPolicy]{}, err
	}
	return helpers.PagedResult[PenaltyPolicy]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func normalizeMode(m string) (string, bool) {
	m = strings.ToUpper(strings.TrimSpace(m))
	switch m {
	case "FLAT", "FIXED", "PER_DAY":
		m = ModeFixedPerDay
	case "PERCENT":
		m = ModePercentPerDay
	}
	if m != ModeFixedPerDay && m != ModePercentPerDay {
		return "", false
	}
	return m, true
}

func isValidAppliesToType(t string) bool {
	switch t {
	case AppliesToOrg, AppliesToDepartment, AppliesToTeam, AppliesToUser,
		AppliesToProject, AppliesToTask, AppliesToActivity:
		return true
	default:
		return false
	}
}

func (s *Service) policyActorCapabilities(ctx context.Context, orgID, actorID, action string) (bool, bool, error) {
	permissions, err := s.rbac.GetEffectivePermissions(ctx, orgID, actorID)
	if err != nil {
		return false, false, err
	}
	isAdmin, isDeptHead := false, false
	for _, role := range permissions.Roles {
		switch strings.ToUpper(role.RoleName) {
		case "OWNER", "ADMIN":
			isAdmin = true
		case "DEPARTMENT_HEAD":
			isDeptHead = true
		}
	}
	canOrg, err := s.rbac.Can(ctx, actorID, action, "penalty_policies", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
	if err != nil {
		return false, false, err
	}
	canDept, err := s.rbac.Can(ctx, actorID, action, "penalty_policies", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment})
	if err != nil {
		return false, false, err
	}
	return isAdmin && canOrg, isDeptHead && canDept, nil
}

func (s *Service) authorizePolicyScope(ctx context.Context, orgID, actorID, action, appliesType string, appliesID, targetUserID *string) error {
	canOrg := true
	if s.rbac != nil {
		var canDeptHead bool
		var err error
		canOrg, canDeptHead, err = s.policyActorCapabilities(ctx, orgID, actorID, action)
		if err != nil {
			return err
		}
		if !canOrg && !canDeptHead {
			return ErrForbidden
		}
	}

	targetID := ""
	switch appliesType {
	case AppliesToOrg:
		if !canOrg {
			return ErrForbidden
		}
		return nil
	case AppliesToUser:
		if targetUserID != nil {
			targetID = *targetUserID
		}
	default:
		if appliesID != nil {
			targetID = *appliesID
		}
	}

	ok, msg, err := s.store.ValidatePolicyTarget(ctx, orgID, appliesType, targetID)
	if err != nil {
		return err
	}
	if !ok {
		field := "appliesToId"
		if appliesType == AppliesToUser {
			field = "targetUserId"
		}
		if appliesType == AppliesToOrg {
			field = "orgId"
		}
		if msg == "" {
			msg = "target does not exist in this organization."
		}
		return NewFieldValidationError(field, msg)
	}

	if !canOrg {
		if appliesType != AppliesToDepartment && appliesType != AppliesToTeam && appliesType != AppliesToUser {
			return ErrForbidden
		}
		allowed, err := s.store.CanDepartmentHeadManageTarget(ctx, orgID, actorID, appliesType, targetID)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrForbidden
		}
	}
	return nil
}

func (s *Service) CreatePolicy(ctx context.Context, orgID, actorID string, in CreatePolicyInput, meta RequestMeta) (*PenaltyPolicy, error) {
	if !helpers.IsValidUUID(orgID) {
		return nil, NewFieldValidationError("orgId", "orgId must be a valid UUID.")
	}
	in.Name = strings.TrimSpace(in.Name)
	if len(in.Name) < 2 || len(in.Name) > 120 {
		return nil, NewFieldValidationError("name", "name must be between 2 and 120 characters.")
	}
	mode, ok := normalizeMode(in.Mode)
	if !ok {
		return nil, NewFieldValidationError("mode", "mode must be FLAT, PER_DAY, FIXED, PERCENT, FIXED_PER_DAY, or PERCENT_PER_DAY.")
	}
	in.Mode = mode
	if in.Amount < 0 {
		return nil, NewFieldValidationError("amount", "amount must be non-negative.")
	}
	if in.GraceHours < 0 {
		return nil, NewFieldValidationError("graceHours", "graceHours must be non-negative.")
	}
	if in.MaxPenalty != nil && (*in.MaxPenalty < 0 || *in.MaxPenalty < in.Amount) {
		return nil, NewFieldValidationError("maxPenalty", "maxPenalty must be non-negative and at least amount.")
	}
	if strings.TrimSpace(in.AppliesToType) == "" && strings.TrimSpace(in.AppliesTo) != "" {
		in.AppliesToType = in.AppliesTo
	}
	in.AppliesToType = strings.ToUpper(strings.TrimSpace(in.AppliesToType))
	if in.AppliesToType == "" {
		in.AppliesToType = AppliesToOrg
	}
	if !isValidAppliesToType(in.AppliesToType) {
		return nil, NewFieldValidationError("appliesToType", "appliesToType must be ORG, DEPARTMENT, TEAM, USER, PROJECT, TASK, or ACTIVITY.")
	}
	if in.TargetID != nil && *in.TargetID != "" {
		if in.AppliesToType == AppliesToUser && in.TargetUserID == nil {
			in.TargetUserID = in.TargetID
		} else if in.AppliesToID == nil {
			in.AppliesToID = in.TargetID
		}
	}
	switch in.AppliesToType {
	case AppliesToOrg:
		in.AppliesToID = nil
		in.TargetUserID = nil
		in.ProjectID = nil
		in.TaskID = nil
	case AppliesToUser:
		if in.TargetUserID == nil && in.AppliesToID != nil {
			in.TargetUserID = in.AppliesToID
		}
		in.AppliesToID = nil
		if in.TargetUserID == nil || !helpers.IsValidUUID(*in.TargetUserID) {
			return nil, NewFieldValidationError("targetUserId", "targetUserId must be a valid UUID for USER scope.")
		}
	case AppliesToDepartment, AppliesToTeam, AppliesToProject, AppliesToTask, AppliesToActivity:
		in.TargetUserID = nil
		if in.AppliesToID == nil || !helpers.IsValidUUID(*in.AppliesToID) {
			return nil, NewFieldValidationError("appliesToId", "appliesToId must be a valid UUID for the selected scope.")
		}
	}
	for field, value := range map[string]*string{"projectId": in.ProjectID, "taskId": in.TaskID} {
		if value != nil && *value != "" && !helpers.IsValidUUID(*value) {
			return nil, NewFieldValidationError(field, field+" must be a valid UUID.")
		}
	}

	if err := s.authorizePolicyScope(ctx, orgID, actorID, "create", in.AppliesToType, in.AppliesToID, in.TargetUserID); err != nil {
		return nil, err
	}
	projectID, taskID, fieldErrors, err := s.store.ValidatePolicyContext(
		ctx, orgID, in.AppliesToType, derefStr(in.AppliesToID), derefStr(in.TargetUserID), derefStr(in.ProjectID), derefStr(in.TaskID),
	)
	if err != nil {
		return nil, err
	}
	if len(fieldErrors) > 0 {
		return nil, newPolicyFieldErrors(fieldErrors)
	}
	in.ProjectID = optionalID(projectID)
	in.TaskID = optionalID(taskID)

	p, err := s.store.CreatePolicy(ctx, orgID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, &actorID, meta, "penalties.policy_created", "penalty_policy", p.ID, nil, p)
	return p, nil
}

func (s *Service) UpdatePolicy(ctx context.Context, orgID, actorID, policyID string, in UpdatePolicyInput, meta RequestMeta) (*PenaltyPolicy, error) {
	if !helpers.IsValidUUID(orgID) {
		return nil, NewFieldValidationError("orgId", "orgId must be a valid UUID.")
	}
	if in.Version <= 0 {
		return nil, NewFieldValidationError("version", "version is required for optimistic concurrency.")
	}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if len(n) < 2 || len(n) > 120 {
			return nil, NewFieldValidationError("name", "name must be between 2 and 120 characters.")
		}
		in.Name = &n
	}
	if in.Mode != nil {
		mode, ok := normalizeMode(*in.Mode)
		if !ok {
			return nil, NewFieldValidationError("mode", "mode must be FLAT, PER_DAY, FIXED, PERCENT, FIXED_PER_DAY, or PERCENT_PER_DAY.")
		}
		in.Mode = &mode
	}
	if in.Amount != nil && *in.Amount < 0 {
		return nil, NewFieldValidationError("amount", "amount must be non-negative.")
	}
	if in.GraceHours != nil && *in.GraceHours < 0 {
		return nil, NewFieldValidationError("graceHours", "graceHours must be non-negative.")
	}
	for field, value := range map[string]*string{
		"appliesToId":  in.AppliesToID,
		"targetUserId": in.TargetUserID,
		"targetId":     in.TargetID,
		"projectId":    in.ProjectID,
		"taskId":       in.TaskID,
	} {
		if value != nil && *value != "" && !helpers.IsValidUUID(*value) {
			return nil, NewFieldValidationError(field, field+" must be a valid UUID.")
		}
	}
	if in.MaxPenalty != nil && *in.MaxPenalty < 0 {
		return nil, NewFieldValidationError("maxPenalty", "maxPenalty must be non-negative.")
	}
	if in.AppliesToType == nil && in.AppliesTo != nil {
		in.AppliesToType = in.AppliesTo
	}
	if in.AppliesToType != nil {
		t := strings.ToUpper(strings.TrimSpace(*in.AppliesToType))
		if !isValidAppliesToType(t) {
			return nil, NewFieldValidationError("appliesToType", "appliesToType must be ORG, DEPARTMENT, TEAM, USER, PROJECT, TASK, or ACTIVITY.")
		}
		in.AppliesToType = &t
	}

	before, err := s.store.GetPolicy(ctx, orgID, policyID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizePolicyScope(ctx, orgID, actorID, "update", before.AppliesToType, before.AppliesToID, before.TargetUserID); err != nil {
		return nil, err
	}

	effType := before.AppliesToType
	if in.AppliesToType != nil {
		effType = *in.AppliesToType
	}
	changedType := effType != before.AppliesToType
	appliesID, targetUserID := before.AppliesToID, before.TargetUserID
	projectID, taskID := before.ProjectID, before.TaskID
	if changedType {
		appliesID, targetUserID, projectID, taskID = nil, nil, nil, nil
	}
	if in.AppliesToID != nil || in.appliesToIDSet {
		appliesID = in.AppliesToID
	}
	if in.TargetUserID != nil || in.targetUserIDSet {
		targetUserID = in.TargetUserID
	}
	if in.ProjectID != nil || in.projectIDSet {
		projectID = in.ProjectID
	}
	if in.TaskID != nil || in.taskIDSet {
		taskID = in.TaskID
	}
	if in.TargetID != nil && *in.TargetID != "" {
		if effType == AppliesToUser && targetUserID == nil {
			targetUserID = in.TargetID
		} else if appliesID == nil {
			appliesID = in.TargetID
		}
	}
	if effType == AppliesToUser && targetUserID == nil && appliesID != nil {
		targetUserID, appliesID = appliesID, nil
	}

	switch effType {
	case AppliesToOrg:
		appliesID, targetUserID, projectID, taskID = nil, nil, nil, nil
	case AppliesToUser:
		appliesID = nil
		if targetUserID == nil || !helpers.IsValidUUID(*targetUserID) {
			return nil, NewFieldValidationError("targetUserId", "targetUserId must be a valid UUID for USER scope.")
		}
	case AppliesToDepartment, AppliesToTeam, AppliesToProject, AppliesToTask, AppliesToActivity:
		targetUserID = nil
		if appliesID == nil || !helpers.IsValidUUID(*appliesID) {
			return nil, NewFieldValidationError("appliesToId", "appliesToId must be a valid UUID for the selected scope.")
		}
	}

	effectiveAmount := before.Amount
	if in.Amount != nil {
		effectiveAmount = *in.Amount
	}
	effectiveMax := before.MaxPenalty
	if in.MaxPenalty != nil || in.maxPenaltySet {
		effectiveMax = in.MaxPenalty
	}
	if effectiveMax != nil && *effectiveMax < effectiveAmount {
		return nil, NewFieldValidationError("maxPenalty", "maxPenalty must be at least amount.")
	}

	resolvedProjectID, resolvedTaskID, fieldErrors, err := s.store.ValidatePolicyContext(
		ctx, orgID, effType, derefStr(appliesID), derefStr(targetUserID), derefStr(projectID), derefStr(taskID),
	)
	if err != nil {
		return nil, err
	}
	if len(fieldErrors) != 0 {
		return nil, newPolicyFieldErrors(fieldErrors)
	}
	if err := s.authorizePolicyScope(ctx, orgID, actorID, "update", effType, appliesID, targetUserID); err != nil {
		return nil, err
	}

	in.AppliesToType = &effType
	in.AppliesToID = optionalIDOrEmpty(appliesID)
	in.TargetUserID = optionalIDOrEmpty(targetUserID)
	in.ProjectID = optionalIDOrEmpty(optionalID(resolvedProjectID))
	in.TaskID = optionalIDOrEmpty(optionalID(resolvedTaskID))
	after, err := s.store.UpdatePolicy(ctx, orgID, policyID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, &actorID, meta, "penalties.policy_updated", "penalty_policy", policyID, before, after)
	return after, nil
}

func optionalID(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func optionalIDOrEmpty(value *string) *string {
	if value == nil {
		empty := ""
		return &empty
	}
	return value
}

func newPolicyFieldErrors(fields map[string]string) *AppError {
	err := NewValidationError("One or more policy fields are invalid.")
	err.FieldErrors = fields
	return err
}

// --- Evaluator Penalty Review, Apply & Waive ---

func (s *Service) ListPenalties(ctx context.Context, orgID, viewerID, projectID, userID, status string, lp helpers.ListParams) (helpers.PagedResult[ScoreAdjustment], error) {
	if projectID != "" && !helpers.IsValidUUID(projectID) {
		return helpers.PagedResult[ScoreAdjustment]{}, NewValidationError("projectId must be a valid UUID.")
	}
	if userID != "" && !helpers.IsValidUUID(userID) {
		return helpers.PagedResult[ScoreAdjustment]{}, NewValidationError("userId must be a valid UUID.")
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != "" && status != StatusProposed && status != StatusApplied && status != StatusWaived {
		return helpers.PagedResult[ScoreAdjustment]{}, NewValidationError("status must be PROPOSED, APPLIED, or WAIVED.")
	}

	canOrg, canDept, err := s.evaluatorCapabilities(ctx, orgID, viewerID)
	if err != nil {
		return helpers.PagedResult[ScoreAdjustment]{}, err
	}
	if !canOrg && !canDept {
		return helpers.PagedResult[ScoreAdjustment]{}, ErrForbidden
	}

	items, total, err := s.store.ListPenalties(ctx, orgID, viewerID, !canOrg, projectID, userID, status, lp)
	if err != nil {
		return helpers.PagedResult[ScoreAdjustment]{}, err
	}
	return helpers.PagedResult[ScoreAdjustment]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) ApplyPenalty(ctx context.Context, orgID, actorID, adjustmentID string, meta RequestMeta) (*ScoreAdjustment, error) {
	if err := s.ensureCanActOnAdjustment(ctx, orgID, actorID, adjustmentID); err != nil {
		return nil, err
	}
	before, after, err := s.store.ApplyPenalty(ctx, orgID, actorID, adjustmentID, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, &actorID, meta, "penalties.penalty_applied", "score_adjustment", adjustmentID, before, after)
	return after, nil
}

func (s *Service) WaivePenalty(ctx context.Context, orgID, actorID, adjustmentID string, in WaivePenaltyInput, meta RequestMeta) (*ScoreAdjustment, error) {
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return nil, NewValidationError("Waive reason is required.")
	}
	if err := s.ensureCanActOnAdjustment(ctx, orgID, actorID, adjustmentID); err != nil {
		return nil, err
	}
	before, after, err := s.store.WaivePenalty(ctx, orgID, actorID, adjustmentID, reason, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, &actorID, meta, "penalties.penalty_waived", "score_adjustment", adjustmentID, before, after)
	return after, nil
}

// ListMyPenalties returns the authenticated user's own adjustments masked by FR-EVL-11 visibility policy.
func (s *Service) ListMyPenalties(ctx context.Context, orgID, userID string, lp helpers.ListParams) (MyPenaltiesPage, error) {
	level, err := s.store.GetUserVisibilityLevel(ctx, orgID, userID)
	if err != nil {
		return MyPenaltiesPage{}, err
	}
	if level == VisibilityHidden {
		return MyPenaltiesPage{
			Visibility: VisibilityHidden,
			Items:      []MyPenalty{},
			Total:      0,
			Page:       lp.Page,
			PageSize:   lp.PageSize,
		}, nil
	}

	raw, total, err := s.store.ListMyPenalties(ctx, orgID, userID, lp)
	if err != nil {
		return MyPenaltiesPage{}, err
	}
	out := make([]MyPenalty, 0, len(raw))
	for _, a := range raw {
		if masked, ok := MaskPenaltyForUser(a, level); ok {
			out = append(out, masked)
		}
	}
	return MyPenaltiesPage{
		Visibility: level,
		Items:      out,
		Total:      total,
		Page:       lp.Page,
		PageSize:   lp.PageSize,
	}, nil
}

// --- Nightly Job & Task Hook ---

// SyncTaskPenalties implements tasks.PenaltySyncHook to immediately recalculate PROPOSED penalties
// when a task is completed, reopened, or has its due date edited.
func (s *Service) SyncTaskPenalties(ctx context.Context, orgID, taskID, actorID string) error {
	var actorPtr *string
	if actorID != "" {
		actorPtr = &actorID
	}
	_, err := s.evaluateOrg(ctx, orgID, taskID, actorPtr, RequestMeta{Channel: "web"})
	return err
}

// RunPenaltyJob evaluates all organizations idempotently (safe to run repeatedly).
func (s *Service) RunPenaltyJob(ctx context.Context) ([]PenaltyJobResult, error) {
	orgIDs, err := s.store.ListOrganizationIDs(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]PenaltyJobResult, 0, len(orgIDs))
	for _, orgID := range orgIDs {
		res, err := s.evaluateOrg(ctx, orgID, "", nil, RequestMeta{Channel: "scheduler"})
		if err != nil {
			return results, err
		}
		results = append(results, res)
	}
	return results, nil
}

// RunPenaltyJobForOrg evaluates one organization idempotently (ideal for tests and scoped runs).
func (s *Service) RunPenaltyJobForOrg(ctx context.Context, orgID string) (PenaltyJobResult, error) {
	return s.evaluateOrg(ctx, orgID, "", nil, RequestMeta{Channel: "scheduler"})
}

func (s *Service) evaluateOrg(ctx context.Context, orgID, taskFilter string, actorID *string, meta RequestMeta) (PenaltyJobResult, error) {
	now := s.nowFn()
	if err := s.store.EnsureDefaultPolicy(ctx, orgID); err != nil {
		return PenaltyJobResult{}, err
	}
	candidates, err := s.store.ListEvaluationCandidates(ctx, orgID, taskFilter)
	if err != nil {
		return PenaltyJobResult{}, err
	}

	res := PenaltyJobResult{OrgID: orgID}
	proposedByProject := make(map[string]int)

	for _, c := range candidates {
		res.Evaluated++
		loc := s.resolveLoc(c.OrgTimezone)
		policy, err := s.store.ResolvePolicyForTask(ctx, c.OrgID, c.TaskID, c.ProjectID, c.UserID, c.ActivityID)
		if err != nil {
			return res, err
		}

		// Rule 10: Single pre-late reminder when task is due within 24h before cutoff (without confidential totals)
		if policy != nil && policy.Active && c.AssigneeStatus != "DONE" && IsWithinDueSoonWindow(c.DueDate, policy.GraceHours, now, loc) {
			if s.notifyHook != nil {
				if err := s.notifyHook.NotifyDueSoon(ctx, c.OrgID, c.UserID, c.TaskID, c.TaskKey, c.TaskTitle, c.DueDate); err != nil {
					return res, err
				}
				res.RemindersSent++
			} else {
				sent, err := s.store.CreateDueSoonReminderIfNotSent(
					ctx,
					c.OrgID,
					c.UserID,
					c.TaskID,
					"Task due soon reminder",
					fmt.Sprintf("Task %s (%s) is due on %s. Please complete it before the deadline.", c.TaskKey, c.TaskTitle, c.DueDate),
				)
				if err != nil {
					return res, err
				}
				if sent {
					res.RemindersSent++
				}
			}
		}

		if c.ExistingStatus != nil && *c.ExistingStatus != StatusProposed {
			res.SkippedUnmodified++
			continue
		}

		if policy == nil || !policy.Active {
			if c.ExistingStatus != nil && *c.ExistingStatus == StatusProposed {
				reason := "POLICY_INACTIVE"
				before, after, changed, err := s.store.UpsertProposedAdjustment(ctx, c.OrgID, c.TaskID, c.UserID, nil, c.ModelID, 0, 0, c.AssigneeStatus != "DONE", &reason, now)
				if err != nil {
					return res, err
				}
				if changed {
					res.ProposedUpdated++
					s.recordAudit(ctx, c.OrgID, actorID, meta, "penalties.penalty_recalculated", "score_adjustment", after.ID, before, after)
				}
			}
			continue
		}

		isProvisional := c.AssigneeStatus != "DONE" || c.CompletedAt == nil
		refTime := now
		if !isProvisional {
			refTime = *c.CompletedAt
		}

		daysLate := ComputeDaysLate(c.DueDate, policy.GraceHours, refTime, loc)
		if daysLate == 0 {
			if c.ExistingStatus != nil && *c.ExistingStatus == StatusProposed {
				reason := "ON_TIME"
				before, after, changed, err := s.store.UpsertProposedAdjustment(ctx, c.OrgID, c.TaskID, c.UserID, &policy.ID, c.ModelID, 0, 0, isProvisional, &reason, now)
				if err != nil {
					return res, err
				}
				if changed {
					res.ProposedUpdated++
					s.recordAudit(ctx, c.OrgID, actorID, meta, "penalties.penalty_recalculated", "score_adjustment", after.ID, before, after)
				}
			}
			continue
		}

		exReason, err := s.store.FindExemptionReason(ctx, c.OrgID, c.TaskID, c.UserID, c.DueDate, policy.GraceHours, c.OrgTimezone, refTime)
		if err != nil {
			return res, err
		}

		var amount float64
		var exPtr *string
		if exReason != "" {
			res.ExemptCount++
			exPtr = &exReason
			daysLate = 0
			amount = 0
		} else {
			baseScore := c.ModelMax
			if c.RawTaskScore != nil && *c.RawTaskScore > 0 {
				baseScore = *c.RawTaskScore
			}
			amount = ComputePenaltyAmount(policy, daysLate, baseScore)
		}

		before, after, changed, err := s.store.UpsertProposedAdjustment(
			ctx, c.OrgID, c.TaskID, c.UserID, &policy.ID, c.ModelID,
			daysLate, amount, isProvisional, exPtr, now,
		)
		if err != nil {
			return res, err
		}
		if !changed {
			res.SkippedUnmodified++
			continue
		}

		if before == nil {
			res.ProposedCreated++
			s.recordAudit(ctx, c.OrgID, actorID, meta, "penalties.penalty_proposed", "score_adjustment", after.ID, nil, after)
			if amount > 0 {
				proposedByProject[c.ProjectID]++
				if isProvisional && s.notifyHook != nil {
					_ = s.notifyHook.NotifyOverdue(ctx, c.OrgID, c.UserID, c.TaskID, c.TaskKey, c.TaskTitle, c.DueDate)
				}
			}
		} else {
			res.ProposedUpdated++
			s.recordAudit(ctx, c.OrgID, actorID, meta, "penalties.penalty_recalculated", "score_adjustment", after.ID, before, after)
		}
	}

	// Rule 10: Notify project evaluators when new proposed penalties are generated (without confidential totals)
	for projID, count := range proposedByProject {
		evaluators, err := s.store.ListEvaluatorIDsForProject(ctx, orgID, projID)
		if err != nil {
			return res, err
		}
		for _, evID := range evaluators {
			if s.notifyHook != nil {
				if err := s.notifyHook.NotifyPenaltyProposed(ctx, orgID, evID, projID, count); err != nil {
					return res, err
				}
			} else {
				err := s.store.CreateEvaluatorNotice(
					ctx, orgID, evID,
					"Pending late penalties for review",
					fmt.Sprintf("%d new late-submission penalty proposal(s) await evaluation review.", count),
					"project", projID,
				)
				if err != nil {
					return res, err
				}
			}
			res.EvaluatorNotices++
		}
	}

	return res, nil
}

// --- Pure Business Calculation Functions (Unit-Testable) ---

// ComputeDaysLate calculates whole calendar days past (end of dueDate in org timezone + graceHours).
func ComputeDaysLate(dueDate string, graceHours int, refTime time.Time, loc *time.Location) int {
	if dueDate == "" {
		return 0
	}
	if loc == nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	dueParsed, err := time.ParseInLocation("2006-01-02", dueDate, loc)
	if err != nil {
		return 0
	}
	cutoff := dueParsed.AddDate(0, 0, 1).Add(time.Duration(graceHours) * time.Hour)
	refLocal := refTime.In(loc)
	if !refLocal.After(cutoff) {
		return 0
	}
	cutoffLocal := cutoff.In(loc)
	refDay := time.Date(refLocal.Year(), refLocal.Month(), refLocal.Day(), 0, 0, 0, 0, time.UTC)
	cutoffDay := time.Date(cutoffLocal.Year(), cutoffLocal.Month(), cutoffLocal.Day(), 0, 0, 0, 0, time.UTC)
	days := int(refDay.Sub(cutoffDay)/(24*time.Hour)) + 1
	if days < 1 {
		return 1
	}
	return days
}

// IsWithinDueSoonWindow returns true within the 24 hours immediately preceding the task deadline cutoff.
func IsWithinDueSoonWindow(dueDate string, graceHours int, now time.Time, loc *time.Location) bool {
	if dueDate == "" {
		return false
	}
	if loc == nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	dueParsed, err := time.ParseInLocation("2006-01-02", dueDate, loc)
	if err != nil {
		return false
	}
	cutoff := dueParsed.AddDate(0, 0, 1).Add(time.Duration(graceHours) * time.Hour)
	localNow := now.In(loc)
	return localNow.After(cutoff.Add(-24*time.Hour)) && !localNow.After(cutoff)
}

// ComputePenaltyAmount computes the penalty amount under FIXED_PER_DAY or PERCENT_PER_DAY and enforces max_penalty.
func ComputePenaltyAmount(policy *PenaltyPolicy, daysLate int, baseScore float64) float64 {
	if policy == nil || !policy.Active || daysLate <= 0 {
		return 0
	}
	var raw float64
	switch policy.Mode {
	case ModeFixedPerDay:
		raw = policy.Amount * float64(daysLate)
	case ModePercentPerDay:
		if baseScore <= 0 {
			return 0
		}
		raw = baseScore * (policy.Amount / 100.0) * float64(daysLate)
	default:
		return 0
	}
	if policy.MaxPenalty != nil && raw > *policy.MaxPenalty {
		raw = *policy.MaxPenalty
	}
	if raw < 0 {
		raw = 0
	}
	return math.Round(raw*100) / 100
}

// MaskPenaltyForUser applies FR-EVL-11 visibility rules so confidential fields never leak.
func MaskPenaltyForUser(a ScoreAdjustment, visibility string) (MyPenalty, bool) {
	if visibility == VisibilityHidden || visibility == "" {
		return MyPenalty{}, false
	}
	out := MyPenalty{
		ID:            a.ID,
		TaskID:        a.TaskID,
		TaskKey:       a.TaskKey,
		TaskTitle:     a.TaskTitle,
		Kind:          a.Kind,
		Status:        a.Status,
		IsProvisional: a.IsProvisional,
		CreatedAt:     a.CreatedAt,
		UpdatedAt:     a.UpdatedAt,
	}
	switch visibility {
	case VisibilityRemarksOnly:
		out.ExemptionReason = a.ExemptionReason
		out.WaiveReason = a.WaiveReason
	case VisibilityTotalsOnly:
		d := a.DaysLate
		amt := a.Amount
		out.DaysLate = &d
		out.Amount = &amt
	case VisibilityFull:
		d := a.DaysLate
		amt := a.Amount
		out.DaysLate = &d
		out.Amount = &amt
		out.ExemptionReason = a.ExemptionReason
		out.WaiveReason = a.WaiveReason
	default:
		return MyPenalty{}, false
	}
	return out, true
}

// --- RBAC & Helpers ---

func (s *Service) evaluatorCapabilities(ctx context.Context, orgID, userID string) (canOrg bool, canDept bool, err error) {
	if s.rbac == nil {
		return false, false, nil
	}
	canOrg, err = s.rbac.Can(ctx, userID, "update", "evaluations", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
	if err != nil {
		return false, false, err
	}
	if canOrg {
		return true, true, nil
	}
	canDept, err = s.rbac.Can(ctx, userID, "update", "evaluations", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment})
	if err != nil {
		return false, false, err
	}
	return false, canDept, nil
}

func (s *Service) ensureCanActOnAdjustment(ctx context.Context, orgID, actorID, adjustmentID string) error {
	ref, err := s.store.GetPenaltyForAccess(ctx, orgID, adjustmentID)
	if err != nil {
		return err
	}
	if s.rbac == nil {
		return ErrForbidden
	}
	canOrg, err := s.rbac.Can(ctx, actorID, "update", "evaluations", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
	if err != nil {
		return err
	}
	if canOrg {
		return nil
	}
	if ref.OwnerID != nil && *ref.OwnerID == actorID {
		return nil
	}
	deptScope := rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment}
	if ref.DepartmentID != nil {
		deptScope.ScopeID = *ref.DepartmentID
	}
	allowed, err := s.rbac.Can(ctx, actorID, "update", "evaluations", deptScope)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}

func (s *Service) resolveLoc(tz string) *time.Location {
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return s.loc
}

func (s *Service) recordAudit(ctx context.Context, orgID string, userID *string, meta RequestMeta, action, entity, entityID string, before, after any) {
	if s.audit == nil {
		return
	}
	ch := meta.Channel
	if ch == "" {
		ch = "web"
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID:     &orgID,
		UserID:    userID,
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
