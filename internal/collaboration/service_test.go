package collaboration

import (
	"context"
	"reflect"
	"testing"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
)

type stubCollabStore struct {
	canAccess   bool
	resolvedIDs []string
}

func (s *stubCollabStore) CheckTaskAccess(_ context.Context, _, _, _ string, _, _ bool) (bool, error) {
	return s.canAccess, nil
}
func (s *stubCollabStore) ResolveMentionUserIDs(_ context.Context, _ string, _ []string, _ []string) ([]string, error) {
	return s.resolvedIDs, nil
}
func (s *stubCollabStore) ListComments(_ context.Context, _, _ string, _ helpers.ListParams) ([]Comment, int, error) {
	return []Comment{}, 0, nil
}
func (s *stubCollabStore) CreateComment(_ context.Context, orgID, taskID, userID string, in CreateCommentInput, mentions []string, now time.Time) (*Comment, error) {
	return &Comment{ID: "c1", OrgID: orgID, TaskID: taskID, UserID: userID, Body: in.Body, Mentions: mentions, CreatedAt: now, UpdatedAt: now}, nil
}
func (s *stubCollabStore) ListActivity(_ context.Context, _, _ string, _ helpers.ListParams) ([]ActivityItem, int, error) {
	return []ActivityItem{}, 0, nil
}

type recAudit struct {
	entries []audit.Entry
}

func (r *recAudit) Record(_ context.Context, e audit.Entry) error {
	r.entries = append(r.entries, e)
	return nil
}

func TestParseMentionEmailsTableDriven(t *testing.T) {
	cases := []struct {
		body string
		want []string
	}{
		{"No mentions here", nil},
		{"Ping @Alice@Simbatech.com and @bob@simbatech.com", []string{"alice@simbatech.com", "bob@simbatech.com"}},
		{"Duplicate @user@test.et and @USER@TEST.ET", []string{"user@test.et"}},
	}
	for _, tc := range cases {
		got := ParseMentionEmails(tc.body)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("ParseMentionEmails(%q) = %v, want %v", tc.body, got, tc.want)
		}
	}
}

func TestCollaborationServiceValidationAndAudit(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	userID := "00000000-0000-0000-0000-000000000002"
	taskID := "00000000-0000-0000-0000-000000000003"

	aud := &recAudit{}
	st := &stubCollabStore{canAccess: true, resolvedIDs: []string{"00000000-0000-0000-0000-000000000004"}}
	svc := NewService(st, nil, aud)

	if _, err := svc.CreateComment(ctx, orgID, userID, taskID, CreateCommentInput{Body: "   "}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 for blank comment")
	}

	c, err := svc.CreateComment(ctx, orgID, userID, taskID, CreateCommentInput{
		Body: "Please review @lead@simbatech.com",
	}, RequestMeta{Channel: "web"})
	if err != nil {
		t.Fatalf("CreateComment failed: %v", err)
	}
	if len(c.Mentions) != 1 || len(aud.entries) != 1 || aud.entries[0].Action != "collaboration.comment_created" {
		t.Fatalf("unexpected comment/audit state: comment=%+v audit=%+v", c, aud.entries)
	}

	st.canAccess = false
	if _, err := svc.ListActivity(ctx, orgID, userID, taskID, helpers.ListParams{Page: 1, PageSize: 20}); err == nil {
		t.Fatal("expected 403 when task access is false")
	}
}
