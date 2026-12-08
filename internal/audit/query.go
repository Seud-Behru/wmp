package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/helpers"
)

type AuditLogRecord struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	OrgID     *string         `json:"orgId,omitempty"`
	UserID    *string         `json:"userId,omitempty"`
	Channel   string          `json:"channel"`
	Action    string          `json:"action"`
	Entity    string          `json:"entity"`
	EntityID  *string         `json:"entityId,omitempty"`
	Before    json.RawMessage `json:"before,omitempty" swaggertype:"object"`
	After     json.RawMessage `json:"after,omitempty" swaggertype:"object"`
	IP        *string         `json:"ip,omitempty"`
	RequestID *string         `json:"requestId,omitempty"`
}

type SearchFilter struct {
	Entity   string
	EntityID string
	Action   string
	UserID   string
	Channel  string
	From     string
	To       string
}

type QueryStore struct {
	pool *pgxpool.Pool
}

func NewQueryStore(pool *pgxpool.Pool) *QueryStore {
	return &QueryStore{pool: pool}
}

// Search queries the append-only audit_log strictly scoped to orgID (and manager's departments when scopeDeptOnly).
func (s *QueryStore) Search(ctx context.Context, orgID, viewerID string, scopeDeptOnly bool, f SearchFilter, lp helpers.ListParams) ([]AuditLogRecord, int, error) {
	args := []any{orgID, f.Entity, f.EntityID, f.Action, f.UserID, f.Channel, f.From, f.To}
	scopeClause := ""
	if scopeDeptOnly {
		args = append(args, viewerID)
		scopeClause = `
			AND (
				al.user_id = $9::uuid OR
				EXISTS (
					SELECT 1
					FROM department_members dm_actor
					JOIN department_members dm_mgr ON dm_mgr.department_id = dm_actor.department_id AND dm_mgr.org_id = $1::uuid
					WHERE dm_actor.org_id = $1::uuid AND dm_actor.user_id = al.user_id AND dm_mgr.user_id = $9::uuid
				)
			)
		`
	}

	var total int
	countSQL := fmt.Sprintf(`
		SELECT count(*)
		FROM audit_log al
		WHERE al.org_id = $1::uuid
		  AND ($2 = '' OR al.entity = $2)
		  AND ($3 = '' OR al.entity_id = $3)
		  AND ($4 = '' OR al.action ILIKE '%%' || $4 || '%%')
		  AND ($5 = '' OR al.user_id = $5::uuid)
		  AND ($6 = '' OR al.channel = $6)
		  AND ($7 = '' OR al.at >= $7::timestamptz)
		  AND ($8 = '' OR al.at <= ($8::date + interval '1 day'))
		%s
	`, scopeClause)
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count audit_log: %w", err)
	}

	sortDir := "DESC"
	if lp.SortDir == "ASC" {
		sortDir = "ASC"
	}
	limitIdx, offsetIdx := len(args)+1, len(args)+2
	args = append(args, lp.PageSize, lp.Offset)

	listSQL := fmt.Sprintf(`
		SELECT al.id, al.at, al.org_id::text, al.user_id::text, al.channel, al.action,
		       al.entity, al.entity_id, al.before, al.after, al.ip::text, al.request_id
		FROM audit_log al
		WHERE al.org_id = $1::uuid
		  AND ($2 = '' OR al.entity = $2)
		  AND ($3 = '' OR al.entity_id = $3)
		  AND ($4 = '' OR al.action ILIKE '%%' || $4 || '%%')
		  AND ($5 = '' OR al.user_id = $5::uuid)
		  AND ($6 = '' OR al.channel = $6)
		  AND ($7 = '' OR al.at >= $7::timestamptz)
		  AND ($8 = '' OR al.at <= ($8::date + interval '1 day'))
		%s
		ORDER BY al.at %s, al.id %s
		LIMIT $%d OFFSET $%d
	`, scopeClause, sortDir, sortDir, limitIdx, offsetIdx)

	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("search audit_log: %w", err)
	}
	defer rows.Close()

	var items []AuditLogRecord
	for rows.Next() {
		var r AuditLogRecord
		if err := rows.Scan(&r.ID, &r.At, &r.OrgID, &r.UserID, &r.Channel, &r.Action, &r.Entity, &r.EntityID, &r.Before, &r.After, &r.IP, &r.RequestID); err != nil {
			return nil, 0, err
		}
		items = append(items, r)
	}
	if items == nil {
		items = []AuditLogRecord{}
	}
	return items, total, rows.Err()
}
