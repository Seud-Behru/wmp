package audit

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"wmp/internal/helpers"
)

type Authorizer interface {
	CanReadAudit(ctx context.Context, orgID, userID string) (canOrg bool, canDept bool, err error)
}

type PrincipalFunc func(ctx context.Context) (userID, orgID string, ok bool)

type AuditPage struct {
	Items    []AuditLogRecord `json:"items"`
	Total    int              `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"pageSize"`
}

type Handler struct {
	store     *QueryStore
	principal PrincipalFunc
	authz     Authorizer
	logger    *slog.Logger
}

func NewHandler(store *QueryStore, principal PrincipalFunc, authz Authorizer, logger *slog.Logger) *Handler {
	return &Handler{store: store, principal: principal, authz: authz, logger: logger}
}

var auditSorts = map[string]string{"at": "at"}

// SearchAudit godoc
// @Summary      Search append-only audit log (admin/manager scoped)
// @Tags         Audit
// @Security     BearerAuth
// @Produce      json
// @Param        entity    query     string  false  "Filter by entity (task, project, score_adjustment, work_log, ...)"
// @Param        entityId  query     string  false  "Filter by entity ID"
// @Param        action    query     string  false  "Substring filter on action"
// @Param        userId    query     string  false  "Filter by actor user UUID"
// @Param        channel   query     string  false  "Filter by channel (web, telegram, ai, api, system)"
// @Param        from      query     string  false  "Start timestamp or YYYY-MM-DD"
// @Param        to        query     string  false  "End date YYYY-MM-DD"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Param        dir       query     string  false  "Sort direction (asc, desc)"
// @Success      200       {object}  AuditPage
// @Router       /audit [get]
func (h *Handler) SearchAudit(w http.ResponseWriter, r *http.Request) {
	if h.principal == nil || h.authz == nil || h.store == nil {
		helpers.WriteProblem(w, http.StatusForbidden, "FORBIDDEN", "Audit access is not configured.")
		return
	}
	userID, orgID, ok := h.principal(r.Context())
	if !ok {
		helpers.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	canOrg, canDept, err := h.authz.CanReadAudit(r.Context(), orgID, userID)
	if err != nil {
		helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Permission check failed.")
		return
	}
	if !canOrg && !canDept {
		helpers.WriteProblem(w, http.StatusForbidden, "FORBIDDEN", "You do not have permission to read the audit log.")
		return
	}

	q := r.URL.Query()
	f := SearchFilter{
		Entity:   q.Get("entity"),
		EntityID: q.Get("entityId"),
		Action:   q.Get("action"),
		UserID:   q.Get("userId"),
		Channel:  q.Get("channel"),
		From:     q.Get("from"),
		To:       q.Get("to"),
	}
	if f.UserID != "" && !helpers.IsValidUUID(f.UserID) {
		helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "userId must be a valid UUID.")
		return
	}
	if f.From != "" {
		if _, err := time.Parse("2006-01-02", f.From); err != nil {
			if _, err2 := time.Parse(time.RFC3339, f.From); err2 != nil {
				helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "from must be YYYY-MM-DD or RFC3339.")
				return
			}
		}
	}
	if f.To != "" {
		if _, err := time.Parse("2006-01-02", f.To); err != nil {
			helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "to must be YYYY-MM-DD.")
			return
		}
	}

	lp := helpers.ParseListParams(r, auditSorts, "at")
	items, total, err := h.store.Search(r.Context(), orgID, userID, !canOrg, f, lp)
	if err != nil {
		if h.logger != nil {
			h.logger.Error("audit_search_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
		}
		helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to search audit log.")
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, helpers.PagedResult[AuditLogRecord]{
		Items:    items,
		Total:    total,
		Page:     lp.Page,
		PageSize: lp.PageSize,
	})
}
