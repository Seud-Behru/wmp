package invitations

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/config"
	"wmp/internal/helpers"
	"wmp/internal/mailer"
)

type fakeAudit struct {
	mu      sync.Mutex
	actions []string
}

func (a *fakeAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = append(a.actions, e.Action)
	return nil
}

func (a *fakeAudit) has(action string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, x := range a.actions {
		if x == action {
			return true
		}
	}
	return false
}

type fakeInvRow struct {
	inv       Invitation
	tokenHash string
}

type fakeStore struct {
	mu       sync.Mutex
	seq      int
	scopes   map[string]ActorScope
	depts    map[string]DepartmentRef
	teams    map[string]TeamRef
	accounts map[string]bool
	invites  []*fakeInvRow
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		scopes:   make(map[string]ActorScope),
		depts:    make(map[string]DepartmentRef),
		teams:    make(map[string]TeamRef),
		accounts: make(map[string]bool),
	}
}

func (s *fakeStore) GetActorInviteScope(_ context.Context, _, userID string) (ActorScope, error) {
	return s.scopes[userID], nil
}

func (s *fakeStore) GetDepartment(_ context.Context, _, deptID string) (*DepartmentRef, error) {
	d, ok := s.depts[deptID]
	if !ok {
		return nil, nil
	}
	return &d, nil
}

func (s *fakeStore) GetTeam(_ context.Context, _, teamID string) (*TeamRef, error) {
	tm, ok := s.teams[teamID]
	if !ok {
		return nil, nil
	}
	return &tm, nil
}

func computeFakeStatus(inv Invitation, now time.Time) string {
	if inv.RevokedAt != nil {
		return StatusRevoked
	}
	if inv.AcceptedAt != nil {
		return StatusAccepted
	}
	if !inv.ExpiresAt.After(now) {
		return StatusExpired
	}
	return StatusPending
}

func (s *fakeStore) CreateInvitation(_ context.Context, orgID, actorID, email, role, deptID string, teamID *string, tokenHash string, expiresAt, now time.Time) (*Invitation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := orgID + ":" + strings.ToLower(email)
	if s.accounts[key] {
		return nil, NewConflictError("ACCOUNT_EXISTS", "An account with this email already exists.")
	}
	for _, r := range s.invites {
		if r.inv.OrgID == orgID && strings.EqualFold(r.inv.Email, email) && computeFakeStatus(r.inv, now) == StatusPending {
			return nil, NewConflictError("PENDING_INVITE_EXISTS", "A pending invitation already exists for this email.")
		}
	}
	s.seq++
	id := fmt.Sprintf("11111111-1111-4111-8111-%012d", s.seq)
	dept := s.depts[deptID]
	deptName := dept.Name
	if deptID == "" {
		deptName = ""
	}
	var tName *string
	if teamID != nil {
		if tm, ok := s.teams[*teamID]; ok {
			n := tm.Name
			tName = &n
		}
	}
	inv := Invitation{
		ID: id, OrgID: orgID, Email: strings.ToLower(email), Role: role,
		DepartmentID: deptID, DepartmentName: deptName, TeamID: teamID, TeamName: tName,
		InvitedBy: actorID, ExpiresAt: expiresAt, Status: StatusPending, CreatedAt: now, UpdatedAt: now,
	}
	s.invites = append(s.invites, &fakeInvRow{inv: inv, tokenHash: tokenHash})
	cp := inv
	return &cp, nil
}

func (s *fakeStore) ListInvitations(_ context.Context, orgID string, deptFilter []string, status string, lp helpers.ListParams, now time.Time) ([]Invitation, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Invitation
	for _, r := range s.invites {
		if r.inv.OrgID != orgID {
			continue
		}
		if len(deptFilter) > 0 {
			found := false
			for _, d := range deptFilter {
				if d == r.inv.DepartmentID {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		st := computeFakeStatus(r.inv, now)
		if status != "" && st != status {
			continue
		}
		cp := r.inv
		cp.Status = st
		out = append(out, cp)
	}
	return out, len(out), nil
}

func (s *fakeStore) GetInvitationByID(_ context.Context, orgID, id string, now time.Time) (*Invitation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.invites {
		if r.inv.OrgID == orgID && r.inv.ID == id {
			cp := r.inv
			cp.Status = computeFakeStatus(cp, now)
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (s *fakeStore) ResendInvitation(_ context.Context, orgID, id, newTokenHash string, expiresAt, now time.Time) (*Invitation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.invites {
		if r.inv.OrgID == orgID && r.inv.ID == id {
			if r.inv.AcceptedAt != nil || r.inv.RevokedAt != nil {
				return nil, NewConflictError("INVITE_FINALIZED", "Invitation cannot be resent.")
			}
			r.tokenHash = newTokenHash
			r.inv.ExpiresAt = expiresAt
			r.inv.UpdatedAt = now
			cp := r.inv
			cp.Status = computeFakeStatus(cp, now)
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (s *fakeStore) RevokeInvitation(_ context.Context, orgID, id string, now time.Time) (*Invitation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.invites {
		if r.inv.OrgID == orgID && r.inv.ID == id {
			if r.inv.AcceptedAt != nil || r.inv.RevokedAt != nil {
				return nil, NewConflictError("INVITE_FINALIZED", "Invitation already finalized.")
			}
			t := now
			r.inv.RevokedAt = &t
			r.inv.UpdatedAt = now
			cp := r.inv
			cp.Status = StatusRevoked
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (s *fakeStore) ValidateToken(_ context.Context, tokenHash string, now time.Time) (*ValidateInvitationResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.invites {
		if r.tokenHash == tokenHash {
			if stateErr := invitationStateError(r.inv, now); stateErr != nil {
				return nil, stateErr
			}
			return &ValidateInvitationResponse{
				Email: r.inv.Email, Role: r.inv.Role,
				DepartmentName: r.inv.DepartmentName, TeamName: r.inv.TeamName, ExpiresAt: r.inv.ExpiresAt,
			}, nil
		}
	}
	return nil, ErrNotFound
}

func (s *fakeStore) AcceptInviteTx(_ context.Context, tokenHash, fullName, passwordHash, _ string, _ string, _, _ string, _ time.Duration, now time.Time) (*auth.User, *Invitation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.invites {
		if r.tokenHash == tokenHash {
			if stateErr := invitationStateError(r.inv, now); stateErr != nil {
				return nil, nil, stateErr
			}
			key := r.inv.OrgID + ":" + strings.ToLower(r.inv.Email)
			if s.accounts[key] {
				return nil, nil, NewConflictError("ACCOUNT_EXISTS", "An account with this email already exists.")
			}
			s.accounts[key] = true
			t := now
			r.inv.AcceptedAt = &t
			r.inv.UpdatedAt = now
			r.inv.Status = StatusAccepted
			s.seq++
			u := &auth.User{
				ID: fmt.Sprintf("22222222-2222-4222-8222-%012d", s.seq), OrgID: r.inv.OrgID,
				Email: r.inv.Email, FullName: fullName, PasswordHash: passwordHash,
				Status: auth.UserStatusActive, EmailVerifiedAt: &t, CreatedAt: now,
			}
			cp := r.inv
			return u, &cp, nil
		}
	}
	return nil, nil, ErrNotFound
}

func assertInviteError(t *testing.T, err error, code string, status int) {
	t.Helper()
	ae, ok := AsAppError(err)
	if !ok || ae.Code != code || ae.HTTPStatus != status {
		t.Fatalf("expected %s (%d), got %v", code, status, err)
	}
}

func extractInviteToken(t *testing.T, fm *mailer.FakeMailer) string {
	t.Helper()
	msg, ok := fm.Last()
	if !ok {
		t.Fatal("expected email sent")
	}
	body := msg.TextBody
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, "/accept-invite?token=") {
			u, err := url.Parse(strings.TrimSpace(line))
			if err != nil {
				t.Fatalf("parse invite link: %v", err)
			}
			tok := u.Query().Get("token")
			if tok == "" {
				t.Fatalf("empty token in link %q", line)
			}
			return tok
		}
	}
	t.Fatalf("invite link not found in email:\n%s", body)
	return ""
}

func TestInvitationsScopeRulesExpiryAndLifecycleTableDriven(t *testing.T) {
	orgID := "00000000-0000-4000-8000-000000000001"
	adminID := "00000000-0000-4000-8000-000000000010"
	headID := "00000000-0000-4000-8000-000000000011"
	deptA := "00000000-0000-4000-8000-000000000101"
	deptB := "00000000-0000-4000-8000-000000000102"
	teamA := "00000000-0000-4000-8000-000000000201"
	teamB := "00000000-0000-4000-8000-000000000202"

	st := newFakeStore()
	st.scopes[adminID] = ActorScope{IsOrgAdmin: true}
	st.scopes[headID] = ActorScope{IsOrgAdmin: false, HeadDeptIDs: []string{deptA}}
	st.depts[deptA] = DepartmentRef{ID: deptA, Name: "Engineering"}
	st.depts[deptB] = DepartmentRef{ID: deptB, Name: "Finance"}
	st.teams[teamA] = TeamRef{ID: teamA, Name: "Backend", DepartmentID: &deptA}
	st.teams[teamB] = TeamRef{ID: teamB, Name: "Audit", DepartmentID: &deptB}
	st.accounts[orgID+":existing@simbatech.et"] = true

	cfg := &config.Config{
		Env: "test", JWTSecret: "test-secret-that-is-at-least-32-characters-long",
		AccessTokenTTL: 15 * time.Minute, RefreshTokenTTL: 7 * 24 * time.Hour,
		FrontendURL: "https://wmp.example.com", InviteMinTTL: time.Hour, InviteMaxTTL: 90 * 24 * time.Hour,
	}
	authSvc := auth.NewService(nil, nil, nil, cfg)
	fm := &mailer.FakeMailer{}
	aud := &fakeAudit{}
	svc := NewService(st, authSvc, fm, aud, cfg, nil)

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })
	ctx := context.Background()

	cases := []struct {
		name     string
		actor    string
		in       CreateInvitationInput
		wantCode string
	}{
		{"dept head cannot invite into other dept", headID, CreateInvitationInput{Email: "a@simbatech.et", Role: RoleIntern, DepartmentID: deptB, ExpiresAt: now.Add(24 * time.Hour)}, "FORBIDDEN"},
		{"dept head cannot invite TEAM_LEADER", headID, CreateInvitationInput{Email: "a@simbatech.et", Role: RoleTeamLeader, DepartmentID: deptA, TeamID: &teamA, ExpiresAt: now.Add(24 * time.Hour)}, "FORBIDDEN"},
		{"dept head cannot invite ADMIN", headID, CreateInvitationInput{Email: "a@simbatech.et", Role: RoleAdmin, DepartmentID: deptA, ExpiresAt: now.Add(24 * time.Hour)}, "FORBIDDEN"},
		{"expiresAt below 1h rejected", adminID, CreateInvitationInput{Email: "a@simbatech.et", Role: RoleEmployee, DepartmentID: deptA, ExpiresAt: now.Add(30 * time.Minute)}, "VALIDATION_ERROR"},
		{"expiresAt above 90d rejected", adminID, CreateInvitationInput{Email: "a@simbatech.et", Role: RoleEmployee, DepartmentID: deptA, ExpiresAt: now.Add(91 * 24 * time.Hour)}, "VALIDATION_ERROR"},
		{"team in wrong department rejected", adminID, CreateInvitationInput{Email: "a@simbatech.et", Role: RoleEmployee, DepartmentID: deptA, TeamID: &teamB, ExpiresAt: now.Add(24 * time.Hour)}, "VALIDATION_ERROR"},
		{"already registered email rejected 409", adminID, CreateInvitationInput{Email: "Existing@simbatech.et", Role: RoleEmployee, DepartmentID: deptA, ExpiresAt: now.Add(24 * time.Hour)}, "ACCOUNT_EXISTS"},
		{"dept head invites INTERN in own dept", headID, CreateInvitationInput{Email: "intern1@simbatech.et", Role: RoleIntern, DepartmentID: deptA, TeamID: &teamA, ExpiresAt: now.Add(48 * time.Hour)}, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Create(ctx, orgID, tc.actor, tc.in, RequestMeta{IP: "127.0.0.1"})
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("expected success, got %v", err)
				}
				return
			}
			ae, ok := AsAppError(err)
			if !ok || ae.Code != tc.wantCode {
				t.Fatalf("expected code %s, got %v", tc.wantCode, err)
			}
		})
	}

	// Verify email includes FRONTEND_URL link + Africa/Addis_Ababa expiry, and raw token is hashed in store
	lastMsg, ok := fm.Last()
	if !ok {
		t.Fatal("expected invite email sent")
	}
	if !strings.Contains(lastMsg.TextBody, "https://wmp.example.com/accept-invite?token=") || !strings.Contains(lastMsg.TextBody, "Africa/Addis_Ababa") {
		t.Fatalf("unexpected email body:\n%s", lastMsg.TextBody)
	}
	tok1 := extractInviteToken(t, fm)
	if st.invites[0].tokenHash == tok1 || st.invites[0].tokenHash != auth.HashSecret(tok1) {
		t.Fatal("expected SHA-256 token hash stored, never raw token")
	}

	// Pending invite duplicate rejected 409
	if _, err := svc.Create(ctx, orgID, adminID, CreateInvitationInput{
		Email: "INTERN1@simbatech.et", Role: RoleEmployee, DepartmentID: deptA, ExpiresAt: now.Add(24 * time.Hour),
	}, RequestMeta{}); err == nil {
		t.Fatal("expected duplicate pending invite error")
	}

	// Validate returns metadata
	valRes, err := svc.ValidateToken(ctx, tok1)
	if err != nil || valRes.Email != "intern1@simbatech.et" || valRes.DepartmentName != "Engineering" {
		t.Fatalf("unexpected ValidateToken result: %+v err=%v", valRes, err)
	}

	// Resend generates new token and invalidates old token
	invID := st.invites[0].inv.ID
	if _, err := svc.Resend(ctx, orgID, headID, invID, ResendInvitationInput{ExpiresAt: now.Add(72 * time.Hour)}, RequestMeta{}); err != nil {
		t.Fatalf("Resend failed: %v", err)
	}
	_, oldTokenErr := svc.ValidateToken(ctx, tok1)
	assertInviteError(t, oldTokenErr, "NOT_FOUND", 404)
	tok2 := extractInviteToken(t, fm)

	// Accept checks confirmPassword and password policy
	if _, err := svc.AcceptInvite(ctx, AcceptInviteInput{
		Token: tok2, FullName: "Abebe Bikila", Password: "StrongPassword#2026", ConfirmPassword: "MismatchPassword#2026",
	}, RequestMeta{IP: "127.0.0.1"}); err == nil {
		t.Fatal("expected password mismatch error")
	}

	// Successful accept issues tokens and marks invite ACCEPTED; reusing token is distinguished.
	authRes, err := svc.AcceptInvite(ctx, AcceptInviteInput{
		Token: tok2, FullName: "Abebe Bikila", Password: "StrongPassword#2026", ConfirmPassword: "StrongPassword#2026",
	}, RequestMeta{IP: "127.0.0.1"})
	if err != nil || authRes.AccessToken == "" || authRes.User.Email != "intern1@simbatech.et" {
		t.Fatalf("AcceptInvite failed: %+v err=%v", authRes, err)
	}
	_, validateUsedErr := svc.ValidateToken(ctx, tok2)
	assertInviteError(t, validateUsedErr, "INVITE_ALREADY_ACCEPTED", 409)
	_, acceptUsedErr := svc.AcceptInvite(ctx, AcceptInviteInput{
		Token: tok2, FullName: "Abebe Bikila", Password: "StrongPassword#2026", ConfirmPassword: "StrongPassword#2026",
	}, RequestMeta{IP: "127.0.0.1"})
	assertInviteError(t, acceptUsedErr, "INVITE_ALREADY_ACCEPTED", 409)

	// Revoke & Expiry edge cases
	invRevoke, err := svc.Create(ctx, orgID, adminID, CreateInvitationInput{
		Email: "revoked@simbatech.et", Role: RoleTeamLeader, DepartmentID: deptA, TeamID: &teamA, ExpiresAt: now.Add(24 * time.Hour),
	}, RequestMeta{})
	if err != nil {
		t.Fatal(err)
	}
	tokRevoke := extractInviteToken(t, fm)
	if _, err := svc.Revoke(ctx, orgID, adminID, invRevoke.ID, RequestMeta{}); err != nil {
		t.Fatal(err)
	}
	_, validateRevokedErr := svc.ValidateToken(ctx, tokRevoke)
	assertInviteError(t, validateRevokedErr, "INVITE_REVOKED", 410)
	_, acceptRevokedErr := svc.AcceptInvite(ctx, AcceptInviteInput{
		Token: tokRevoke, FullName: "Abebe Bikila", Password: "StrongPassword#2026", ConfirmPassword: "StrongPassword#2026",
	}, RequestMeta{IP: "127.0.0.1"})
	assertInviteError(t, acceptRevokedErr, "INVITE_REVOKED", 410)

	// Expired token -> generic 404, AND allows creating a new invite for same email once expired
	if _, err := svc.Create(ctx, orgID, adminID, CreateInvitationInput{
		Email: "expiring@simbatech.et", Role: RoleEmployee, DepartmentID: deptA, ExpiresAt: now.Add(2 * time.Hour),
	}, RequestMeta{}); err != nil {
		t.Fatal(err)
	}
	tokExp := extractInviteToken(t, fm)
	now = now.Add(3 * time.Hour)
	_, validateExpiredErr := svc.ValidateToken(ctx, tokExp)
	assertInviteError(t, validateExpiredErr, "INVITE_EXPIRED", 410)
	_, acceptExpiredErr := svc.AcceptInvite(ctx, AcceptInviteInput{
		Token: tokExp, FullName: "Abebe Bikila", Password: "StrongPassword#2026", ConfirmPassword: "StrongPassword#2026",
	}, RequestMeta{IP: "127.0.0.1"})
	assertInviteError(t, acceptExpiredErr, "INVITE_EXPIRED", 410)
	_, unknownValidateErr := svc.ValidateToken(ctx, "unknown-token")
	assertInviteError(t, unknownValidateErr, "NOT_FOUND", 404)
	_, unknownAcceptErr := svc.AcceptInvite(ctx, AcceptInviteInput{
		Token: "unknown-token", FullName: "Abebe Bikila", Password: "StrongPassword#2026", ConfirmPassword: "StrongPassword#2026",
	}, RequestMeta{IP: "127.0.0.1"})
	assertInviteError(t, unknownAcceptErr, "NOT_FOUND", 404)
	if _, err := svc.Create(ctx, orgID, adminID, CreateInvitationInput{
		Email: "expiring@simbatech.et", Role: RoleEmployee, DepartmentID: deptA, ExpiresAt: now.Add(24 * time.Hour),
	}, RequestMeta{}); err != nil {
		t.Fatalf("expected re-invite after previous expired, got %v", err)
	}

	for _, act := range []string{"invitations.created", "invitations.resent", "invitations.revoked", "invitations.accepted"} {
		if !aud.has(act) {
			t.Fatalf("expected audit action %s recorded", act)
		}
	}
}

func TestInvitationsRoleSelectionTableDriven(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	adminID := "00000000-0000-0000-0000-000000000010"
	headID := "00000000-0000-0000-0000-000000000011"
	memberID := "00000000-0000-0000-0000-000000000012"
	ownerID := "00000000-0000-0000-0000-000000000013"
	deptA := "00000000-0000-0000-0000-0000000000a1"
	deptB := "00000000-0000-0000-0000-0000000000b1"
	teamA := "00000000-0000-0000-0000-0000000000a2"

	now := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	st := newFakeStore()
	st.scopes[adminID] = ActorScope{IsOrgAdmin: true}
	st.scopes[ownerID] = ActorScope{IsOrgAdmin: true}
	st.scopes[headID] = ActorScope{HeadDeptIDs: []string{deptA}}
	st.scopes[memberID] = ActorScope{}
	st.depts[deptA] = DepartmentRef{ID: deptA, Name: "Engineering"}
	st.depts[deptB] = DepartmentRef{ID: deptB, Name: "Finance"}
	st.teams[teamA] = TeamRef{ID: teamA, Name: "Backend", DepartmentID: &deptA}

	fm := &mailer.FakeMailer{}
	aud := &fakeAudit{}
	cfg := &config.Config{FrontendURL: "https://wmp.example.com", InviteMinTTL: time.Hour, InviteMaxTTL: 90 * 24 * time.Hour}
	svc := NewService(st, nil, fm, aud, cfg, nil)
	svc.SetClock(func() time.Time { return now })

	roles := []string{
		RoleOwner, RoleAdmin, RoleManager, RoleDepartmentHead, RoleTeamLead,
		RoleTeamLeader, RoleMember, RoleEmployee, RoleIntern, RoleGuest, RoleViewer,
	}
	inviters := []struct {
		name string
		id   string
	}{
		{name: "owner", id: ownerID},
		{name: "admin", id: adminID},
		{name: "department head", id: headID},
		{name: "employee", id: memberID},
	}
	for _, inviter := range inviters {
		for _, role := range roles {
			inviter, role := inviter, role
			t.Run(inviter.name+"/"+role, func(t *testing.T) {
				input := CreateInvitationInput{
					Email:     strings.ToLower(fmt.Sprintf("%s-%s@simbatech.et", strings.ReplaceAll(inviter.name, " ", "-"), role)),
					Role:      role,
					ExpiresAt: now.Add(24 * time.Hour),
				}
				if roleRequiresDepartment(role) {
					input.DepartmentID = deptA
				}
				if roleRequiresTeam(role) {
					input.TeamID = &teamA
				}
				if inviter.id == headID && (role == RoleEmployee || role == RoleIntern) {
					input.DepartmentID = deptA
				}

				inv, err := svc.Create(ctx, orgID, inviter.id, input, RequestMeta{IP: "127.0.0.1"})
				allowed := ((inviter.id == adminID || inviter.id == ownerID) && role != RoleOwner) ||
					(inviter.id == headID && (role == RoleEmployee || role == RoleIntern))
				if allowed {
					if err != nil {
						t.Fatalf("expected invite to be allowed, got %v", err)
					}
					if inv.Role != role {
						t.Fatalf("expected invited role %s, got %s", role, inv.Role)
					}
					return
				}
				ae, ok := AsAppError(err)
				if !ok || ae.Code != "FORBIDDEN" {
					t.Fatalf("expected FORBIDDEN, got %v", err)
				}
			})
		}
	}

	for _, tc := range []struct {
		name string
		in   CreateInvitationInput
		code string
	}{
		{"unknown role", CreateInvitationInput{Email: "unknown@simbatech.et", Role: "SUPERHERO", ExpiresAt: now.Add(24 * time.Hour)}, "VALIDATION_ERROR"},
		{"employee missing department", CreateInvitationInput{Email: "nodept@simbatech.et", Role: RoleEmployee, ExpiresAt: now.Add(24 * time.Hour)}, "VALIDATION_ERROR"},
		{"manager missing department", CreateInvitationInput{Email: "nomgrdept@simbatech.et", Role: RoleManager, ExpiresAt: now.Add(24 * time.Hour)}, "VALIDATION_ERROR"},
		{"team leader missing team", CreateInvitationInput{Email: "noteam@simbatech.et", Role: RoleTeamLeader, DepartmentID: deptA, ExpiresAt: now.Add(24 * time.Hour)}, "VALIDATION_ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Create(ctx, orgID, adminID, tc.in, RequestMeta{})
			ae, ok := AsAppError(err)
			if !ok || ae.Code != tc.code {
				t.Fatalf("expected %s, got %v", tc.code, err)
			}
		})
	}
}
