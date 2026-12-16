package org

import (
	"context"
	"testing"
	"time"

	"wmp/internal/helpers"
)

type fakeOrgStore struct {
	depts          map[string]*Department
	teams          map[string]*Team
	users          map[string]*UserRecord
	deptMembership map[string]bool
	teamMembership map[string]bool
	cycle          bool
	deactID        string
}

func newFakeOrgStore() *fakeOrgStore {
	return &fakeOrgStore{
		depts: map[string]*Department{
			"dept-1": {ID: "dept-1", OrgID: "org-1", Name: "Engineering"},
			"dept-2": {ID: "dept-2", OrgID: "org-1", Name: "Backend"},
		},
		teams: map[string]*Team{
			"team-1": {ID: "team-1", OrgID: "org-1", DepartmentID: stringPtr("dept-1"), Name: "Platform"},
		},
		users: map[string]*UserRecord{
			"user-1": {ID: "user-1", OrgID: "org-1", Email: "u1@test", FullName: "User One", Status: "ACTIVE"},
			"user-2": {ID: "user-2", OrgID: "org-1", Email: "u2@test", FullName: "User Two", Status: "ACTIVE"},
			"user-3": {ID: "user-3", OrgID: "org-1", Email: "u3@test", FullName: "User Three", Status: "INACTIVE"},
		},
		deptMembership: map[string]bool{},
		teamMembership: map[string]bool{},
	}
}

func stringPtr(value string) *string { return &value }

func (f *fakeOrgStore) UserExistsInOrg(_ context.Context, orgID, userID string) (bool, error) {
	u, ok := f.users[userID]
	return ok && u.OrgID == orgID, nil
}
func (f *fakeOrgStore) IsDepartmentMember(_ context.Context, _, deptID, userID string) (bool, error) {
	key := deptID + ":" + userID
	return f.deptMembership[key] || f.teamMembership[key], nil
}
func (f *fakeOrgStore) ListDepartments(context.Context, string, *string, helpers.ListParams) ([]Department, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) ListDepartmentsScoped(context.Context, string, string, *string, helpers.ListParams) ([]Department, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) GetDepartment(_ context.Context, orgID, deptID string) (*Department, error) {
	d, ok := f.depts[deptID]
	if !ok || d.OrgID != orgID {
		return nil, ErrNotFound
	}
	cp := *d
	return &cp, nil
}
func (f *fakeOrgStore) CreateDepartment(_ context.Context, orgID string, in CreateDepartmentInput) (*Department, error) {
	return &Department{ID: "dept-new", OrgID: orgID, Name: in.Name, ParentID: in.ParentID}, nil
}
func (f *fakeOrgStore) UpdateDepartment(_ context.Context, orgID, deptID string, in UpdateDepartmentInput, _ time.Time) (*Department, error) {
	d := f.depts[deptID]
	if in.Name != nil {
		d.Name = *in.Name
	}
	if in.HeadID != nil {
		if *in.HeadID == "" {
			d.HeadID = nil
		} else {
			d.HeadID = in.HeadID
		}
	}
	cp := *d
	return &cp, nil
}
func (f *fakeOrgStore) IsDepartmentDescendant(context.Context, string, string, string) (bool, error) {
	return f.cycle, nil
}
func (f *fakeOrgStore) ListDepartmentMembers(context.Context, string, string, helpers.ListParams) ([]MemberSummary, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) AddDepartmentMember(context.Context, string, string, string) error {
	return nil
}
func (f *fakeOrgStore) RemoveDepartmentMember(context.Context, string, string, string) error {
	return nil
}
func (f *fakeOrgStore) ListTeamsScoped(ctx context.Context, _ string, _ string, deptID *string, lp helpers.ListParams) ([]Team, int, error) {
	return f.ListTeams(ctx, "", deptID, lp)
}
func (f *fakeOrgStore) ListTeams(_ context.Context, _ string, deptID *string, _ helpers.ListParams) ([]Team, int, error) {
	var teams []Team
	for _, team := range f.teams {
		if deptID == nil || (team.DepartmentID != nil && *team.DepartmentID == *deptID) {
			teams = append(teams, *team)
		}
	}
	return teams, len(teams), nil
}
func (f *fakeOrgStore) GetTeam(_ context.Context, orgID, teamID string) (*Team, error) {
	team, ok := f.teams[teamID]
	if !ok || team.OrgID != orgID {
		return nil, ErrNotFound
	}
	cp := *team
	return &cp, nil
}
func (f *fakeOrgStore) CreateTeam(_ context.Context, orgID string, in CreateTeamInput) (*Team, error) {
	return &Team{ID: "team-1", OrgID: orgID, Name: in.Name}, nil
}
func (f *fakeOrgStore) UpdateTeam(_ context.Context, _, teamID string, in UpdateTeamInput, _ time.Time) (*Team, error) {
	team, ok := f.teams[teamID]
	if !ok {
		return nil, ErrNotFound
	}
	if in.LeadID != nil {
		if *in.LeadID == "" {
			team.LeadID = nil
		} else {
			team.LeadID = in.LeadID
		}
	}
	cp := *team
	return &cp, nil
}
func (f *fakeOrgStore) ListTeamMembers(context.Context, string, string, helpers.ListParams) ([]MemberSummary, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) AddTeamMember(context.Context, string, string, string) error    { return nil }
func (f *fakeOrgStore) RemoveTeamMember(context.Context, string, string, string) error { return nil }
func (f *fakeOrgStore) ListGroups(context.Context, string, helpers.ListParams) ([]Group, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) GetGroup(context.Context, string, string) (*Group, error) {
	return nil, ErrNotFound
}
func (f *fakeOrgStore) CreateGroup(_ context.Context, orgID string, in CreateGroupInput) (*Group, error) {
	return &Group{ID: "grp-1", OrgID: orgID, Name: in.Name}, nil
}
func (f *fakeOrgStore) UpdateGroup(context.Context, string, string, UpdateGroupInput, time.Time) (*Group, error) {
	return nil, nil
}
func (f *fakeOrgStore) ListGroupMembers(context.Context, string, string, helpers.ListParams) ([]MemberSummary, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) AddGroupMember(context.Context, string, string, string) error    { return nil }
func (f *fakeOrgStore) RemoveGroupMember(context.Context, string, string, string) error { return nil }
func (f *fakeOrgStore) ListPrograms(context.Context, string, string, helpers.ListParams) ([]Program, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) GetProgram(context.Context, string, string) (*Program, error) {
	return nil, ErrNotFound
}
func (f *fakeOrgStore) CreateProgram(_ context.Context, orgID string, in CreateProgramInput) (*Program, error) {
	return &Program{ID: "prog-1", OrgID: orgID, Name: in.Name, StartDate: in.StartDate, EndDate: in.EndDate, Status: in.Status}, nil
}
func (f *fakeOrgStore) UpdateProgram(context.Context, string, string, UpdateProgramInput, time.Time) (*Program, error) {
	return nil, nil
}
func (f *fakeOrgStore) ListProgramMembers(context.Context, string, string, helpers.ListParams) ([]MemberSummary, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) AddProgramMember(context.Context, string, string, string) error { return nil }
func (f *fakeOrgStore) RemoveProgramMember(context.Context, string, string, string) error {
	return nil
}
func (f *fakeOrgStore) ListUsers(context.Context, string, string, bool, string, helpers.ListParams) ([]UserRecord, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) ListUsersByScope(context.Context, string, string, string, string, helpers.ListParams) ([]UserRecord, int, error) {
	return nil, 0, nil
}
func (f *fakeOrgStore) GetUser(_ context.Context, orgID, userID string) (*UserRecord, error) {
	u, ok := f.users[userID]
	if !ok || u.OrgID != orgID {
		return nil, ErrNotFound
	}
	cp := *u
	return &cp, nil
}
func (f *fakeOrgStore) UpdateUser(context.Context, string, string, UpdateUserInput, time.Time) (*UserRecord, error) {
	return nil, nil
}
func (f *fakeOrgStore) DeactivateUser(_ context.Context, _, userID string, now time.Time) (*UserRecord, error) {
	f.deactID = userID
	u := f.users[userID]
	u.Status = "DEACTIVATED"
	u.DeactivatedAt = &now
	cp := *u
	return &cp, nil
}

func TestDepartmentTreeValidationTableDriven(t *testing.T) {
	fs := newFakeOrgStore()
	svc := NewService(fs, nil, nil)
	ctx := context.Background()

	selfID := "dept-1"
	parentID := "dept-2"

	// Self-parent rejected
	if _, err := svc.UpdateDepartment(ctx, "org-1", "user-1", "dept-1", UpdateDepartmentInput{ParentID: &selfID}, RequestMeta{}); err == nil {
		t.Fatal("expected self-parent cycle error")
	}

	// Descendant cycle rejected
	fs.cycle = true
	if _, err := svc.UpdateDepartment(ctx, "org-1", "user-1", "dept-1", UpdateDepartmentInput{ParentID: &parentID}, RequestMeta{}); err == nil {
		t.Fatal("expected circular hierarchy error")
	}
}

func TestProgramValidationTableDriven(t *testing.T) {
	svc := NewService(newFakeOrgStore(), nil, nil)
	ctx := context.Background()

	tests := []struct {
		name    string
		in      CreateProgramInput
		wantErr bool
	}{
		{"short name", CreateProgramInput{Name: "A", StartDate: "2026-11-16", EndDate: "2027-02-05"}, true},
		{"bad start date", CreateProgramInput{Name: "Cohort 1", StartDate: "16-11-2026", EndDate: "2027-02-05"}, true},
		{"end before start", CreateProgramInput{Name: "Cohort 1", StartDate: "2026-11-16", EndDate: "2026-11-10"}, true},
		{"invalid status", CreateProgramInput{Name: "Cohort 1", StartDate: "2026-11-16", EndDate: "2027-02-05", Status: "UNKNOWN"}, true},
		{"valid cohort", CreateProgramInput{Name: "Cohort 1", StartDate: "2026-11-16", EndDate: "2027-02-05", Status: "ACTIVE"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.CreateProgram(ctx, "org-1", "user-1", tc.in, RequestMeta{})
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.name, err)
			}
		})
	}
}

func TestDeactivateUserRules(t *testing.T) {
	fs := newFakeOrgStore()
	svc := NewService(fs, nil, nil)
	ctx := context.Background()

	// Self-deactivation blocked
	if _, err := svc.DeactivateUser(ctx, "org-1", "user-1", "user-1", RequestMeta{}); err == nil {
		t.Fatal("expected self-deactivation to fail")
	}

	// Deactivating another user preserves record and sets status DEACTIVATED
	res, err := svc.DeactivateUser(ctx, "org-1", "user-1", "user-2", RequestMeta{})
	if err != nil {
		t.Fatalf("deactivate failed: %v", err)
	}
	if res.Status != "DEACTIVATED" || res.DeactivatedAt == nil {
		t.Fatalf("unexpected deactivated state: %+v", res)
	}
}

func TestLeadershipAssignmentsRequireActiveDepartmentMembers(t *testing.T) {
	fs := newFakeOrgStore()
	fs.deptMembership["dept-1:user-1"] = true
	svc := NewService(fs, nil, nil)
	ctx := context.Background()

	_, err := svc.SetDepartmentHead(ctx, "org-1", "user-1", "dept-1", "user-3", RequestMeta{})
	if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 422 || ae.Title != "Department head must be an ACTIVE user." {
		t.Fatalf("expected clear 422 for inactive department head, got %v", err)
	}

	_, err = svc.SetTeamLead(ctx, "org-1", "user-1", "team-1", "user-3", RequestMeta{})
	if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 422 || ae.Title != "Team lead must be an ACTIVE user." {
		t.Fatalf("expected clear 422 for inactive team lead, got %v", err)
	}

	_, err = svc.SetTeamLead(ctx, "org-1", "user-1", "team-1", "user-2", RequestMeta{})
	if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 422 || ae.Title != "Team lead must be a member of the team's department." {
		t.Fatalf("expected clear 422 for non-member team lead, got %v", err)
	}
	fs.teamMembership["dept-1:user-2"] = true
	team, err := svc.SetTeamLead(ctx, "org-1", "user-1", "team-1", "user-2", RequestMeta{})
	if err != nil || team.LeadID == nil || *team.LeadID != "user-2" {
		t.Fatalf("expected active team member to qualify through their department, team=%+v err=%v", team, err)
	}

	team, err = svc.SetTeamLead(ctx, "org-1", "user-1", "team-1", "user-1", RequestMeta{})
	if err != nil || team.LeadID == nil || *team.LeadID != "user-1" {
		t.Fatalf("expected active department member to be assigned as team lead, team=%+v err=%v", team, err)
	}
}
