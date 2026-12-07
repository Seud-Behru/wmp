package projects

import (
	"context"
	"testing"
	"time"

	"wmp/internal/helpers"
)

type fakeProjStore struct {
	projects   map[string]*Project
	canAccess  bool
	memberRole string
	delRes     *DeleteProjectResult
	updateErr  error
}

func newFakeProjStore() *fakeProjStore {
	return &fakeProjStore{
		projects: map[string]*Project{
			"p-priv": {
				ID:             "p-priv",
				OrgID:          "org-1",
				Key:            "SEC",
				Name:           "Private Security",
				Visibility:     "PRIVATE",
				CompletionRule: "ALL_DONE",
				Status:         "ACTIVE",
				Version:        1,
			},
		},
	}
}

func (f *fakeProjStore) ListCategories(context.Context, string, helpers.ListParams) ([]Category, int, error) {
	return nil, 0, nil
}
func (f *fakeProjStore) CreateCategory(_ context.Context, orgID string, in CreateCategoryInput) (*Category, error) {
	return &Category{ID: "cat-1", OrgID: orgID, Name: in.Name}, nil
}
func (f *fakeProjStore) UpdateCategory(context.Context, string, string, UpdateCategoryInput) (*Category, error) {
	return nil, nil
}
func (f *fakeProjStore) CategoryExistsInOrg(context.Context, string, string) (bool, error) {
	return true, nil
}
func (f *fakeProjStore) TeamExistsInOrg(context.Context, string, string) (bool, error) {
	return true, nil
}
func (f *fakeProjStore) DepartmentExistsInOrg(context.Context, string, string) (bool, error) {
	return true, nil
}
func (f *fakeProjStore) UserExistsInOrg(context.Context, string, string) (bool, error) {
	return true, nil
}
func (f *fakeProjStore) ResolveRoleID(context.Context, string, string, string) (string, error) {
	return "role-1", nil
}
func (f *fakeProjStore) ListProjects(context.Context, string, string, bool, bool, string, string, helpers.ListParams) ([]Project, int, error) {
	return nil, 0, nil
}
func (f *fakeProjStore) GetProject(_ context.Context, orgID, projectID string) (*Project, error) {
	p, ok := f.projects[projectID]
	if !ok || p.OrgID != orgID {
		return nil, ErrNotFound
	}
	cp := *p
	return &cp, nil
}
func (f *fakeProjStore) CreateProject(_ context.Context, orgID, _ string, in CreateProjectInput) (*Project, error) {
	return &Project{ID: "p-new", OrgID: orgID, Key: in.Key, Name: in.Name, Visibility: in.Visibility, CompletionRule: in.CompletionRule, Status: in.Status, Version: 1}, nil
}
func (f *fakeProjStore) UpdateProject(_ context.Context, orgID, projectID string, _ UpdateProjectInput, _ time.Time) (*Project, error) {
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	return f.GetProject(context.Background(), orgID, projectID)
}
func (f *fakeProjStore) ArchiveOrDeleteProject(context.Context, string, string, time.Time) (*DeleteProjectResult, error) {
	if f.delRes != nil {
		return f.delRes, nil
	}
	return &DeleteProjectResult{Archived: true, Deleted: false, Status: "ARCHIVED"}, nil
}
func (f *fakeProjStore) CanUserAccessProject(context.Context, string, string, *Project, bool) (bool, error) {
	return f.canAccess, nil
}
func (f *fakeProjStore) GetProjectMemberRole(context.Context, string, string, string) (string, error) {
	return f.memberRole, nil
}
func (f *fakeProjStore) ListProjectMembers(context.Context, string, string, helpers.ListParams) ([]ProjectMember, int, error) {
	return nil, 0, nil
}
func (f *fakeProjStore) UpsertProjectMember(context.Context, string, string, string, string) (*ProjectMember, error) {
	return nil, nil
}
func (f *fakeProjStore) RemoveProjectMember(context.Context, string, string, string) error {
	return nil
}
func (f *fakeProjStore) ListMilestones(context.Context, string, string, helpers.ListParams) ([]Milestone, int, error) {
	return nil, 0, nil
}
func (f *fakeProjStore) GetMilestone(context.Context, string, string, string) (*Milestone, error) {
	return nil, ErrNotFound
}
func (f *fakeProjStore) CreateMilestone(_ context.Context, orgID, projectID string, in CreateMilestoneInput) (*Milestone, error) {
	return &Milestone{ID: "ms-1", OrgID: orgID, ProjectID: projectID, Name: in.Name, Status: in.Status}, nil
}
func (f *fakeProjStore) UpdateMilestone(context.Context, string, string, string, UpdateMilestoneInput, time.Time) (*Milestone, error) {
	return nil, nil
}

func TestCreateProjectValidationTableDriven(t *testing.T) {
	svc := NewService(newFakeProjStore(), nil, nil)
	ctx := context.Background()

	badDate := "2026-12-01"
	earlier := "2026-11-01"

	tests := []struct {
		name    string
		in      CreateProjectInput
		wantErr bool
	}{
		{"invalid key 1 char", CreateProjectInput{Key: "A", Name: "Alpha"}, true},
		{"invalid key starts with digit", CreateProjectInput{Key: "1ERP", Name: "ERP"}, true},
		{"short name", CreateProjectInput{Key: "ERP", Name: "X"}, true},
		{"bad visibility", CreateProjectInput{Key: "ERP", Name: "ERP Core", Visibility: "PUBLIC"}, true},
		{"bad completion rule", CreateProjectInput{Key: "ERP", Name: "ERP Core", CompletionRule: "HALF"}, true},
		{"end before start", CreateProjectInput{Key: "ERP", Name: "ERP Core", StartDate: &badDate, EndDate: &earlier}, true},
		{"valid project", CreateProjectInput{Key: "erp", Name: "ERP Implementation", Visibility: "PRIVATE", CompletionRule: "ALL_DONE", Status: "ACTIVE"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := svc.CreateProject(ctx, "org-1", "u-1", tc.in, RequestMeta{})
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("unexpected error for %s: %v", tc.name, err)
				}
				if res.Key != "ERP" {
					t.Fatalf("expected normalized uppercase key ERP, got %q", res.Key)
				}
			}
		})
	}
}

func TestComputePercentCompleteAndPrivateVisibility(t *testing.T) {
	if got := ComputePercentComplete(0, 0); got != 0 {
		t.Fatalf("expected 0 for empty project, got %v", got)
	}
	if got := ComputePercentComplete(1, 3); got != 33.33 {
		t.Fatalf("expected 33.33, got %v", got)
	}
	if got := ComputePercentComplete(4, 4); got != 100 {
		t.Fatalf("expected 100, got %v", got)
	}

	fs := newFakeProjStore()
	svc := NewService(fs, nil, nil)

	// Non-member denied on PRIVATE project (AT-08)
	fs.canAccess = false
	if _, err := svc.GetProject(context.Background(), "org-1", "outsider", "p-priv"); err != ErrForbidden {
		t.Fatalf("expected ErrForbidden for non-member on PRIVATE project, got %v", err)
	}

	// Member allowed on PRIVATE project
	fs.canAccess = true
	if _, err := svc.GetProject(context.Background(), "org-1", "member", "p-priv"); err != nil {
		t.Fatalf("expected access for member, got %v", err)
	}

	// Stale version propagates ErrVersionConflict for project manager
	fs.memberRole = "MANAGER"
	fs.updateErr = ErrVersionConflict
	v := 1
	if _, err := svc.UpdateProject(context.Background(), "org-1", "owner", "p-priv", UpdateProjectInput{Version: &v}, RequestMeta{}); err != ErrVersionConflict {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
}
