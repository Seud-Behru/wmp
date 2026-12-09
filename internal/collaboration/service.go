package collaboration

import (
	"context"
	"regexp"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
	"wmp/internal/rbac"
)

var mentionEmailRe = regexp.MustCompile(`@([a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,})`)

type MentionNotifyHook interface {
	NotifyMentionEmail(ctx context.Context, orgID, recipientID, taskID string) error
}

type Service struct {
	store      Store
	rbac       *rbac.Service
	audit      audit.Recorder
	notifyHook MentionNotifyHook
	nowFn      func() time.Time
}

func (s *Service) SetNotifyHook(hook MentionNotifyHook) {
	s.notifyHook = hook
}

func NewService(store Store, rbacSvc *rbac.Service, aud audit.Recorder) *Service {
	return &Service{
		store: store,
		rbac:  rbacSvc,
		audit: aud,
		nowFn: func() time.Time { return time.Now().UTC() },
	}
}

func (s *Service) ListComments(ctx context.Context, orgID, viewerID, taskID string, lp helpers.ListParams) (helpers.PagedResult[Comment], error) {
	if err := s.ensureCanAccessTask(ctx, orgID, viewerID, taskID); err != nil {
		return helpers.PagedResult[Comment]{}, err
	}
	items, total, err := s.store.ListComments(ctx, orgID, taskID, lp)
	if err != nil {
		return helpers.PagedResult[Comment]{}, err
	}
	return helpers.PagedResult[Comment]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) CreateComment(ctx context.Context, orgID, actorID, taskID string, in CreateCommentInput, meta RequestMeta) (*Comment, error) {
	if err := s.ensureCanAccessTask(ctx, orgID, actorID, taskID); err != nil {
		return nil, err
	}
	in.Body = strings.TrimSpace(in.Body)
	if len([]rune(in.Body)) < 1 || len([]rune(in.Body)) > 4000 {
		return nil, NewValidationError("Comment body must be between 1 and 4000 characters.")
	}
	if in.ParentID != nil && *in.ParentID != "" && !helpers.IsValidUUID(*in.ParentID) {
		return nil, NewValidationError("parentId must be a valid UUID.")
	}
	for _, uid := range in.Mentions {
		if !helpers.IsValidUUID(uid) {
			return nil, NewValidationError("All mention user IDs must be valid UUIDs.")
		}
	}

	emails := ParseMentionEmails(in.Body)
	mentions, err := s.store.ResolveMentionUserIDs(ctx, orgID, in.Mentions, emails)
	if err != nil {
		return nil, err
	}

	c, err := s.store.CreateComment(ctx, orgID, taskID, actorID, in, mentions, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "collaboration.comment_created", "task_comment", c.ID, nil, c)
	if s.notifyHook != nil {
		for _, uid := range mentions {
			if uid != actorID {
				_ = s.notifyHook.NotifyMentionEmail(ctx, orgID, uid, taskID)
			}
		}
	}
	return c, nil
}

func (s *Service) ListActivity(ctx context.Context, orgID, viewerID, taskID string, lp helpers.ListParams) (helpers.PagedResult[ActivityItem], error) {
	if err := s.ensureCanAccessTask(ctx, orgID, viewerID, taskID); err != nil {
		return helpers.PagedResult[ActivityItem]{}, err
	}
	items, total, err := s.store.ListActivity(ctx, orgID, taskID, lp)
	if err != nil {
		return helpers.PagedResult[ActivityItem]{}, err
	}
	return helpers.PagedResult[ActivityItem]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

// ParseMentionEmails extracts unique lowercase email addresses from @email mentions in a comment body.
func ParseMentionEmails(body string) []string {
	matches := mentionEmailRe.FindAllStringSubmatch(body, -1)
	seen := make(map[string]bool)
	var out []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		e := strings.ToLower(strings.TrimSpace(m[1]))
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}

func (s *Service) ensureCanAccessTask(ctx context.Context, orgID, userID, taskID string) error {
	var canReadAll, isGuest bool
	if s.rbac != nil {
		var err error
		canReadAll, err = s.rbac.Can(ctx, userID, "read", "projects", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
		if err != nil {
			return err
		}
		canReadUsers, err := s.rbac.Can(ctx, userID, "read", "users", rbac.Scope{OrgID: orgID, Type: rbac.ScopeTeam})
		if err != nil {
			return err
		}
		isGuest = !canReadUsers
	}
	ok, err := s.store.CheckTaskAccess(ctx, orgID, userID, taskID, canReadAll, isGuest)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func (s *Service) recordAudit(ctx context.Context, orgID, userID string, meta RequestMeta, action, entity, entityID string, before, after any) {
	if s.audit == nil {
		return
	}
	ch := meta.Channel
	if ch == "" {
		ch = "web"
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID: &orgID, UserID: &userID, Channel: ch,
		Action: action, Entity: entity, EntityID: &entityID,
		Before: before, After: after, IP: meta.IP, RequestID: meta.RequestID,
	})
}
