package ai

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"wmp/internal/dashboards"
	"wmp/internal/helpers"
	"wmp/internal/projects"
	"wmp/internal/rbac"
	"wmp/internal/tasks"
	"wmp/internal/worklogs"
)

func TestToolPermissionsMatchRouteGuards(t *testing.T) {
	routeBytes, err := os.ReadFile(filepath.Join("..", "..", "cmd", "api", "route.go"))
	if err != nil {
		t.Fatalf("read route.go: %v", err)
	}
	routeSrc := string(routeBytes)

	expectedRoutes := map[string]string{
		"list_my_tasks":        `mux.Handle("GET /api/v1/me/tasks"`,
		"get_task":             `mux.Handle("GET /api/v1/tasks/{id}"`,
		"list_blockers":        `mux.Handle("GET /api/v1/tasks"`,
		"get_project_status":   `mux.Handle("GET /api/v1/projects/{id}"`,
		"summarize_logs":       `mux.Handle("GET /api/v1/work-logs"`,
		"draft_task":           `mux.Handle("POST /api/v1/tasks"`,
		"add_comment_proposal": `mux.Handle("POST /api/v1/tasks/{id}/comments"`,
		"log_work_proposal":    `mux.Handle("POST /api/v1/work-logs"`,
	}

	guardRe := regexp.MustCompile(`guard\("([^"]+)",\s*"([^"]+)",\s*rbac\.(Scope[A-Za-z]+)`)
	scopeMap := map[string]string{
		"ScopeOrganization": rbac.ScopeOrganization,
		"ScopeDepartment":   rbac.ScopeDepartment,
		"ScopeTeam":         rbac.ScopeTeam,
		"ScopeProject":      rbac.ScopeProject,
		"ScopeOwn":          rbac.ScopeOwn,
	}

	reg := ToolRegistry()
	if len(reg) != len(expectedRoutes) {
		t.Fatalf("expected %d tools, got %d", len(expectedRoutes), len(reg))
	}

	for toolName, routePrefix := range expectedRoutes {
		spec, ok := reg[toolName]
		if !ok {
			t.Fatalf("missing tool %s", toolName)
		}
		var matchedLine string
		for _, line := range strings.Split(routeSrc, "\n") {
			if strings.Contains(line, routePrefix) {
				matchedLine = line
				break
			}
		}
		if matchedLine == "" {
			t.Fatalf("route not found for %s (%s)", toolName, routePrefix)
		}
		m := guardRe.FindStringSubmatch(matchedLine)
		if len(m) != 4 {
			t.Fatalf("could not parse guard() in %q", matchedLine)
		}
		routeAction, routeResource, routeScope := m[1], m[2], scopeMap[m[3]]
		if spec.Permission.Action != routeAction || spec.Permission.Resource != routeResource || spec.Permission.Scope != routeScope {
			t.Fatalf("tool %s permission %+v != route guard (%s, %s, %s)",
				toolName, spec.Permission, routeAction, routeResource, routeScope)
		}
	}
}

func TestToolExecutorOrderValidationRedactionAndPolicies(t *testing.T) {
	taskID := "11111111-1111-4111-8111-111111111111"
	projID := "22222222-2222-4222-8222-222222222222"
	blockedProjID := "33333333-3333-4333-8333-333333333333"

	policy := &stubPolicyStore{
		blockedProjects: map[string]bool{blockedProjID: true},
	}
	taskStub := &stubTaskReader{
		task: &tasks.Task{
			ID:          taskID,
			Key:         "WMP-42",
			ProjectID:   projID,
			ProjectKey:  "WMP",
			Title:       "Fix login for alice@example.com",
			Description: "Call +251911223344 or email bob@corp.org",
			Status:      "IN_PROGRESS",
			Priority:    "HIGH",
			Assignees: []tasks.TaskAssignee{{
				UserID:   "u1",
				Email:    "secret.assignee@example.com",
				FullName: "Alice",
			}},
		},
	}
	exec := NewToolExecutor(
		&stubRBAC{allow: true},
		policy,
		taskStub,
		&stubProjectReader{},
		&stubWorkLogReader{},
		&stubDashboardReader{},
	)

	ec := ExecContext{
		OrgID:    "org-1",
		UserID:   "user-1",
		Settings: DefaultSettings("org-1"),
	}

	// 1. Unknown tool rejected.
	if _, err := exec.Execute(context.Background(), ec, ToolCall{Name: "delete_project", Arguments: json.RawMessage(`{}`)}); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("expected ErrUnknownTool, got %v", err)
	}

	// 2. Invalid schema rejected (unknown field / bad UUID).
	if _, err := exec.Execute(context.Background(), ec, ToolCall{Name: "get_task", Arguments: json.RawMessage(`{"taskId":"not-a-uuid"}`)}); !errors.Is(err, ErrInvalidToolArgs) {
		t.Fatalf("expected ErrInvalidToolArgs, got %v", err)
	}

	// 3. Valid get_task returns redacted allow-list DTO (no email, no phone).
	res, err := exec.Execute(context.Background(), ec, ToolCall{Name: "get_task", Arguments: json.RawMessage(`{"taskId":"` + taskID + `"}`)})
	if err != nil {
		t.Fatalf("get_task failed: %v", err)
	}
	b, _ := json.Marshal(res.Data)
	out := string(b)
	if strings.Contains(out, "alice@example.com") || strings.Contains(out, "bob@corp.org") || strings.Contains(out, "secret.assignee@example.com") || strings.Contains(out, "+251911223344") {
		t.Fatalf("PII leaked in DTO: %s", out)
	}
	if !strings.Contains(out, "[REDACTED_EMAIL]") || !strings.Contains(out, "[REDACTED_PHONE]") {
		t.Fatalf("expected redacted markers in DTO: %s", out)
	}

	// 4. User opt-out blocks execution.
	policy.optedOut = true
	if _, err := exec.Execute(context.Background(), ec, ToolCall{Name: "get_task", Arguments: json.RawMessage(`{"taskId":"` + taskID + `"}`)}); !errors.Is(err, ErrUserOptedOut) {
		t.Fatalf("expected ErrUserOptedOut, got %v", err)
	}
	policy.optedOut = false

	// 5. no_external_ai project blocks execution.
	taskStub.task.ProjectID = blockedProjID
	if _, err := exec.Execute(context.Background(), ec, ToolCall{Name: "get_task", Arguments: json.RawMessage(`{"taskId":"` + taskID + `"}`)}); !errors.Is(err, ErrProjectExternalAI) {
		t.Fatalf("expected ErrProjectExternalAI, got %v", err)
	}
	taskStub.task.ProjectID = projID

	// 6. RBAC denial blocks execution.
	exec.RBAC = &stubRBAC{allow: false}
	if _, err := exec.Execute(context.Background(), ec, ToolCall{Name: "get_task", Arguments: json.RawMessage(`{"taskId":"` + taskID + `"}`)}); !errors.Is(err, ErrToolForbidden) {
		t.Fatalf("expected ErrToolForbidden, got %v", err)
	}
}

type stubRBAC struct{ allow bool }

func (s *stubRBAC) Can(_ context.Context, _, _, _ string, _ rbac.Scope) (bool, error) {
	return s.allow, nil
}

type stubPolicyStore struct {
	optedOut        bool
	blockedProjects map[string]bool
	proposals       []ProposalRecord
}

func (s *stubPolicyStore) IsUserOptedOut(_ context.Context, _, _ string) (bool, error) {
	return s.optedOut, nil
}
func (s *stubPolicyStore) IsProjectExternalAIBlocked(_ context.Context, _, projectID string) (bool, error) {
	return s.blockedProjects[projectID], nil
}
func (s *stubPolicyStore) BlockedProjectIDs(_ context.Context, _ string) (map[string]bool, error) {
	return s.blockedProjects, nil
}
func (s *stubPolicyStore) CreateProposal(_ context.Context, rec ProposalRecord) (*Proposal, error) {
	s.proposals = append(s.proposals, rec)
	return &Proposal{ID: "prop-1", OrgID: rec.OrgID, UserID: rec.UserID, Action: rec.Action, Status: "PENDING", ExpiresAt: rec.ExpiresAt}, nil
}

type stubTaskReader struct{ task *tasks.Task }

func (s *stubTaskReader) ListMyTasks(_ context.Context, _, _, _ string, _ helpers.ListParams) (helpers.PagedResult[tasks.Task], error) {
	return helpers.PagedResult[tasks.Task]{Items: []tasks.Task{*s.task}, Total: 1}, nil
}
func (s *stubTaskReader) GetTask(_ context.Context, _, _, _ string) (*tasks.Task, error) {
	return s.task, nil
}
func (s *stubTaskReader) ListTasks(_ context.Context, _, _, _, _, _ string, _ helpers.ListParams) (helpers.PagedResult[tasks.Task], error) {
	return helpers.PagedResult[tasks.Task]{Items: []tasks.Task{*s.task}, Total: 1}, nil
}

type stubProjectReader struct{}

func (s *stubProjectReader) GetProject(_ context.Context, _, _, projectID string) (*projects.Project, error) {
	return &projects.Project{ID: projectID, Key: "WMP", Name: "WMP"}, nil
}

type stubWorkLogReader struct{}

func (s *stubWorkLogReader) ListWorkLogs(_ context.Context, _, _, _, _, _, _ string, _ helpers.ListParams) (helpers.PagedResult[worklogs.WorkLog], error) {
	return helpers.PagedResult[worklogs.WorkLog]{}, nil
}

type stubDashboardReader struct{}

func (s *stubDashboardReader) GetProjectDashboard(_ context.Context, _, _, projectID string) (*dashboards.ProjectKPIs, error) {
	return &dashboards.ProjectKPIs{ProjectID: projectID}, nil
}
