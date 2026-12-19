package projects

import (
	"context"
	"regexp"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
	"wmp/internal/rbac"
)

var projectKeyRegex = regexp.MustCompile(`^[A-Z][A-Z0-9_-]{1,15}$`)

// Service implements project, visibility, member role, and milestone business rules without HTTP details.
type Service struct {
	store Store
	rbac  *rbac.Service
	audit audit.Recorder
	nowFn func() time.Time
}

func NewService(store Store, rbacSvc *rbac.Service, aud audit.Recorder) *Service {
	return &Service{
		store: store,
		rbac:  rbacSvc,
		audit: aud,
		nowFn: func() time.Time { return time.Now().UTC() },
	}
}

// --- Categories ---

func (s *Service) ListCategories(ctx context.Context, orgID string, lp helpers.ListParams) (helpers.PagedResult[Category], error) {
	items, total, err := s.store.ListCategories(ctx, orgID, lp)
	if err != nil {
		return helpers.PagedResult[Category]{}, err
	}
	return helpers.PagedResult[Category]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) CreateCategory(ctx context.Context, orgID, actorID string, in CreateCategoryInput, meta RequestMeta) (*Category, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Name) < 2 || len(in.Name) > 80 {
		return nil, NewValidationError("Category name must be between 2 and 80 characters.")
	}
	cat, err := s.store.CreateCategory(ctx, orgID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.category_created", "project_category", cat.ID, nil, cat)
	return cat, nil
}

func (s *Service) UpdateCategory(ctx context.Context, orgID, actorID, categoryID string, in UpdateCategoryInput, meta RequestMeta) (*Category, error) {
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if len(trimmed) < 2 || len(trimmed) > 80 {
			return nil, NewValidationError("Category name must be between 2 and 80 characters.")
		}
		in.Name = &trimmed
	}
	cat, err := s.store.UpdateCategory(ctx, orgID, categoryID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.category_updated", "project_category", categoryID, nil, cat)
	return cat, nil
}

// --- Projects ---

func (s *Service) ListProjects(ctx context.Context, orgID, viewerID, status, categoryID string, lp helpers.ListParams) (helpers.PagedResult[Project], error) {
	canReadAll, isGuest, err := s.viewerCapabilities(ctx, orgID, viewerID)
	if err != nil {
		return helpers.PagedResult[Project]{}, err
	}
	items, total, err := s.store.ListProjects(ctx, orgID, viewerID, canReadAll, isGuest, strings.ToUpper(strings.TrimSpace(status)), categoryID, lp)
	if err != nil {
		return helpers.PagedResult[Project]{}, err
	}
	return helpers.PagedResult[Project]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

// GetProject enforces FR-RBAC-05 visibility (PRIVATE projects deny non-members with 403, AT-08).
func (s *Service) GetProject(ctx context.Context, orgID, viewerID, projectID string) (*Project, error) {
	proj, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanReadProject(ctx, orgID, viewerID, proj); err != nil {
		return nil, err
	}
	return proj, nil
}

func (s *Service) CreateProject(ctx context.Context, orgID, actorID string, in CreateProjectInput, meta RequestMeta) (*Project, error) {
	if s.rbac != nil {
		allowed, err := s.rbac.IsOrganizationOwnerOrAdmin(ctx, orgID, actorID)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, ErrForbidden
		}
	}

	in.Key = strings.ToUpper(strings.TrimSpace(in.Key))
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)

	if !projectKeyRegex.MatchString(in.Key) {
		return nil, NewValidationError("Project key must be 2-16 uppercase alphanumeric characters starting with a letter (e.g. ERP).")
	}
	if len(in.Name) < 2 || len(in.Name) > 120 {
		return nil, NewValidationError("Project name must be between 2 and 120 characters.")
	}

	vis := strings.ToUpper(strings.TrimSpace(in.Visibility))
	if vis == "" {
		vis = "TEAM"
	}
	if !isValidVisibility(vis) {
		return nil, NewValidationError("Visibility must be PRIVATE, TEAM, DEPARTMENT, or COMPANY.")
	}
	in.Visibility = vis

	rule := strings.ToUpper(strings.TrimSpace(in.CompletionRule))
	if rule == "" {
		rule = "ALL_DONE"
	}
	if !isValidCompletionRule(rule) {
		return nil, NewValidationError("completionRule must be ALL_DONE, ANY_DONE, or MANUAL.")
	}
	in.CompletionRule = rule

	status := strings.ToUpper(strings.TrimSpace(in.Status))
	if status == "" {
		status = "PLANNED"
	}
	if !isValidProjectStatus(status) {
		return nil, NewValidationError("Status must be PLANNED, ACTIVE, ON_HOLD, COMPLETED, or ARCHIVED.")
	}
	in.Status = status

	if err := validateOptionalDateRange(in.StartDate, in.EndDate); err != nil {
		return nil, err
	}
	startAt, endAt, startDate, endDate, err := resolveProjectTimestamps(in.StartAt, in.DueAt, in.StartDate, in.EndDate)
	if err != nil {
		return nil, err
	}
	if startAt != nil && startAt.Before(s.nowFn().UTC()) && s.rbac != nil {
		isAdmin, err := s.rbac.Can(ctx, actorID, "create", "roles", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
		if err != nil {
			return nil, err
		}
		if !isAdmin {
			return nil, NewValidationError("Only ADMIN can create a project with startAt in the past.")
		}
	}
	in.StartAt, in.DueAt, in.StartDate, in.EndDate = startAt, endAt, startDate, endDate
	if err := s.validateOrgRefs(ctx, orgID, in.CategoryID, in.DepartmentID, in.TeamID, in.OwnerID); err != nil {
		return nil, err
	}

	proj, err := s.store.CreateProject(ctx, orgID, actorID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.project_created", "project", proj.ID, nil, proj)
	return proj, nil
}

func (s *Service) UpdateProject(ctx context.Context, orgID, actorID, projectID string, in UpdateProjectInput, meta RequestMeta) (*Project, error) {
	before, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanManageProject(ctx, orgID, actorID, before); err != nil {
		return nil, err
	}

	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if len(trimmed) < 2 || len(trimmed) > 120 {
			return nil, NewValidationError("Project name must be between 2 and 120 characters.")
		}
		in.Name = &trimmed
	}
	if in.Visibility != nil {
		vis := strings.ToUpper(strings.TrimSpace(*in.Visibility))
		if !isValidVisibility(vis) {
			return nil, NewValidationError("Visibility must be PRIVATE, TEAM, DEPARTMENT, or COMPANY.")
		}
		in.Visibility = &vis
	}
	if in.CompletionRule != nil {
		rule := strings.ToUpper(strings.TrimSpace(*in.CompletionRule))
		if !isValidCompletionRule(rule) {
			return nil, NewValidationError("completionRule must be ALL_DONE, ANY_DONE, or MANUAL.")
		}
		in.CompletionRule = &rule
	}
	if in.Status != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.Status))
		if !isValidProjectStatus(st) {
			return nil, NewValidationError("Status must be PLANNED, ACTIVE, ON_HOLD, COMPLETED, or ARCHIVED.")
		}
		in.Status = &st
	}

	sd := before.StartDate
	if in.StartDate != nil {
		if *in.StartDate == "" {
			sd = nil
		} else {
			sd = in.StartDate
		}
	}
	ed := before.EndDate
	if in.EndDate != nil {
		if *in.EndDate == "" {
			ed = nil
		} else {
			ed = in.EndDate
		}
	}
	if err := validateOptionalDateRange(sd, ed); err != nil {
		return nil, err
	}
	startAtInput, dueAtInput := in.StartAt, in.DueAt
	if startAtInput == nil && in.StartDate == nil {
		startAtInput = before.StartAt
	}
	if dueAtInput == nil && in.EndDate == nil {
		dueAtInput = before.DueAt
	}
	startAt, dueAt, startDate, endDate, err := resolveProjectTimestamps(startAtInput, dueAtInput, sd, ed)
	if err != nil {
		return nil, err
	}
	in.StartAt, in.DueAt, in.StartDate, in.EndDate = startAt, dueAt, startDate, endDate
	if err := s.validateOrgRefs(ctx, orgID, in.CategoryID, in.DepartmentID, in.TeamID, in.OwnerID); err != nil {
		return nil, err
	}

	after, err := s.store.UpdateProject(ctx, orgID, projectID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.project_updated", "project", projectID, before, after)
	return after, nil
}

// DeleteProject archives the project if it has tasks (FR-PRJ-10) or deletes it if empty.
func (s *Service) DeleteProject(ctx context.Context, orgID, actorID, projectID string, meta RequestMeta) (*DeleteProjectResult, error) {
	before, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanManageProject(ctx, orgID, actorID, before); err != nil {
		return nil, err
	}
	res, err := s.store.ArchiveOrDeleteProject(ctx, orgID, projectID, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.project_removed", "project", projectID, before, res)
	return res, nil
}

// --- Members ---

func (s *Service) ListMembers(ctx context.Context, orgID, viewerID, projectID string, lp helpers.ListParams) (helpers.PagedResult[ProjectMember], error) {
	proj, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return helpers.PagedResult[ProjectMember]{}, err
	}
	if err := s.ensureCanReadProject(ctx, orgID, viewerID, proj); err != nil {
		return helpers.PagedResult[ProjectMember]{}, err
	}
	items, total, err := s.store.ListProjectMembers(ctx, orgID, projectID, lp)
	if err != nil {
		return helpers.PagedResult[ProjectMember]{}, err
	}
	return helpers.PagedResult[ProjectMember]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) AddMember(ctx context.Context, orgID, actorID, projectID string, in AddProjectMemberInput, meta RequestMeta) (*ProjectMember, error) {
	proj, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanManageProject(ctx, orgID, actorID, proj); err != nil {
		return nil, err
	}
	ok, err := s.store.UserExistsInOrg(ctx, orgID, in.UserID)
	if err != nil || !ok {
		return nil, ErrNotFound
	}
	roleID, err := s.store.ResolveRoleID(ctx, orgID, in.RoleID, in.RoleName)
	if err != nil {
		return nil, err
	}
	m, err := s.store.UpsertProjectMember(ctx, orgID, projectID, in.UserID, roleID)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.member_added", "project", projectID, nil, m)
	return m, nil
}

func (s *Service) UpdateMemberRole(ctx context.Context, orgID, actorID, projectID, targetUserID string, in UpdateProjectMemberInput, meta RequestMeta) (*ProjectMember, error) {
	proj, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanManageProject(ctx, orgID, actorID, proj); err != nil {
		return nil, err
	}
	ok, err := s.store.UserExistsInOrg(ctx, orgID, targetUserID)
	if err != nil || !ok {
		return nil, ErrNotFound
	}
	roleID, err := s.store.ResolveRoleID(ctx, orgID, in.RoleID, in.RoleName)
	if err != nil {
		return nil, err
	}
	m, err := s.store.UpsertProjectMember(ctx, orgID, projectID, targetUserID, roleID)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.member_role_updated", "project", projectID, nil, m)
	return m, nil
}

func (s *Service) RemoveMember(ctx context.Context, orgID, actorID, projectID, targetUserID string, meta RequestMeta) error {
	proj, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return err
	}
	if err := s.ensureCanManageProject(ctx, orgID, actorID, proj); err != nil {
		return err
	}
	if err := s.store.RemoveProjectMember(ctx, orgID, projectID, targetUserID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.member_removed", "project", projectID, map[string]string{"userId": targetUserID}, nil)
	return nil
}

// --- Milestones ---

func (s *Service) ListMilestones(ctx context.Context, orgID, viewerID, projectID string, lp helpers.ListParams) (helpers.PagedResult[Milestone], error) {
	proj, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return helpers.PagedResult[Milestone]{}, err
	}
	if err := s.ensureCanReadProject(ctx, orgID, viewerID, proj); err != nil {
		return helpers.PagedResult[Milestone]{}, err
	}
	items, total, err := s.store.ListMilestones(ctx, orgID, projectID, lp)
	if err != nil {
		return helpers.PagedResult[Milestone]{}, err
	}
	return helpers.PagedResult[Milestone]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) CreateMilestone(ctx context.Context, orgID, actorID, projectID string, in CreateMilestoneInput, meta RequestMeta) (*Milestone, error) {
	proj, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanManageProject(ctx, orgID, actorID, proj); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Name) < 2 || len(in.Name) > 120 {
		return nil, NewValidationError("Milestone name must be between 2 and 120 characters.")
	}
	if in.DueDate != nil && *in.DueDate != "" {
		if _, err := time.Parse("2006-01-02", *in.DueDate); err != nil {
			return nil, NewValidationError("dueDate must be YYYY-MM-DD.")
		}
	}
	st := strings.ToUpper(strings.TrimSpace(in.Status))
	if st == "" {
		st = "OPEN"
	}
	if !isValidMilestoneStatus(st) {
		return nil, NewValidationError("Milestone status must be OPEN, COMPLETED, or ARCHIVED.")
	}
	in.Status = st

	m, err := s.store.CreateMilestone(ctx, orgID, projectID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.milestone_created", "milestone", m.ID, nil, m)
	return m, nil
}

func (s *Service) UpdateMilestone(ctx context.Context, orgID, actorID, projectID, milestoneID string, in UpdateMilestoneInput, meta RequestMeta) (*Milestone, error) {
	proj, err := s.store.GetProject(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanManageProject(ctx, orgID, actorID, proj); err != nil {
		return nil, err
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if len(trimmed) < 2 || len(trimmed) > 120 {
			return nil, NewValidationError("Milestone name must be between 2 and 120 characters.")
		}
		in.Name = &trimmed
	}
	if in.DueDate != nil && *in.DueDate != "" {
		if _, err := time.Parse("2006-01-02", *in.DueDate); err != nil {
			return nil, NewValidationError("dueDate must be YYYY-MM-DD.")
		}
	}
	if in.Status != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.Status))
		if !isValidMilestoneStatus(st) {
			return nil, NewValidationError("Milestone status must be OPEN, COMPLETED, or ARCHIVED.")
		}
		in.Status = &st
	}
	m, err := s.store.UpdateMilestone(ctx, orgID, projectID, milestoneID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "projects.milestone_updated", "milestone", milestoneID, nil, m)
	return m, nil
}

func (s *Service) viewerCapabilities(ctx context.Context, orgID, userID string) (canReadAll bool, isGuest bool, err error) {
	if s.rbac == nil {
		return false, false, nil
	}
	canReadAll, err = s.rbac.IsOrganizationOwnerOrAdmin(ctx, orgID, userID)
	if err != nil {
		return false, false, err
	}
	// Guests do not have users:read permission (FR-RBAC-07) and can only see explicitly shared projects (BR-13).
	canReadUsers, err := s.rbac.Can(ctx, userID, "read", "users", rbac.Scope{OrgID: orgID, Type: rbac.ScopeTeam})
	if err != nil {
		return false, false, err
	}
	isGuest = !canReadUsers
	return canReadAll, isGuest, nil
}

func (s *Service) ensureCanReadProject(ctx context.Context, orgID, userID string, proj *Project) error {
	canReadAll, isGuest, err := s.viewerCapabilities(ctx, orgID, userID)
	if err != nil {
		return err
	}
	if canReadAll {
		return nil
	}
	ok, err := s.store.CanUserAccessProject(ctx, orgID, userID, proj, isGuest)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func (s *Service) ensureCanManageProject(ctx context.Context, orgID, userID string, proj *Project) error {
	if err := s.ensureCanReadProject(ctx, orgID, userID, proj); err != nil {
		return err
	}
	if proj.OwnerID != nil && *proj.OwnerID == userID {
		return nil
	}
	// Allow organization/department/team level project updaters or project-level MANAGER/TEAM_LEAD/OWNER/ADMIN.
	if s.rbac != nil {
		if ok, err := s.rbac.Can(ctx, userID, "update", "projects", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment}); err == nil && ok {
			return nil
		}
		if ok, err := s.rbac.Can(ctx, userID, "update", "projects", rbac.Scope{OrgID: orgID, Type: rbac.ScopeProject, ScopeID: proj.ID}); err == nil && ok {
			return nil
		}
	}
	roleName, err := s.store.GetProjectMemberRole(ctx, orgID, proj.ID, userID)
	if err != nil {
		return err
	}
	switch strings.ToUpper(roleName) {
	case "OWNER", "ADMIN", "MANAGER", "TEAM_LEAD":
		return nil
	default:
		return ErrForbidden
	}
}

func (s *Service) validateOrgRefs(ctx context.Context, orgID string, catID, deptID, teamID, ownerID *string) error {
	if catID != nil && *catID != "" {
		ok, err := s.store.CategoryExistsInOrg(ctx, orgID, *catID)
		if err != nil || !ok {
			return NewValidationError("categoryId not found in this organization.")
		}
	}
	if deptID != nil && *deptID != "" {
		ok, err := s.store.DepartmentExistsInOrg(ctx, orgID, *deptID)
		if err != nil || !ok {
			return NewValidationError("departmentId not found in this organization.")
		}
	}
	if teamID != nil && *teamID != "" {
		ok, err := s.store.TeamExistsInOrg(ctx, orgID, *teamID)
		if err != nil || !ok {
			return NewValidationError("teamId not found in this organization.")
		}
	}
	if ownerID != nil && *ownerID != "" {
		ok, err := s.store.UserExistsInOrg(ctx, orgID, *ownerID)
		if err != nil || !ok {
			return NewValidationError("ownerId not found in this organization.")
		}
	}
	return nil
}

func (s *Service) recordAudit(ctx context.Context, orgID, actorID string, meta RequestMeta, action, entity, entityID string, before, after any) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID:     &orgID,
		UserID:    &actorID,
		Channel:   "web",
		Action:    action,
		Entity:    entity,
		EntityID:  &entityID,
		Before:    before,
		After:     after,
		IP:        meta.IP,
		RequestID: meta.RequestID,
	})
}

func validateOptionalDateRange(startPtr, endPtr *string) error {
	var sd, ed time.Time
	var hasStart, hasEnd bool
	if startPtr != nil && strings.TrimSpace(*startPtr) != "" {
		parsed, err := time.Parse("2006-01-02", strings.TrimSpace(*startPtr))
		if err != nil {
			return NewValidationError("startDate must be YYYY-MM-DD.")
		}
		sd = parsed
		hasStart = true
	}
	if endPtr != nil && strings.TrimSpace(*endPtr) != "" {
		parsed, err := time.Parse("2006-01-02", strings.TrimSpace(*endPtr))
		if err != nil {
			return NewValidationError("endDate must be YYYY-MM-DD.")
		}
		ed = parsed
		hasEnd = true
	}
	if hasStart && hasEnd && ed.Before(sd) {
		return NewValidationError("endDate must be on or after startDate.")
	}
	return nil
}

func coalesceTime(primary, fallback *time.Time) *time.Time {
	if primary != nil {
		return primary
	}
	return fallback
}

// resolveProjectTimestamps keeps the legacy date fields as derived read-only
// compatibility values while validating and storing the canonical timestamps.
func resolveProjectTimestamps(startAt, dueAt *time.Time, startDate, endDate *string) (*time.Time, *time.Time, *string, *string, error) {
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}

	if startAt == nil && startDate != nil && strings.TrimSpace(*startDate) != "" {
		t, parseErr := time.ParseInLocation("2006-01-02", strings.TrimSpace(*startDate), loc)
		if parseErr != nil {
			return nil, nil, nil, nil, NewValidationError("startDate must be YYYY-MM-DD.")
		}
		t = time.Date(t.Year(), t.Month(), t.Day(), 9, 0, 0, 0, loc).UTC()
		startAt = &t
	}
	if dueAt == nil && endDate != nil && strings.TrimSpace(*endDate) != "" {
		t, parseErr := time.ParseInLocation("2006-01-02", strings.TrimSpace(*endDate), loc)
		if parseErr != nil {
			return nil, nil, nil, nil, NewValidationError("endDate must be YYYY-MM-DD.")
		}
		t = time.Date(t.Year(), t.Month(), t.Day(), 17, 0, 0, 0, loc).UTC()
		dueAt = &t
	}
	if startAt != nil && dueAt != nil && !dueAt.After(*startAt) {
		return nil, nil, nil, nil, NewValidationError("dueAt must be after startAt.")
	}

	if startAt != nil {
		local := startAt.In(loc)
		sd := local.Format("2006-01-02")
		startDate = &sd
	}
	if dueAt != nil {
		local := dueAt.In(loc)
		ed := local.Format("2006-01-02")
		endDate = &ed
	}
	return startAt, dueAt, startDate, endDate, nil
}

func isValidVisibility(v string) bool {
	return v == "PRIVATE" || v == "TEAM" || v == "DEPARTMENT" || v == "COMPANY"
}

func isValidCompletionRule(r string) bool {
	return r == "ALL_DONE" || r == "ANY_DONE" || r == "MANUAL"
}

func isValidProjectStatus(s string) bool {
	return s == "PLANNED" || s == "ACTIVE" || s == "ON_HOLD" || s == "COMPLETED" || s == "ARCHIVED"
}

func isValidMilestoneStatus(s string) bool {
	return s == "OPEN" || s == "COMPLETED" || s == "ARCHIVED"
}
