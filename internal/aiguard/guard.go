package aiguard

import (
	"context"
	"errors"
	"strings"
	"time"

	"wmp/internal/rbac"
)

var (
	ErrUnauthorized = errors.New("missing authenticated principal")
	ErrForbidden    = errors.New("forbidden by RBAC or visibility policy")
	ErrValidation   = errors.New("invalid AI query parameters")
)

// PermissionChecker decouples AI query authorization from the concrete RBAC store (FR-AI-03).
type PermissionChecker interface {
	Can(ctx context.Context, userID, action, resource string, scope rbac.Scope) (bool, error)
}

// QueryRequest describes an AI assistant request scoped to an organization, user, and delivery channel.
type QueryRequest struct {
	OrgID                string
	UserID               string
	Channel              string // "web", "dm", "group", "telegram_group"
	Resource             string // "tasks", "projects", "work_logs", "reports", "evaluations"
	Action               string // defaults to "read"
	ScopeType            string // ORG, DEPARTMENT, TEAM, PROJECT, OWN
	ScopeID              string
	ProjectVisibility    string // PRIVATE, TEAM, DEPARTMENT, COMPANY
	IsProjectMember      bool
	IncludeEvaluations   bool
	EvalVisibilityPolicy string // HIDDEN, REMARKS_ONLY, TOTALS_ONLY, FULL
}

// ScopedContext represents the least-privilege data boundary granted to an AI prompt or tool call.
type ScopedContext struct {
	OrgID            string
	UserID           string
	Channel          string
	Resource         string
	AllowEvaluations bool
	EvalVisibility   string
	RedactPeerTotals bool
	IssuedAt         time.Time
}

// Authorizer enforces FR-AI-03, FR-RBAC-04, and FR-EVL-12 before any AI data retrieval runs.
type Authorizer struct {
	rbac  PermissionChecker
	nowFn func() time.Time
}

// NewAuthorizer builds an AI permission filter using the same RBAC checker as HTTP handlers.
func NewAuthorizer(rbacChecker PermissionChecker) *Authorizer {
	return &Authorizer{
		rbac:  rbacChecker,
		nowFn: func() time.Time { return time.Now().UTC() },
	}
}

// AuthorizeAIQuery resolves the exact permission and confidentiality boundary for a future AI assistant call (FR-AI-03).
// Why: AI must inherit the caller's deny-by-default RBAC rules (FR-RBAC-04), private project visibility (FR-RBAC-05),
// and evaluation confidentiality (BR-07, FR-EVL-12) so no prompt can leak confidential scores or cross-org rows.
func (a *Authorizer) AuthorizeAIQuery(ctx context.Context, req QueryRequest) (*ScopedContext, error) {
	if strings.TrimSpace(req.OrgID) == "" || strings.TrimSpace(req.UserID) == "" {
		return nil, ErrUnauthorized
	}
	if a.rbac == nil {
		return nil, ErrForbidden
	}

	resource := strings.ToLower(strings.TrimSpace(req.Resource))
	if resource == "" {
		return nil, ErrValidation
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "read"
	}
	scopeType := strings.ToUpper(strings.TrimSpace(req.ScopeType))
	if scopeType == "" {
		scopeType = rbac.ScopeOwn
	}

	allowed, err := a.rbac.Can(ctx, req.UserID, action, resource, rbac.Scope{
		OrgID:   req.OrgID,
		Type:    scopeType,
		ScopeID: req.ScopeID,
	})
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrForbidden
	}

	// Enforce PRIVATE project membership check identically to projects.Service (FR-RBAC-05, AT-08).
	if strings.EqualFold(req.ProjectVisibility, "PRIVATE") && !req.IsProjectMember {
		return nil, ErrForbidden
	}

	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	if channel == "" {
		channel = "web"
	}
	isGroupChannel := channel == "group" || channel == "telegram_group" || channel == "team_chat"

	allowEval := false
	evalVisibility := "HIDDEN"
	redactPeers := true

	// Confidential evaluation data is strictly blocked in group/shared channels (BR-07, FR-EVL-12).
	if !isGroupChannel && req.IncludeEvaluations {
		canEval, err := a.rbac.Can(ctx, req.UserID, "read", "evaluations", rbac.Scope{
			OrgID:   req.OrgID,
			Type:    scopeType,
			ScopeID: req.ScopeID,
		})
		if err != nil {
			return nil, err
		}
		if canEval {
			allowEval = true
			evalVisibility = "FULL"
			redactPeers = scopeType == rbac.ScopeOwn
		} else if policy := strings.ToUpper(strings.TrimSpace(req.EvalVisibilityPolicy)); policy != "" && policy != "HIDDEN" && scopeType == rbac.ScopeOwn {
			allowEval = true
			evalVisibility = policy
			redactPeers = true
		}
	}

	return &ScopedContext{
		OrgID:            req.OrgID,
		UserID:           req.UserID,
		Channel:          channel,
		Resource:         resource,
		AllowEvaluations: allowEval,
		EvalVisibility:   evalVisibility,
		RedactPeerTotals: redactPeers,
		IssuedAt:         a.nowFn(),
	}, nil
}

// SanitizePayload strips confidential evaluation fields from AI tool payloads unless explicitly authorized (FR-EVL-12).
func (a *Authorizer) SanitizePayload(sc *ScopedContext, payload map[string]any) map[string]any {
	out := make(map[string]any, len(payload))
	for k, v := range payload {
		out[k] = v
	}
	if sc == nil || sc.RedactPeerTotals {
		delete(out, "peer_scores")
		delete(out, "peer_penalties")
		delete(out, "team_rankings")
	}
	if sc == nil || !sc.AllowEvaluations {
		delete(out, "score")
		delete(out, "raw_score")
		delete(out, "final_score")
		delete(out, "penalty_amount")
		delete(out, "penalties")
		delete(out, "evaluator_remarks")
		return out
	}
	switch sc.EvalVisibility {
	case "REMARKS_ONLY":
		delete(out, "score")
		delete(out, "raw_score")
		delete(out, "final_score")
		delete(out, "penalty_amount")
	case "TOTALS_ONLY":
		delete(out, "evaluator_remarks")
	}
	return out
}
