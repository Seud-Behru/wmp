package aiguard

import (
	"context"
	"errors"
	"testing"

	"wmp/internal/rbac"
)

type fakeRBAC struct {
	grants map[string]bool
}

func (f fakeRBAC) Can(_ context.Context, userID, action, resource string, scope rbac.Scope) (bool, error) {
	key := userID + ":" + action + ":" + resource + ":" + scope.Type
	return f.grants[key], nil
}

func TestAuthorizeAIQueryAndSanitizePayloadTableDriven(t *testing.T) {
	checker := fakeRBAC{
		grants: map[string]bool{
			"member-1:read:tasks:OWN":               true,
			"member-1:read:projects:PROJECT":        true,
			"manager-1:read:tasks:DEPARTMENT":       true,
			"manager-1:read:evaluations:DEPARTMENT": true,
		},
	}
	authz := NewAuthorizer(checker)

	cases := []struct {
		name           string
		req            QueryRequest
		wantErr        error
		wantAllowEval  bool
		wantRedactPeer bool
		wantEvalVis    string
	}{
		{
			name:    "unauthenticated principal rejected",
			req:     QueryRequest{Resource: "tasks"},
			wantErr: ErrUnauthorized,
		},
		{
			name:    "deny by default when RBAC grant missing (FR-RBAC-04)",
			req:     QueryRequest{OrgID: "org-1", UserID: "guest-1", Resource: "tasks", ScopeType: rbac.ScopeOwn},
			wantErr: ErrForbidden,
		},
		{
			name: "private project denied for non-member (FR-RBAC-05, AT-08)",
			req: QueryRequest{
				OrgID: "org-1", UserID: "member-1", Resource: "projects", ScopeType: rbac.ScopeProject,
				ProjectVisibility: "PRIVATE", IsProjectMember: false,
			},
			wantErr: ErrForbidden,
		},
		{
			name: "group chat blocks evaluation totals even for manager (BR-07, FR-EVL-12)",
			req: QueryRequest{
				OrgID: "org-1", UserID: "manager-1", Channel: "telegram_group",
				Resource: "tasks", ScopeType: rbac.ScopeDepartment, IncludeEvaluations: true,
			},
			wantAllowEval:  false,
			wantRedactPeer: true,
			wantEvalVis:    "HIDDEN",
		},
		{
			name: "member own DM obeys REMARKS_ONLY visibility policy (FR-EVL-11/12)",
			req: QueryRequest{
				OrgID: "org-1", UserID: "member-1", Channel: "dm",
				Resource: "tasks", ScopeType: rbac.ScopeOwn,
				IncludeEvaluations: true, EvalVisibilityPolicy: "REMARKS_ONLY",
			},
			wantAllowEval:  true,
			wantRedactPeer: true,
			wantEvalVis:    "REMARKS_ONLY",
		},
		{
			name: "manager web DM gets department evaluations without peer redaction",
			req: QueryRequest{
				OrgID: "org-1", UserID: "manager-1", Channel: "web",
				Resource: "tasks", ScopeType: rbac.ScopeDepartment, IncludeEvaluations: true,
			},
			wantAllowEval:  true,
			wantRedactPeer: false,
			wantEvalVis:    "FULL",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc, err := authz.AuthorizeAIQuery(context.Background(), tc.req)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected error %v, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if sc.AllowEvaluations != tc.wantAllowEval || sc.RedactPeerTotals != tc.wantRedactPeer || sc.EvalVisibility != tc.wantEvalVis {
				t.Fatalf("unexpected context %+v", sc)
			}
		})
	}

	// Verify FR-EVL-12 field stripping in group vs REMARKS_ONLY vs FULL
	raw := map[string]any{
		"task_key":          "WMP-1",
		"score":             92.5,
		"raw_score":         95.0,
		"final_score":       92.5,
		"penalty_amount":    2.5,
		"evaluator_remarks": "Delivered cleanly",
		"peer_scores":       []int{80, 90},
	}
	groupFiltered := authz.SanitizePayload(&ScopedContext{AllowEvaluations: false, RedactPeerTotals: true}, raw)
	for _, secretKey := range []string{"score", "raw_score", "final_score", "penalty_amount", "evaluator_remarks", "peer_scores"} {
		if _, ok := groupFiltered[secretKey]; ok {
			t.Fatalf("expected %s stripped from group AI payload", secretKey)
		}
	}
	if groupFiltered["task_key"] != "WMP-1" {
		t.Fatalf("expected safe task_key preserved")
	}

	remarksFiltered := authz.SanitizePayload(&ScopedContext{AllowEvaluations: true, EvalVisibility: "REMARKS_ONLY", RedactPeerTotals: true}, raw)
	if _, ok := remarksFiltered["score"]; ok {
		t.Fatalf("expected numeric score stripped for REMARKS_ONLY")
	}
	if remarksFiltered["evaluator_remarks"] != "Delivered cleanly" {
		t.Fatalf("expected remarks kept for REMARKS_ONLY")
	}
}
