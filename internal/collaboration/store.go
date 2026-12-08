package collaboration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/helpers"
)

type Store interface {
	CheckTaskAccess(ctx context.Context, orgID, userID, taskID string, canReadAll, isGuest bool) (bool, error)
	ResolveMentionUserIDs(ctx context.Context, orgID string, explicitIDs []string, emails []string) ([]string, error)
	ListComments(ctx context.Context, orgID, taskID string, lp helpers.ListParams) ([]Comment, int, error)
	CreateComment(ctx context.Context, orgID, taskID, userID string, in CreateCommentInput, mentions []string, now time.Time) (*Comment, error)
	ListActivity(ctx context.Context, orgID, taskID string, lp helpers.ListParams) ([]ActivityItem, int, error)
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) CheckTaskAccess(ctx context.Context, orgID, userID, taskID string, canReadAll, isGuest bool) (bool, error) {
	var projID, visibility string
	var deptID, teamID, ownerID *string
	err := s.pool.QueryRow(ctx, `
		SELECT p.id::text, p.visibility, p.department_id::text, p.team_id::text, p.owner_id::text
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		WHERE t.id = $1::uuid AND t.org_id = $2::uuid AND t.archived_at IS NULL
	`, taskID, orgID).Scan(&projID, &visibility, &deptID, &teamID, &ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	if canReadAll {
		return true, nil
	}
	if ownerID != nil && *ownerID == userID {
		return true, nil
	}
	var isMember bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM project_members WHERE org_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid)
	`, orgID, projID, userID).Scan(&isMember); err != nil {
		return false, err
	}
	if isMember {
		return true, nil
	}
	if isGuest {
		return false, nil
	}
	switch visibility {
	case "COMPANY":
		return true, nil
	case "DEPARTMENT":
		if deptID == nil {
			return false, nil
		}
		var ok bool
		_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM department_members WHERE org_id = $1::uuid AND department_id = $2::uuid AND user_id = $3::uuid)`, orgID, *deptID, userID).Scan(&ok)
		return ok, nil
	case "TEAM":
		if teamID == nil {
			return false, nil
		}
		var ok bool
		_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM team_members WHERE org_id = $1::uuid AND team_id = $2::uuid AND user_id = $3::uuid)`, orgID, *teamID, userID).Scan(&ok)
		return ok, nil
	default:
		return false, nil
	}
}

func (s *PostgresStore) ResolveMentionUserIDs(ctx context.Context, orgID string, explicitIDs []string, emails []string) ([]string, error) {
	seen := make(map[string]bool)
	var resolved []string
	if len(explicitIDs) > 0 {
		rows, err := s.pool.Query(ctx, `
			SELECT id::text FROM users WHERE org_id = $1::uuid AND id = ANY($2::uuid[]) AND status = 'ACTIVE'
		`, orgID, explicitIDs)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && !seen[id] {
				seen[id] = true
				resolved = append(resolved, id)
			}
		}
		rows.Close()
	}
	if len(emails) > 0 {
		rows, err := s.pool.Query(ctx, `
			SELECT id::text FROM users WHERE org_id = $1::uuid AND lower(email) = ANY($2::text[]) AND status = 'ACTIVE'
		`, orgID, emails)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && !seen[id] {
				seen[id] = true
				resolved = append(resolved, id)
			}
		}
		rows.Close()
	}
	if resolved == nil {
		resolved = []string{}
	}
	return resolved, nil
}

func (s *PostgresStore) ListComments(ctx context.Context, orgID, taskID string, lp helpers.ListParams) ([]Comment, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM task_comments WHERE org_id = $1::uuid AND task_id = $2::uuid`, orgID, taskID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT c.id::text, c.org_id::text, c.task_id::text, c.user_id::text, u.full_name,
		       c.parent_id::text, c.body, c.mentions, c.created_at, c.updated_at
		FROM task_comments c
		JOIN users u ON u.id = c.user_id
		WHERE c.org_id = $1::uuid AND c.task_id = $2::uuid
		ORDER BY c.created_at ASC
		LIMIT $3 OFFSET $4
	`, orgID, taskID, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []Comment
	for rows.Next() {
		var c Comment
		var mRaw []byte
		if err := rows.Scan(&c.ID, &c.OrgID, &c.TaskID, &c.UserID, &c.AuthorName, &c.ParentID, &c.Body, &mRaw, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal(mRaw, &c.Mentions)
		if c.Mentions == nil {
			c.Mentions = []string{}
		}
		items = append(items, c)
	}
	if items == nil {
		items = []Comment{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) CreateComment(ctx context.Context, orgID, taskID, userID string, in CreateCommentInput, mentions []string, now time.Time) (*Comment, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if in.ParentID != nil && *in.ParentID != "" {
		var ok bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM task_comments WHERE id = $1::uuid AND org_id = $2::uuid AND task_id = $3::uuid)
		`, *in.ParentID, orgID, taskID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, NewValidationError("parentId must belong to the same task.")
		}
	}

	mJSON, _ := json.Marshal(mentions)
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO task_comments (org_id, task_id, user_id, parent_id, body, mentions, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6::jsonb, $7, $7)
		RETURNING id::text
	`, orgID, taskID, userID, deref(in.ParentID), in.Body, mJSON, now).Scan(&id); err != nil {
		return nil, err
	}

	changes, _ := json.Marshal(map[string]any{"commentId": id, "mentions": mentions})
	if _, err := tx.Exec(ctx, `
		INSERT INTO task_history (org_id, task_id, actor_id, action, changes, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'comment_added', $4::jsonb, $5)
	`, orgID, taskID, userID, changes, now); err != nil {
		return nil, err
	}

	for _, uid := range mentions {
		if uid == userID {
			continue
		}
		_, _ = tx.Exec(ctx, `
			INSERT INTO notifications (org_id, user_id, kind, title, body, entity_type, entity_id)
			VALUES ($1::uuid, $2::uuid, 'COMMENT_MENTION', 'Mentioned in task comment',
			        'You were mentioned in a comment on task ' || $3 || '.', 'task', $3)
		`, orgID, uid, taskID)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	var out Comment
	var mRaw []byte
	err = s.pool.QueryRow(ctx, `
		SELECT c.id::text, c.org_id::text, c.task_id::text, c.user_id::text, u.full_name,
		       c.parent_id::text, c.body, c.mentions, c.created_at, c.updated_at
		FROM task_comments c
		JOIN users u ON u.id = c.user_id
		WHERE c.id = $1::uuid
	`, id).Scan(&out.ID, &out.OrgID, &out.TaskID, &out.UserID, &out.AuthorName, &out.ParentID, &out.Body, &mRaw, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("fetch created comment: %w", err)
	}
	_ = json.Unmarshal(mRaw, &out.Mentions)
	if out.Mentions == nil {
		out.Mentions = []string{}
	}
	return &out, nil
}

func (s *PostgresStore) ListActivity(ctx context.Context, orgID, taskID string, lp helpers.ListParams) ([]ActivityItem, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM task_history WHERE org_id = $1::uuid AND task_id = $2::uuid)
		     + (SELECT count(*) FROM task_comments WHERE org_id = $1::uuid AND task_id = $2::uuid)
	`, orgID, taskID).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT source, actor_id, actor_name, action, summary, created_at
		FROM (
			SELECT 'HISTORY' AS source, th.actor_id::text AS actor_id, COALESCE(u.full_name, 'System') AS actor_name,
			       th.action, th.changes::text AS summary, th.created_at
			FROM task_history th
			LEFT JOIN users u ON u.id = th.actor_id
			WHERE th.org_id = $1::uuid AND th.task_id = $2::uuid
			UNION ALL
			SELECT 'COMMENT' AS source, tc.user_id::text AS actor_id, u.full_name AS actor_name,
			       'commented' AS action, LEFT(tc.body, 200) AS summary, tc.created_at
			FROM task_comments tc
			JOIN users u ON u.id = tc.user_id
			WHERE tc.org_id = $1::uuid AND tc.task_id = $2::uuid
		) feed
		ORDER BY created_at DESC
		LIMIT $3 OFFSET $4
	`, orgID, taskID, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []ActivityItem
	for rows.Next() {
		var a ActivityItem
		if err := rows.Scan(&a.Source, &a.ActorID, &a.ActorName, &a.Action, &a.Summary, &a.CreatedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, a)
	}
	if items == nil {
		items = []ActivityItem{}
	}
	return items, total, rows.Err()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
