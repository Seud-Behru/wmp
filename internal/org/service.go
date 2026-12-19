package org

import (
	"context"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
	"wmp/internal/rbac"
)

// LateJoinerHook notifies task assignment sync when a user joins a team, group, or program (FR-TSK-04, AT-03).
type LateJoinerHook interface {
	SyncLateJoiner(ctx context.Context, orgID, sourceType, sourceID, userID, actorID string) error
}

type LeadershipNotifyHook interface {
	NotifyLeadershipChanged(ctx context.Context, orgID, userID, role, entityID string) error
}

// Service implements organization structure and people directory rules without HTTP details.
type Service struct {
	store            Store
	rbac             *rbac.Service
	audit            audit.Recorder
	lateJoiner       LateJoinerHook
	leadershipNotify LeadershipNotifyHook
	nowFn            func() time.Time
}

func NewService(store Store, rbacSvc *rbac.Service, aud audit.Recorder) *Service {
	return &Service{
		store: store,
		rbac:  rbacSvc,
		audit: aud,
		nowFn: func() time.Time { return time.Now().UTC() },
	}
}

// SetLateJoinerHook wires automatic task assignment when members join teams, groups, or programs.
func (s *Service) SetLateJoinerHook(hook LateJoinerHook) {
	s.lateJoiner = hook
}

func (s *Service) SetLeadershipNotifyHook(hook LeadershipNotifyHook) {
	s.leadershipNotify = hook
}

// --- Departments ---

func (s *Service) ListDepartments(ctx context.Context, orgID string, parentID *string, lp helpers.ListParams) (helpers.PagedResult[Department], error) {
	items, total, err := s.store.ListDepartments(ctx, orgID, parentID, lp)
	if err != nil {
		return helpers.PagedResult[Department]{}, err
	}
	return helpers.PagedResult[Department]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) ListDepartmentsForViewer(ctx context.Context, orgID, viewerID string, parentID *string, lp helpers.ListParams) (helpers.PagedResult[Department], error) {
	deptUserID := ""
	if s.rbac != nil {
		orgAllowed, err := s.rbac.Can(ctx, viewerID, "read", "teams", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
		if err != nil {
			return helpers.PagedResult[Department]{}, err
		}
		if !orgAllowed {
			deptAllowed, err := s.rbac.Can(ctx, viewerID, "read", "teams", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment})
			if err != nil {
				return helpers.PagedResult[Department]{}, err
			}
			if deptAllowed {
				deptUserID = viewerID
			}
		}
	}
	items, total, err := s.store.ListDepartmentsScoped(ctx, orgID, deptUserID, parentID, lp)
	if err != nil {
		return helpers.PagedResult[Department]{}, err
	}
	return helpers.PagedResult[Department]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) GetDepartment(ctx context.Context, orgID, deptID string) (*Department, error) {
	return s.store.GetDepartment(ctx, orgID, deptID)
}

// CreateDepartment validates name and same-org parent/head before inserting into the department tree (FR-ORG-02).
func (s *Service) CreateDepartment(ctx context.Context, orgID, actorID string, in CreateDepartmentInput, meta RequestMeta) (*Department, error) {
	if s.rbac != nil {
		allowed, err := s.rbac.IsOrganizationOwnerOrAdmin(ctx, orgID, actorID)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, ErrForbidden
		}
	}

	in.Name = strings.TrimSpace(in.Name)
	if len(in.Name) < 2 || len(in.Name) > 120 {
		return nil, NewValidationError("Department name must be between 2 and 120 characters.")
	}
	if in.ParentID != nil && *in.ParentID != "" {
		if _, err := s.store.GetDepartment(ctx, orgID, *in.ParentID); err != nil {
			return nil, NewValidationError("Parent department not found in this organization.")
		}
	}
	if in.HeadID != nil && *in.HeadID != "" {
		ok, err := s.store.UserExistsInOrg(ctx, orgID, *in.HeadID)
		if err != nil || !ok {
			return nil, NewValidationError("Department head must belong to this organization.")
		}
	}

	dept, err := s.store.CreateDepartment(ctx, orgID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.department_created", "department", dept.ID, nil, dept)
	return dept, nil
}

// UpdateDepartment prevents circular parent chains in the department tree (FR-ORG-02).
func (s *Service) UpdateDepartment(ctx context.Context, orgID, actorID, deptID string, in UpdateDepartmentInput, meta RequestMeta) (*Department, error) {
	before, err := s.store.GetDepartment(ctx, orgID, deptID)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if len(trimmed) < 2 || len(trimmed) > 120 {
			return nil, NewValidationError("Department name must be between 2 and 120 characters.")
		}
		in.Name = &trimmed
	}
	if in.ParentID != nil && *in.ParentID != "" {
		if *in.ParentID == deptID {
			return nil, NewValidationError("A department cannot be its own parent.")
		}
		if _, err := s.store.GetDepartment(ctx, orgID, *in.ParentID); err != nil {
			return nil, NewValidationError("Parent department not found in this organization.")
		}
		cycle, err := s.store.IsDepartmentDescendant(ctx, orgID, *in.ParentID, deptID)
		if err != nil {
			return nil, err
		}
		if cycle {
			return nil, NewValidationError("Circular department hierarchy is not allowed.")
		}
	}
	if in.HeadID != nil && *in.HeadID != "" {
		ok, err := s.store.UserExistsInOrg(ctx, orgID, *in.HeadID)
		if err != nil || !ok {
			return nil, NewValidationError("Department head must belong to this organization.")
		}
	}

	after, err := s.store.UpdateDepartment(ctx, orgID, deptID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.department_updated", "department", deptID, before, after)
	return after, nil
}

// SetDepartmentHead assigns one active user as the department head.
func (s *Service) SetDepartmentHead(ctx context.Context, orgID, actorID, deptID, userID string, meta RequestMeta) (*Department, error) {
	if userID == "" {
		return nil, NewValidationError("userId is required.")
	}
	dept, err := s.store.GetDepartment(ctx, orgID, deptID)
	if err != nil {
		return nil, err
	}
	user, err := s.store.GetUser(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	if user.Status != "ACTIVE" {
		return nil, NewValidationError("Department head must be an ACTIVE user.")
	}
	beforeHead := dept.HeadID
	after, err := s.store.UpdateDepartment(ctx, orgID, deptID, UpdateDepartmentInput{HeadID: &userID}, s.nowFn())
	if err != nil {
		return nil, err
	}
	if err := s.assignRole(ctx, orgID, userID, "DEPARTMENT_HEAD", "DEPARTMENT", &deptID); err != nil {
		return nil, err
	}
	if beforeHead != nil && *beforeHead != userID {
		_ = s.assignRole(ctx, orgID, *beforeHead, "EMPLOYEE", "ORGANIZATION", nil)
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.department_head_changed", "department", deptID,
		map[string]any{"headId": beforeHead}, map[string]any{"headId": userID})
	if s.leadershipNotify != nil {
		_ = s.leadershipNotify.NotifyLeadershipChanged(ctx, orgID, userID, "DEPARTMENT_HEAD", deptID)
	}
	return after, nil
}

func (s *Service) ListDepartmentMembers(ctx context.Context, orgID, deptID string, lp helpers.ListParams) (helpers.PagedResult[MemberSummary], error) {
	items, total, err := s.store.ListDepartmentMembers(ctx, orgID, deptID, lp)
	if err != nil {
		return helpers.PagedResult[MemberSummary]{}, err
	}
	return helpers.PagedResult[MemberSummary]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) AddDepartmentMember(ctx context.Context, orgID, actorID, deptID, userID string, meta RequestMeta) error {
	if err := s.store.AddDepartmentMember(ctx, orgID, deptID, userID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.department_member_added", "department", deptID, nil, map[string]string{"userId": userID})
	return nil
}

func (s *Service) RemoveDepartmentMember(ctx context.Context, orgID, actorID, deptID, userID string, meta RequestMeta) error {
	if err := s.store.RemoveDepartmentMember(ctx, orgID, deptID, userID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.department_member_removed", "department", deptID, map[string]string{"userId": userID}, nil)
	return nil
}

// --- Teams ---

func (s *Service) ListTeams(ctx context.Context, orgID string, deptID *string, lp helpers.ListParams) (helpers.PagedResult[Team], error) {
	items, total, err := s.store.ListTeams(ctx, orgID, deptID, lp)
	if err != nil {
		return helpers.PagedResult[Team]{}, err
	}
	return helpers.PagedResult[Team]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) ListTeamsForViewer(ctx context.Context, orgID, viewerID string, deptID *string, lp helpers.ListParams) (helpers.PagedResult[Team], error) {
	deptUserID := ""
	if s.rbac != nil {
		orgAllowed, err := s.rbac.Can(ctx, viewerID, "read", "teams", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
		if err != nil {
			return helpers.PagedResult[Team]{}, err
		}
		if !orgAllowed {
			deptAllowed, err := s.rbac.Can(ctx, viewerID, "read", "teams", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment})
			if err != nil {
				return helpers.PagedResult[Team]{}, err
			}
			if deptAllowed {
				deptUserID = viewerID
			}
		}
	}
	items, total, err := s.store.ListTeamsScoped(ctx, orgID, deptUserID, deptID, lp)
	if err != nil {
		return helpers.PagedResult[Team]{}, err
	}
	return helpers.PagedResult[Team]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) GetTeam(ctx context.Context, orgID, teamID string) (*Team, error) {
	return s.store.GetTeam(ctx, orgID, teamID)
}

func (s *Service) CreateTeam(ctx context.Context, orgID, actorID string, in CreateTeamInput, meta RequestMeta) (*Team, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Name) < 2 || len(in.Name) > 120 {
		return nil, NewValidationError("Team name must be between 2 and 120 characters.")
	}
	if in.DepartmentID != nil && *in.DepartmentID != "" {
		if _, err := s.store.GetDepartment(ctx, orgID, *in.DepartmentID); err != nil {
			return nil, NewValidationError("Department not found in this organization.")
		}
	}
	if in.LeadID != nil && *in.LeadID != "" {
		ok, err := s.store.UserExistsInOrg(ctx, orgID, *in.LeadID)
		if err != nil || !ok {
			return nil, NewValidationError("Team lead must belong to this organization.")
		}
	}
	team, err := s.store.CreateTeam(ctx, orgID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.team_created", "team", team.ID, nil, team)
	return team, nil
}

func (s *Service) UpdateTeam(ctx context.Context, orgID, actorID, teamID string, in UpdateTeamInput, meta RequestMeta) (*Team, error) {
	before, err := s.store.GetTeam(ctx, orgID, teamID)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if len(trimmed) < 2 || len(trimmed) > 120 {
			return nil, NewValidationError("Team name must be between 2 and 120 characters.")
		}
		in.Name = &trimmed
	}
	if in.DepartmentID != nil && *in.DepartmentID != "" {
		if _, err := s.store.GetDepartment(ctx, orgID, *in.DepartmentID); err != nil {
			return nil, NewValidationError("Department not found in this organization.")
		}
	}
	if in.LeadID != nil && *in.LeadID != "" {
		ok, err := s.store.UserExistsInOrg(ctx, orgID, *in.LeadID)
		if err != nil || !ok {
			return nil, NewValidationError("Team lead must belong to this organization.")
		}
	}
	after, err := s.store.UpdateTeam(ctx, orgID, teamID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.team_updated", "team", teamID, before, after)
	return after, nil
}

// SetTeamLead assigns one active team member as TEAM_LEADER.
func (s *Service) SetTeamLead(ctx context.Context, orgID, actorID, teamID, userID string, meta RequestMeta) (*Team, error) {
	team, err := s.store.GetTeam(ctx, orgID, teamID)
	if err != nil {
		return nil, err
	}
	if s.rbac != nil {
		effective, err := s.rbac.GetEffectivePermissions(ctx, orgID, actorID)
		if err != nil {
			return nil, err
		}
		if effective.Role != "ADMIN" && effective.Role != "OWNER" {
			allowed := false
			if effective.Role == "DEPARTMENT_HEAD" {
				for _, assignment := range effective.Roles {
					if assignment.RoleName == "DEPARTMENT_HEAD" && assignment.ScopeType == "DEPARTMENT" &&
						assignment.ScopeID != nil && team.DepartmentID != nil && *assignment.ScopeID == *team.DepartmentID {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				return nil, ErrForbidden
			}
		}
	}
	if strings.TrimSpace(userID) == "" {
		beforeLead := team.LeadID
		empty := ""
		after, err := s.store.UpdateTeam(ctx, orgID, teamID, UpdateTeamInput{LeadID: &empty}, s.nowFn())
		if err != nil {
			return nil, err
		}
		if beforeLead != nil {
			teams, _, err := s.store.ListTeams(ctx, orgID, team.DepartmentID, helpers.ListParams{Page: 1, PageSize: 1000})
			if err == nil {
				leadsAnotherTeam := false
				for _, candidate := range teams {
					if candidate.LeadID != nil && *candidate.LeadID == *beforeLead && candidate.ID != teamID {
						leadsAnotherTeam = true
						break
					}
				}
				if !leadsAnotherTeam {
					_ = s.assignRole(ctx, orgID, *beforeLead, "EMPLOYEE", "ORGANIZATION", nil)
				}
			}
		}
		s.recordAudit(ctx, orgID, actorID, meta, "org.team_lead_removed", "team", teamID,
			map[string]any{"leadId": beforeLead}, nil)
		if s.leadershipNotify != nil && beforeLead != nil {
			_ = s.leadershipNotify.NotifyLeadershipChanged(ctx, orgID, *beforeLead, "EMPLOYEE", teamID)
		}
		return after, nil
	}
	user, err := s.store.GetUser(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	if user.Status != "ACTIVE" {
		return nil, NewValidationError("Team lead must be an ACTIVE user.")
	}
	if team.DepartmentID == nil {
		return nil, NewValidationError("Team must belong to a department.")
	}
	isMember, err := s.store.IsDepartmentMember(ctx, orgID, *team.DepartmentID, userID)
	if err != nil {
		return nil, err
	}
	if !isMember {
		return nil, NewValidationError("Team lead must be a member of the team's department.")
	}

	beforeLead := team.LeadID
	after, err := s.store.UpdateTeam(ctx, orgID, teamID, UpdateTeamInput{LeadID: &userID}, s.nowFn())
	if err != nil {
		return nil, err
	}
	if err := s.assignRole(ctx, orgID, userID, "TEAM_LEADER", "TEAM", &teamID); err != nil {
		return nil, err
	}
	if beforeLead != nil && *beforeLead != userID {
		teams, _, err := s.store.ListTeams(ctx, orgID, team.DepartmentID, helpers.ListParams{Page: 1, PageSize: 1000})
		if err == nil {
			leadsAnotherTeam := false
			for _, candidate := range teams {
				if candidate.LeadID != nil && *candidate.LeadID == *beforeLead && candidate.ID != teamID {
					leadsAnotherTeam = true
					break
				}
			}
			if !leadsAnotherTeam {
				_ = s.assignRole(ctx, orgID, *beforeLead, "EMPLOYEE", "ORGANIZATION", nil)
			}
		}
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.team_lead_changed", "team", teamID,
		map[string]any{"leadId": beforeLead}, map[string]any{"leadId": userID})
	if s.leadershipNotify != nil {
		_ = s.leadershipNotify.NotifyLeadershipChanged(ctx, orgID, userID, "TEAM_LEADER", teamID)
	}
	return after, nil
}

func (s *Service) ListTeamMembers(ctx context.Context, orgID, teamID string, lp helpers.ListParams) (helpers.PagedResult[MemberSummary], error) {
	items, total, err := s.store.ListTeamMembers(ctx, orgID, teamID, lp)
	if err != nil {
		return helpers.PagedResult[MemberSummary]{}, err
	}
	return helpers.PagedResult[MemberSummary]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) AddTeamMember(ctx context.Context, orgID, actorID, teamID, userID string, meta RequestMeta) error {
	if err := s.store.AddTeamMember(ctx, orgID, teamID, userID); err != nil {
		return err
	}
	if s.lateJoiner != nil {
		if err := s.lateJoiner.SyncLateJoiner(ctx, orgID, "TEAM", teamID, userID, actorID); err != nil {
			return err
		}
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.team_member_added", "team", teamID, nil, map[string]string{"userId": userID})
	return nil
}

func (s *Service) RemoveTeamMember(ctx context.Context, orgID, actorID, teamID, userID string, meta RequestMeta) error {
	if err := s.store.RemoveTeamMember(ctx, orgID, teamID, userID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.team_member_removed", "team", teamID, map[string]string{"userId": userID}, nil)
	return nil
}

func (s *Service) assignRole(ctx context.Context, orgID, userID, roleName, scopeType string, scopeID *string) error {
	if s.rbac == nil {
		return nil
	}
	effective, err := s.rbac.GetEffectivePermissions(ctx, orgID, userID)
	if err != nil {
		return err
	}
	if effective.Role == "ADMIN" || effective.Role == "OWNER" {
		return nil
	}
	assignments, err := s.rbac.ListUserRoles(ctx, orgID, userID)
	if err != nil {
		return err
	}
	for _, assignment := range assignments {
		name := strings.ToUpper(strings.TrimSpace(assignment.RoleName))
		if name != "ADMIN" && name != "OWNER" {
			if err := s.rbac.RemoveUserRole(ctx, orgID, "", userID, assignment.ID, "", ""); err != nil {
				return err
			}
		}
	}
	_, err = s.rbac.AssignUserRole(ctx, orgID, "", userID, rbac.AssignUserRoleInput{
		RoleName:  roleName,
		ScopeType: scopeType,
		ScopeID:   scopeID,
	}, "", "")
	return err
}

// --- Groups ---

func (s *Service) ListGroups(ctx context.Context, orgID string, lp helpers.ListParams) (helpers.PagedResult[Group], error) {
	items, total, err := s.store.ListGroups(ctx, orgID, lp)
	if err != nil {
		return helpers.PagedResult[Group]{}, err
	}
	return helpers.PagedResult[Group]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) GetGroup(ctx context.Context, orgID, groupID string) (*Group, error) {
	return s.store.GetGroup(ctx, orgID, groupID)
}

func (s *Service) CreateGroup(ctx context.Context, orgID, actorID string, in CreateGroupInput, meta RequestMeta) (*Group, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Name) < 2 || len(in.Name) > 120 {
		return nil, NewValidationError("Group name must be between 2 and 120 characters.")
	}
	group, err := s.store.CreateGroup(ctx, orgID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.group_created", "group", group.ID, nil, group)
	return group, nil
}

func (s *Service) UpdateGroup(ctx context.Context, orgID, actorID, groupID string, in UpdateGroupInput, meta RequestMeta) (*Group, error) {
	before, err := s.store.GetGroup(ctx, orgID, groupID)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if len(trimmed) < 2 || len(trimmed) > 120 {
			return nil, NewValidationError("Group name must be between 2 and 120 characters.")
		}
		in.Name = &trimmed
	}
	after, err := s.store.UpdateGroup(ctx, orgID, groupID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.group_updated", "group", groupID, before, after)
	return after, nil
}

func (s *Service) ListGroupMembers(ctx context.Context, orgID, groupID string, lp helpers.ListParams) (helpers.PagedResult[MemberSummary], error) {
	items, total, err := s.store.ListGroupMembers(ctx, orgID, groupID, lp)
	if err != nil {
		return helpers.PagedResult[MemberSummary]{}, err
	}
	return helpers.PagedResult[MemberSummary]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) AddGroupMember(ctx context.Context, orgID, actorID, groupID, userID string, meta RequestMeta) error {
	if err := s.store.AddGroupMember(ctx, orgID, groupID, userID); err != nil {
		return err
	}
	if s.lateJoiner != nil {
		if err := s.lateJoiner.SyncLateJoiner(ctx, orgID, "GROUP", groupID, userID, actorID); err != nil {
			return err
		}
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.group_member_added", "group", groupID, nil, map[string]string{"userId": userID})
	return nil
}

func (s *Service) RemoveGroupMember(ctx context.Context, orgID, actorID, groupID, userID string, meta RequestMeta) error {
	if err := s.store.RemoveGroupMember(ctx, orgID, groupID, userID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.group_member_removed", "group", groupID, map[string]string{"userId": userID}, nil)
	return nil
}

// --- Programs ---

func (s *Service) ListPrograms(ctx context.Context, orgID, status string, lp helpers.ListParams) (helpers.PagedResult[Program], error) {
	items, total, err := s.store.ListPrograms(ctx, orgID, strings.ToUpper(strings.TrimSpace(status)), lp)
	if err != nil {
		return helpers.PagedResult[Program]{}, err
	}
	return helpers.PagedResult[Program]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) GetProgram(ctx context.Context, orgID, programID string) (*Program, error) {
	return s.store.GetProgram(ctx, orgID, programID)
}

// CreateProgram validates time-boxed start/end dates so programs always have a coherent calendar window (FR-ORG-07).
func (s *Service) CreateProgram(ctx context.Context, orgID, actorID string, in CreateProgramInput, meta RequestMeta) (*Program, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Name) < 2 || len(in.Name) > 120 {
		return nil, NewValidationError("Program name must be between 2 and 120 characters.")
	}
	if err := validateDateRange(in.StartDate, in.EndDate); err != nil {
		return nil, err
	}
	status := strings.ToUpper(strings.TrimSpace(in.Status))
	if status == "" {
		status = "PLANNED"
	}
	if !isValidProgramStatus(status) {
		return nil, NewValidationError("Program status must be PLANNED, ACTIVE, COMPLETED, or ARCHIVED.")
	}
	in.Status = status

	prog, err := s.store.CreateProgram(ctx, orgID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.program_created", "program", prog.ID, nil, prog)
	return prog, nil
}

func (s *Service) UpdateProgram(ctx context.Context, orgID, actorID, programID string, in UpdateProgramInput, meta RequestMeta) (*Program, error) {
	before, err := s.store.GetProgram(ctx, orgID, programID)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if len(trimmed) < 2 || len(trimmed) > 120 {
			return nil, NewValidationError("Program name must be between 2 and 120 characters.")
		}
		in.Name = &trimmed
	}
	sd := before.StartDate
	if in.StartDate != nil {
		sd = *in.StartDate
	}
	ed := before.EndDate
	if in.EndDate != nil {
		ed = *in.EndDate
	}
	if err := validateDateRange(sd, ed); err != nil {
		return nil, err
	}
	if in.Status != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.Status))
		if !isValidProgramStatus(st) {
			return nil, NewValidationError("Program status must be PLANNED, ACTIVE, COMPLETED, or ARCHIVED.")
		}
		in.Status = &st
	}

	after, err := s.store.UpdateProgram(ctx, orgID, programID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.program_updated", "program", programID, before, after)
	return after, nil
}

func (s *Service) ListProgramMembers(ctx context.Context, orgID, programID string, lp helpers.ListParams) (helpers.PagedResult[MemberSummary], error) {
	items, total, err := s.store.ListProgramMembers(ctx, orgID, programID, lp)
	if err != nil {
		return helpers.PagedResult[MemberSummary]{}, err
	}
	return helpers.PagedResult[MemberSummary]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) AddProgramMember(ctx context.Context, orgID, actorID, programID, userID string, meta RequestMeta) error {
	if err := s.store.AddProgramMember(ctx, orgID, programID, userID); err != nil {
		return err
	}
	if s.lateJoiner != nil {
		if err := s.lateJoiner.SyncLateJoiner(ctx, orgID, "PROGRAM", programID, userID, actorID); err != nil {
			return err
		}
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.program_member_added", "program", programID, nil, map[string]string{"userId": userID})
	return nil
}

func (s *Service) RemoveProgramMember(ctx context.Context, orgID, actorID, programID, userID string, meta RequestMeta) error {
	if err := s.store.RemoveProgramMember(ctx, orgID, programID, userID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.program_member_removed", "program", programID, map[string]string{"userId": userID}, nil)
	return nil
}

// --- Users Directory & Lifecycle ---

// ListUsers respects RBAC visibility: organization-level readers see all org users; team-scoped leads see teammates only (FR-ORG-12).
func (s *Service) ListUsers(ctx context.Context, orgID, viewerID, status string, lp helpers.ListParams) (helpers.PagedResult[UserRecord], error) {
	scopeMode := "org"
	if s.rbac != nil {
		orgAllowed, err := s.rbac.Can(ctx, viewerID, "read", "users", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
		if err != nil {
			return helpers.PagedResult[UserRecord]{}, err
		}
		if !orgAllowed {
			deptAllowed, err := s.rbac.Can(ctx, viewerID, "read", "users", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment})
			if err != nil {
				return helpers.PagedResult[UserRecord]{}, err
			}
			if deptAllowed {
				scopeMode = "department"
			} else {
				scopeMode = "team"
			}
		}
	}
	items, total, err := s.store.ListUsersByScope(ctx, orgID, viewerID, scopeMode, strings.ToUpper(strings.TrimSpace(status)), lp)
	if err != nil {
		return helpers.PagedResult[UserRecord]{}, err
	}
	return helpers.PagedResult[UserRecord]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) GetUser(ctx context.Context, orgID, userID string) (*UserRecord, error) {
	return s.store.GetUser(ctx, orgID, userID)
}

func (s *Service) UpdateUser(ctx context.Context, orgID, actorID, targetUserID string, in UpdateUserInput, meta RequestMeta) (*UserRecord, error) {
	before, err := s.store.GetUser(ctx, orgID, targetUserID)
	if err != nil {
		return nil, err
	}
	if in.FullName != nil {
		trimmed := strings.TrimSpace(*in.FullName)
		if len(trimmed) < 2 || len(trimmed) > 120 {
			return nil, NewValidationError("Full name must be between 2 and 120 characters.")
		}
		in.FullName = &trimmed
	}
	if in.ManagerID != nil && *in.ManagerID != "" {
		if *in.ManagerID == targetUserID {
			return nil, NewValidationError("A user cannot be their own reporting manager.")
		}
		ok, err := s.store.UserExistsInOrg(ctx, orgID, *in.ManagerID)
		if err != nil || !ok {
			return nil, NewValidationError("Reporting manager must belong to this organization.")
		}
	}
	if in.Status != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.Status))
		if st != "ACTIVE" && st != "ON_LEAVE" {
			return nil, NewValidationError("Status update must be ACTIVE or ON_LEAVE (use /deactivate to deactivate).")
		}
		in.Status = &st
	}
	after, err := s.store.UpdateUser(ctx, orgID, targetUserID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.user_updated", "user", targetUserID, before, after)
	return after, nil
}

// DeactivateUser preserves user history while blocking future logins and revoking active sessions (FR-ORG-08).
func (s *Service) DeactivateUser(ctx context.Context, orgID, actorID, targetUserID string, meta RequestMeta) (*UserRecord, error) {
	if actorID == targetUserID {
		return nil, NewValidationError("You cannot deactivate your own account.")
	}
	before, err := s.store.GetUser(ctx, orgID, targetUserID)
	if err != nil {
		return nil, err
	}
	after, err := s.store.DeactivateUser(ctx, orgID, targetUserID, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "org.user_deactivated", "user", targetUserID, before, after)
	return after, nil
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

func validateDateRange(startStr, endStr string) error {
	sd, err := time.Parse("2006-01-02", strings.TrimSpace(startStr))
	if err != nil {
		return NewValidationError("startDate must be YYYY-MM-DD.")
	}
	ed, err := time.Parse("2006-01-02", strings.TrimSpace(endStr))
	if err != nil {
		return NewValidationError("endDate must be YYYY-MM-DD.")
	}
	if ed.Before(sd) {
		return NewValidationError("endDate must be on or after startDate.")
	}
	return nil
}

func isValidProgramStatus(s string) bool {
	switch s {
	case "PLANNED", "ACTIVE", "COMPLETED", "ARCHIVED":
		return true
	default:
		return false
	}
}
