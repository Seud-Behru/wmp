package rbac

import (
	"context"
	"fmt"
	"strings"

	"wmp/internal/audit"
)

// Service enforces deny-by-default server-side RBAC (FR-RBAC-01 to 06, BR-01).
type Service struct {
	store Store
	audit audit.Recorder
}

func NewService(store Store, aud audit.Recorder) *Service {
	return &Service{store: store, audit: aud}
}

// Can evaluates whether userID is permitted to perform action on resource within scope (deny by default).
func (s *Service) Can(ctx context.Context, userID, action, resource string, scope Scope) (bool, error) {
	if userID == "" || scope.OrgID == "" || action == "" || resource == "" {
		return false, nil
	}
	grants, err := s.store.ListUserGrants(ctx, scope.OrgID, userID)
	if err != nil {
		return false, fmt.Errorf("evaluate permission: %w", err)
	}

	reqAction := strings.ToLower(strings.TrimSpace(action))
	reqResource := strings.ToLower(strings.TrimSpace(resource))
	reqScope := normalizeScope(scope.Type)

	for _, g := range grants {
		if g.Resource != reqResource || g.Action != reqAction {
			continue
		}
		effectiveGrantScope := strictestScope(normalizeScope(g.ScopeType), normalizeScope(g.PermScope))
		if scopeSatisfied(effectiveGrantScope, g.ScopeID, reqScope, scope.ScopeID, userID) {
			return true, nil
		}
	}
	return false, nil
}

// GetEffectivePermissions returns a user's role assignments and deduplicated permissions for UI/client inspection.
func (s *Service) GetEffectivePermissions(ctx context.Context, orgID, userID string) (*EffectivePermissions, error) {
	roles, err := s.store.ListUserRoleAssignments(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	grants, err := s.store.ListUserGrants(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]RolePermission)
	var perms []RolePermission
	for _, g := range grants {
		eff := strictestScope(normalizeScope(g.ScopeType), normalizeScope(g.PermScope))
		key := g.Resource + ":" + g.Action
		if existing, ok := seen[key]; ok {
			if scopeRank(eff) > scopeRank(existing.Scope) {
				seen[key] = RolePermission{Resource: g.Resource, Action: g.Action, Scope: eff}
			}
			continue
		}
		seen[key] = RolePermission{Resource: g.Resource, Action: g.Action, Scope: eff}
	}
	for _, p := range seen {
		perms = append(perms, p)
	}
	if roles == nil {
		roles = []UserRoleAssignment{}
	}
	if perms == nil {
		perms = []RolePermission{}
	}
	return &EffectivePermissions{
		UserID:      userID,
		OrgID:       orgID,
		Role:        resolvePrimaryRole(roles),
		Roles:       roles,
		Permissions: perms,
	}, nil
}

// HasAnyRole checks persisted role assignments without treating permission grants as role membership.
func (s *Service) HasAnyRole(ctx context.Context, orgID, userID string, roleNames ...string) (bool, error) {
	assignments, err := s.store.ListUserRoleAssignments(ctx, orgID, userID)
	if err != nil {
		return false, fmt.Errorf("list user roles: %w", err)
	}
	wanted := make(map[string]struct{}, len(roleNames))
	for _, name := range roleNames {
		wanted[NormalizeRoleName(name)] = struct{}{}
	}
	for _, assignment := range assignments {
		if _, ok := wanted[NormalizeRoleName(assignment.RoleName)]; ok {
			return true, nil
		}
	}
	return false, nil
}

// IsOrganizationOwnerOrAdmin requires an organization-scoped OWNER or ADMIN assignment.
func (s *Service) IsOrganizationOwnerOrAdmin(ctx context.Context, orgID, userID string) (bool, error) {
	assignments, err := s.store.ListUserRoleAssignments(ctx, orgID, userID)
	if err != nil {
		return false, fmt.Errorf("list user roles: %w", err)
	}
	for _, assignment := range assignments {
		role := NormalizeRoleName(assignment.RoleName)
		scope := normalizeScope(assignment.ScopeType)
		if (role == "OWNER" || role == "ADMIN") && scope == ScopeOrganization &&
			(assignment.ScopeID == nil || strings.TrimSpace(*assignment.ScopeID) == "") {
			return true, nil
		}
	}
	return false, nil
}

// NormalizeRoleName maps supported legacy role aliases to their canonical names.
func NormalizeRoleName(role string) string {
	name := strings.ToUpper(strings.TrimSpace(role))
	switch name {
	case "TEAM_LEAD":
		return "TEAM_LEADER"
	case "DEPT_HEAD":
		return "DEPARTMENT_HEAD"
	case "EMPLOYEE":
		return "MEMBER"
	default:
		return name
	}
}

func resolvePrimaryRole(roles []UserRoleAssignment) string {
	best := ""
	bestRank := 0
	for _, r := range roles {
		name := NormalizeRoleName(r.RoleName)
		if rank := rolePrecedence(name); rank > bestRank {
			bestRank = rank
			best = name
		} else if best == "" {
			best = name
		}
	}
	return best
}

func rolePrecedence(role string) int {
	switch role {
	case "ADMIN", "OWNER":
		return 50
	case "DEPARTMENT_HEAD", "MANAGER":
		return 40
	case "TEAM_LEADER", "TEAM_LEAD":
		return 30
	case "EMPLOYEE", "MEMBER":
		return 20
	case "INTERN":
		return 15
	case "VIEWER":
		return 10
	case "GUEST":
		return 5
	default:
		return 1
	}
}

func (s *Service) ListRoles(ctx context.Context, orgID string) ([]Role, error) {
	return s.store.ListRoles(ctx, orgID)
}

func (s *Service) GetRole(ctx context.Context, orgID, roleID string) (*Role, error) {
	return s.store.GetRoleByID(ctx, orgID, roleID)
}

func (s *Service) CreateRole(ctx context.Context, orgID, actorID string, in CreateRoleInput, ip, reqID string) (*Role, error) {
	if len(strings.TrimSpace(in.Name)) < 2 {
		return nil, NewValidationError("Role name must be at least 2 characters.")
	}
	for _, rp := range in.Permissions {
		if !isValidPermScope(rp.Scope) {
			return nil, NewValidationError("Permission scope must be ORGANIZATION, DEPARTMENT, TEAM, PROJECT, or OWN.")
		}
	}
	role, err := s.store.CreateRole(ctx, orgID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, "rbac.role_created", "role", role.ID, role, ip, reqID)
	return role, nil
}

func (s *Service) UpdateRole(ctx context.Context, orgID, actorID, roleID string, in UpdateRoleInput, ip, reqID string) (*Role, error) {
	for _, rp := range in.Permissions {
		if !isValidPermScope(rp.Scope) {
			return nil, NewValidationError("Permission scope must be ORGANIZATION, DEPARTMENT, TEAM, PROJECT, or OWN.")
		}
	}
	role, err := s.store.UpdateRole(ctx, orgID, roleID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, "rbac.role_updated", "role", role.ID, role, ip, reqID)
	return role, nil
}

func (s *Service) ListUserRoles(ctx context.Context, orgID, targetUserID string) ([]UserRoleAssignment, error) {
	ok, err := s.store.UserExistsInOrg(ctx, orgID, targetUserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotFound
	}
	return s.store.ListUserRoleAssignments(ctx, orgID, targetUserID)
}

func (s *Service) AssignUserRole(ctx context.Context, orgID, actorID, targetUserID string, in AssignUserRoleInput, ip, reqID string) (*UserRoleAssignment, error) {
	ok, err := s.store.UserExistsInOrg(ctx, orgID, targetUserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotFound
	}

	var role *Role
	if in.RoleID != "" {
		role, err = s.store.GetRoleByID(ctx, orgID, in.RoleID)
	} else if strings.TrimSpace(in.RoleName) != "" {
		role, err = s.store.GetRoleByName(ctx, orgID, in.RoleName)
	} else {
		return nil, NewValidationError("roleId or roleName is required.")
	}
	if err != nil {
		return nil, err
	}

	scopeType := normalizeScope(in.ScopeType)
	if scopeType == "" {
		scopeType = ScopeOrganization
	}
	switch scopeType {
	case ScopeOrganization, ScopeDepartment, ScopeTeam, ScopeProject:
	default:
		return nil, NewValidationError("scopeType must be ORGANIZATION, DEPARTMENT, TEAM, or PROJECT.")
	}

	a, err := s.store.AssignUserRole(ctx, orgID, targetUserID, role.ID, scopeType, in.ScopeID)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, "rbac.user_role_assigned", "user_role", a.ID, a, ip, reqID)
	return a, nil
}

func (s *Service) RemoveUserRole(ctx context.Context, orgID, actorID, targetUserID, assignmentID, ip, reqID string) error {
	if err := s.store.RemoveUserRole(ctx, orgID, targetUserID, assignmentID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, "rbac.user_role_removed", "user_role", assignmentID, nil, ip, reqID)
	return nil
}

func (s *Service) recordAudit(ctx context.Context, orgID, actorID, action, entity, entityID string, after any, ip, reqID string) {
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
		After:     after,
		IP:        ip,
		RequestID: reqID,
	})
}

func normalizeScope(s string) string {
	u := strings.ToUpper(strings.TrimSpace(s))
	if u == "ORG" || u == "ALL" || u == "" {
		return ScopeOrganization
	}
	return u
}

func scopeRank(s string) int {
	switch s {
	case ScopeOrganization:
		return 5
	case ScopeDepartment:
		return 4
	case ScopeTeam:
		return 3
	case ScopeProject:
		return 2
	case ScopeOwn:
		return 1
	default:
		return 0
	}
}

func strictestScope(a, b string) string {
	if scopeRank(a) < scopeRank(b) {
		return a
	}
	return b
}

func scopeSatisfied(grantScope string, grantScopeID *string, reqScope, reqScopeID, userID string) bool {
	if scopeRank(grantScope) == 0 || scopeRank(reqScope) == 0 {
		return false
	}
	if grantScope == ScopeOwn {
		return reqScope == ScopeOwn && (reqScopeID == "" || reqScopeID == userID)
	}
	if scopeRank(grantScope) < scopeRank(reqScope) {
		return false
	}
	// When a user_role grant is pinned to a specific department/team/project ID, enforce target match.
	if grantScopeID != nil && *grantScopeID != "" && grantScope == reqScope && reqScopeID != "" && *grantScopeID != reqScopeID {
		return false
	}
	return true
}

func isValidPermScope(s string) bool {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case ScopeOrganization, ScopeDepartment, ScopeTeam, ScopeProject, ScopeOwn:
		return true
	default:
		return false
	}
}
