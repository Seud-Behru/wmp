package rbac

import (
	"context"
	"testing"
)

type fakeStore struct {
	grants map[string][]GrantRow
	roles  map[string][]UserRoleAssignment
}

func (f *fakeStore) ListUserGrants(_ context.Context, orgID, userID string) ([]GrantRow, error) {
	return f.grants[orgID+":"+userID], nil
}

func (f *fakeStore) ListUserRoleAssignments(_ context.Context, orgID, userID string) ([]UserRoleAssignment, error) {
	return f.roles[orgID+":"+userID], nil
}
func (f *fakeStore) ListRoles(context.Context, string) ([]Role, error) { return nil, nil }
func (f *fakeStore) GetRoleByID(context.Context, string, string) (*Role, error) {
	return nil, ErrNotFound
}
func (f *fakeStore) GetRoleByName(context.Context, string, string) (*Role, error) {
	return nil, ErrNotFound
}
func (f *fakeStore) CreateRole(context.Context, string, CreateRoleInput) (*Role, error) {
	return nil, nil
}
func (f *fakeStore) UpdateRole(context.Context, string, string, UpdateRoleInput) (*Role, error) {
	return nil, nil
}
func (f *fakeStore) UserExistsInOrg(context.Context, string, string) (bool, error) {
	return false, nil
}
func (f *fakeStore) AssignUserRole(context.Context, string, string, string, string, *string) (*UserRoleAssignment, error) {
	return nil, nil
}
func (f *fakeStore) RemoveUserRole(context.Context, string, string, string) error { return nil }

func ptr(s string) *string { return &s }

func TestCanTableDrivenDenyByDefaultAndScopes(t *testing.T) {
	org1 := "org-1"
	org2 := "org-2"
	deptA := "dept-a"
	deptB := "dept-b"
	projA := "proj-a"
	projB := "proj-b"

	fs := &fakeStore{
		grants: map[string][]GrantRow{
			org1 + ":owner": {
				{RoleName: "OWNER", ScopeType: ScopeOrganization, Resource: "roles", Action: "create", PermScope: ScopeOrganization},
				{RoleName: "OWNER", ScopeType: ScopeOrganization, Resource: "audit_log", Action: "read", PermScope: ScopeOrganization},
			},
			org1 + ":manager": {
				{RoleName: "MANAGER", ScopeType: ScopeDepartment, ScopeID: &deptA, Resource: "projects", Action: "create", PermScope: ScopeDepartment},
				{RoleName: "MANAGER", ScopeType: ScopeDepartment, ScopeID: &deptA, Resource: "audit_log", Action: "read", PermScope: ScopeDepartment},
			},
			org1 + ":member": {
				{RoleName: "MEMBER", ScopeType: ScopeOrganization, Resource: "projects", Action: "read", PermScope: ScopeProject},
				{RoleName: "MEMBER", ScopeType: ScopeProject, ScopeID: &projA, Resource: "tasks", Action: "create", PermScope: ScopeProject},
				{RoleName: "MEMBER", ScopeType: ScopeOrganization, Resource: "work_logs", Action: "create", PermScope: ScopeOwn},
			},
			org1 + ":guest": {
				{RoleName: "GUEST", ScopeType: ScopeProject, ScopeID: &projA, Resource: "projects", Action: "read", PermScope: ScopeProject},
			},
		},
	}

	svc := NewService(fs, nil)
	ctx := context.Background()

	tests := []struct {
		name     string
		userID   string
		action   string
		resource string
		scope    Scope
		want     bool
	}{
		{"empty user denied", "", "read", "projects", Scope{OrgID: org1, Type: ScopeOrganization}, false},
		{"empty org denied", "owner", "read", "projects", Scope{OrgID: "", Type: ScopeOrganization}, false},
		{"unassigned user denied by default", "nobody", "read", "projects", Scope{OrgID: org1, Type: ScopeOrganization}, false},
		{"cross-org access denied", "owner", "read", "audit_log", Scope{OrgID: org2, Type: ScopeOrganization}, false},
		{"owner can create roles", "owner", "create", "roles", Scope{OrgID: org1, Type: ScopeOrganization}, true},
		{"owner cannot perform ungranted action", "owner", "delete", "audit_log", Scope{OrgID: org1, Type: ScopeOrganization}, false},
		{"manager allowed in own dept", "manager", "create", "projects", Scope{OrgID: org1, Type: ScopeDepartment, ScopeID: deptA}, true},
		{"manager denied in other dept", "manager", "create", "projects", Scope{OrgID: org1, Type: ScopeDepartment, ScopeID: deptB}, false},
		{"manager denied at org scope when grant is dept", "manager", "create", "projects", Scope{OrgID: org1, Type: ScopeOrganization}, false},
		{"member can create task in assigned project", "member", "create", "tasks", Scope{OrgID: org1, Type: ScopeProject, ScopeID: projA}, true},
		{"member denied creating task in other project", "member", "create", "tasks", Scope{OrgID: org1, Type: ScopeProject, ScopeID: projB}, false},
		{"member can log own work", "member", "create", "work_logs", Scope{OrgID: org1, Type: ScopeOwn, ScopeID: "member"}, true},
		{"member denied logging someone else work", "member", "create", "work_logs", Scope{OrgID: org1, Type: ScopeOwn, ScopeID: "owner"}, false},
		{"member denied reading audit log", "member", "read", "audit_log", Scope{OrgID: org1, Type: ScopeOrganization}, false},
		{"guest can read shared project", "guest", "read", "projects", Scope{OrgID: org1, Type: ScopeProject, ScopeID: projA}, true},
		{"guest denied reading people directory", "guest", "read", "users", Scope{OrgID: org1, Type: ScopeOrganization}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svc.Can(ctx, tc.userID, tc.action, tc.resource, tc.scope)
			if err != nil {
				t.Fatalf("Can returned error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Can() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGetEffectivePermissionsPrecedenceAndEmptyDefaults(t *testing.T) {
	ctx := context.Background()
	org1 := "00000000-0000-0000-0000-000000000001"
	st := &fakeStore{
		grants: map[string][]GrantRow{
			org1 + ":lead": {
				{RoleName: "TEAM_LEADER", Resource: "tasks", Action: "read", ScopeType: ScopeTeam, PermScope: ScopeTeam},
				{RoleName: "TEAM_LEADER", Resource: "tasks", Action: "read", ScopeType: ScopeOrganization, PermScope: ScopeDepartment},
			},
		},
	}
	svc := NewService(st, nil)

	eff, err := svc.GetEffectivePermissions(ctx, org1, "lead")
	if err != nil {
		t.Fatalf("GetEffectivePermissions: %v", err)
	}
	if len(eff.Permissions) != 1 || eff.Permissions[0].Scope != ScopeDepartment {
		t.Fatalf("expected broadest effective scope DEPARTMENT, got %+v", eff.Permissions)
	}

	emptyEff, err := svc.GetEffectivePermissions(ctx, org1, "nobody")
	if err != nil {
		t.Fatalf("GetEffectivePermissions empty: %v", err)
	}
	if emptyEff.Roles == nil || emptyEff.Permissions == nil {
		t.Fatalf("expected non-nil empty slices for JSON marshaling")
	}
}

func TestRoleChecksIgnorePermissionWildcardsAndNormalizeAliases(t *testing.T) {
	ctx := context.Background()
	orgID := "org-1"
	managerScopeID := "dept-1"
	store := &fakeStore{
		grants: map[string][]GrantRow{
			orgID + ":manager": {
				{RoleName: "MANAGER", ScopeType: ScopeOrganization, Resource: "*", Action: "*", PermScope: ScopeOrganization},
			},
		},
		roles: map[string][]UserRoleAssignment{
			orgID + ":manager": {{RoleName: "MANAGER", ScopeType: ScopeOrganization}},
			orgID + ":lead": {
				{RoleName: "TEAM_LEAD", ScopeType: ScopeTeam, ScopeID: &managerScopeID},
				{RoleName: "DEPT_HEAD", ScopeType: ScopeDepartment, ScopeID: &managerScopeID},
			},
			orgID + ":owner":        {{RoleName: "OWNER", ScopeType: ScopeOrganization}},
			orgID + ":scoped-admin": {{RoleName: "ADMIN", ScopeType: ScopeDepartment, ScopeID: &managerScopeID}},
		},
	}
	svc := NewService(store, nil)

	for _, tc := range []struct {
		userID string
		role   string
		want   bool
	}{
		{userID: "manager", role: "OWNER", want: false},
		{userID: "manager", role: "ADMIN", want: false},
		{userID: "lead", role: "TEAM_LEADER", want: true},
		{userID: "lead", role: "DEPARTMENT_HEAD", want: true},
		{userID: "owner", role: "OWNER", want: true},
	} {
		got, err := svc.HasAnyRole(ctx, orgID, tc.userID, tc.role)
		if err != nil || got != tc.want {
			t.Fatalf("HasAnyRole(%q, %q) = %v, %v; want %v", tc.userID, tc.role, got, err, tc.want)
		}
	}

	if allowed, err := svc.IsOrganizationOwnerOrAdmin(ctx, orgID, "manager"); err != nil || allowed {
		t.Fatalf("manager's wildcard permissions must not grant owner/admin: %v, %v", allowed, err)
	}
	if allowed, err := svc.IsOrganizationOwnerOrAdmin(ctx, orgID, "scoped-admin"); err != nil || allowed {
		t.Fatalf("scoped admin assignment must not grant organization-wide access: %v, %v", allowed, err)
	}
	if allowed, err := svc.IsOrganizationOwnerOrAdmin(ctx, orgID, "owner"); err != nil || !allowed {
		t.Fatalf("organization owner should be recognized: %v, %v", allowed, err)
	}
}
