package invitations

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/config"
	"wmp/internal/helpers"
	"wmp/internal/mailer"
)

type Service struct {
	store           Store
	authSvc         *auth.Service
	mailer          mailer.Mailer
	audit           audit.Recorder
	cfg             *config.Config
	logger          *slog.Logger
	nowFn           func() time.Time
	eatLoc          *time.Location
	validateLimiter *helpers.RateLimiter
	acceptLimiter   *helpers.RateLimiter
}

func NewService(store Store, authSvc *auth.Service, mail mailer.Mailer, aud audit.Recorder, cfg *config.Config, logger *slog.Logger) *Service {
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	return &Service{
		store:           store,
		authSvc:         authSvc,
		mailer:          mail,
		audit:           aud,
		cfg:             cfg,
		logger:          logger,
		nowFn:           func() time.Time { return time.Now().UTC() },
		eatLoc:          loc,
		validateLimiter: helpers.NewRateLimiter(10, time.Minute),
		acceptLimiter:   helpers.NewRateLimiter(5, 5*time.Minute),
	}
}

func (s *Service) SetClock(fn func() time.Time) {
	s.nowFn = fn
	s.validateLimiter = helpers.NewRateLimiterWithClock(10, time.Minute, fn)
	s.acceptLimiter = helpers.NewRateLimiterWithClock(5, 5*time.Minute, fn)
}

func (s *Service) Create(ctx context.Context, orgID, actorID string, in CreateInvitationInput, meta RequestMeta) (*Invitation, error) {
	email := auth.NormalizeEmail(in.Email)
	if !auth.ValidateEmail(email) {
		return nil, NewValidationError("A valid email address is required.")
	}
	role := strings.ToUpper(strings.TrimSpace(in.Role))
	if role == RoleOwner {
		return nil, ErrForbidden
	}
	if !isValidInviteRole(role) {
		return nil, NewValidationError("Unknown invitation role.")
	}
	in.DepartmentID = strings.TrimSpace(in.DepartmentID)
	if in.DepartmentID != "" {
		if !helpers.IsValidUUID(in.DepartmentID) {
			return nil, NewValidationError("departmentId must be a valid UUID.")
		}
	} else if roleRequiresDepartment(role) {
		return nil, NewValidationError("departmentId is required for this role.")
	}
	var teamID *string
	if in.TeamID != nil && strings.TrimSpace(*in.TeamID) != "" {
		tid := strings.TrimSpace(*in.TeamID)
		if !helpers.IsValidUUID(tid) {
			return nil, NewValidationError("teamId must be a valid UUID.")
		}
		teamID = &tid
	}
	if teamID != nil && in.DepartmentID == "" {
		return nil, NewValidationError("departmentId is required when teamId is provided.")
	}
	if roleRequiresTeam(role) && teamID == nil {
		return nil, NewValidationError("teamId is required for this role.")
	}

	now := s.nowFn().UTC()
	if err := s.validateExpiresAt(in.ExpiresAt, now); err != nil {
		return nil, err
	}

	actorScope, err := s.store.GetActorInviteScope(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}
	if !actorScope.IsOrgAdmin {
		if len(actorScope.HeadDeptIDs) == 0 {
			return nil, ErrForbidden
		}
		if role != RoleEmployee && role != RoleIntern {
			return nil, ErrForbidden
		}
		if in.DepartmentID == "" || !slices.Contains(actorScope.HeadDeptIDs, in.DepartmentID) {
			return nil, ErrForbidden
		}
	}

	deptName := "Organization"
	if in.DepartmentID != "" {
		dept, err := s.store.GetDepartment(ctx, orgID, in.DepartmentID)
		if err != nil {
			return nil, err
		}
		if dept == nil {
			return nil, NewValidationError("Department not found in organization.")
		}
		deptName = dept.Name
	}

	var teamName *string
	if teamID != nil {
		tm, err := s.store.GetTeam(ctx, orgID, *teamID)
		if err != nil {
			return nil, err
		}
		if tm == nil {
			return nil, NewValidationError("Team not found in organization.")
		}
		if tm.DepartmentID == nil || *tm.DepartmentID != in.DepartmentID {
			return nil, NewValidationError("Team does not belong to the selected department.")
		}
		teamName = &tm.Name
	}

	rawToken, err := auth.GenerateOpaqueToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate invite token: %w", err)
	}
	inv, err := s.store.CreateInvitation(ctx, orgID, actorID, email, role, in.DepartmentID, teamID, auth.HashSecret(rawToken), in.ExpiresAt.UTC(), now)
	if err != nil {
		return nil, err
	}

	s.sendInviteEmail(ctx, email, role, deptName, teamName, rawToken, inv.ExpiresAt)
	s.recordAudit(ctx, orgID, &actorID, meta, "invitations.created", inv.ID, nil, map[string]any{
		"role":         inv.Role,
		"departmentId": inv.DepartmentID,
		"teamId":       inv.TeamID,
		"expiresAt":    inv.ExpiresAt,
	})
	return inv, nil
}

func (s *Service) List(ctx context.Context, orgID, actorID, status string, lp helpers.ListParams) (PagedInvitations, error) {
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != "" && status != StatusPending && status != StatusAccepted && status != StatusExpired && status != StatusRevoked {
		return PagedInvitations{}, NewValidationError("status must be PENDING, ACCEPTED, EXPIRED, or REVOKED.")
	}

	actorScope, err := s.store.GetActorInviteScope(ctx, orgID, actorID)
	if err != nil {
		return PagedInvitations{}, err
	}
	var deptFilter []string
	if !actorScope.IsOrgAdmin {
		if len(actorScope.HeadDeptIDs) == 0 {
			return PagedInvitations{}, ErrForbidden
		}
		deptFilter = actorScope.HeadDeptIDs
	}

	items, total, err := s.store.ListInvitations(ctx, orgID, deptFilter, status, lp, s.nowFn().UTC())
	if err != nil {
		return PagedInvitations{}, err
	}
	return PagedInvitations{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) Resend(ctx context.Context, orgID, actorID, id string, in ResendInvitationInput, meta RequestMeta) (*Invitation, error) {
	if !helpers.IsValidUUID(id) {
		return nil, ErrNotFound
	}
	now := s.nowFn().UTC()
	if err := s.validateExpiresAt(in.ExpiresAt, now); err != nil {
		return nil, err
	}

	existing, err := s.store.GetInvitationByID(ctx, orgID, id, now)
	if err != nil {
		return nil, err
	}
	actorScope, err := s.store.GetActorInviteScope(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}
	if !actorScope.IsOrgAdmin {
		if !slices.Contains(actorScope.HeadDeptIDs, existing.DepartmentID) || (existing.Role != RoleEmployee && existing.Role != RoleIntern) {
			return nil, ErrForbidden
		}
	}

	rawToken, err := auth.GenerateOpaqueToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate invite token: %w", err)
	}
	updated, err := s.store.ResendInvitation(ctx, orgID, id, auth.HashSecret(rawToken), in.ExpiresAt.UTC(), now)
	if err != nil {
		return nil, err
	}

	s.sendInviteEmail(ctx, updated.Email, updated.Role, updated.DepartmentName, updated.TeamName, rawToken, updated.ExpiresAt)
	s.recordAudit(ctx, orgID, &actorID, meta, "invitations.resent", updated.ID, map[string]any{"expiresAt": existing.ExpiresAt}, map[string]any{"expiresAt": updated.ExpiresAt})
	return updated, nil
}

func (s *Service) Revoke(ctx context.Context, orgID, actorID, id string, meta RequestMeta) (*Invitation, error) {
	if !helpers.IsValidUUID(id) {
		return nil, ErrNotFound
	}
	now := s.nowFn().UTC()
	existing, err := s.store.GetInvitationByID(ctx, orgID, id, now)
	if err != nil {
		return nil, err
	}
	actorScope, err := s.store.GetActorInviteScope(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}
	if !actorScope.IsOrgAdmin {
		if !slices.Contains(actorScope.HeadDeptIDs, existing.DepartmentID) || (existing.Role != RoleEmployee && existing.Role != RoleIntern) {
			return nil, ErrForbidden
		}
	}

	revoked, err := s.store.RevokeInvitation(ctx, orgID, id, now)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, &actorID, meta, "invitations.revoked", revoked.ID, map[string]any{"status": existing.Status}, map[string]any{"status": revoked.Status})
	return revoked, nil
}

func (s *Service) ValidateToken(ctx context.Context, rawToken string) (*ValidateInvitationResponse, error) {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return nil, ErrNotFound
	}
	tokenHash := auth.HashSecret(tok)
	if !s.validateLimiter.Allow("validate:" + tokenHash) {
		return nil, ErrRateLimited
	}
	return s.store.ValidateToken(ctx, tokenHash, s.nowFn().UTC())
}

func (s *Service) AcceptInvite(ctx context.Context, in AcceptInviteInput, meta RequestMeta) (*auth.AuthTokensResponse, error) {
	tok := strings.TrimSpace(in.Token)
	if tok == "" {
		return nil, ErrNotFound
	}
	tokenHash := auth.HashSecret(tok)
	if !s.acceptLimiter.Allow("accept:" + tokenHash) {
		return nil, ErrRateLimited
	}

	fullName := strings.TrimSpace(in.FullName)
	if len(fullName) < 2 || len(fullName) > 120 {
		return nil, NewValidationError("Full name must be between 2 and 120 characters.")
	}
	if in.Password != in.ConfirmPassword {
		return nil, NewValidationError("Password and confirmPassword must match.")
	}
	if msg := auth.ValidatePassword(in.Password); msg != "" {
		return nil, NewValidationError(msg)
	}

	pwHash, err := auth.HashPassword(in.Password)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}
	rawRefresh, err := auth.GenerateOpaqueToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}
	familyID, err := newUUIDv4()
	if err != nil {
		return nil, fmt.Errorf("generate family id: %w", err)
	}

	now := s.nowFn().UTC()
	refreshTTL := 7 * 24 * time.Hour
	if s.cfg != nil && s.cfg.RefreshTokenTTL > 0 {
		refreshTTL = s.cfg.RefreshTokenTTL
	}

	user, inv, err := s.store.AcceptInviteTx(
		ctx,
		tokenHash,
		fullName,
		pwHash,
		auth.HashSecret(rawRefresh),
		familyID,
		meta.UserAgent,
		meta.IP,
		refreshTTL,
		now,
	)
	if err != nil {
		return nil, err
	}

	resp, err := s.authSvc.BuildTokenResponse(user, rawRefresh, now)
	if err != nil {
		return nil, err
	}

	s.recordAudit(ctx, inv.OrgID, &user.ID, meta, "invitations.accepted", inv.ID, nil, map[string]any{
		"userId":       user.ID,
		"role":         inv.Role,
		"departmentId": inv.DepartmentID,
		"teamId":       inv.TeamID,
	})
	return resp, nil
}

func (s *Service) validateExpiresAt(expiresAt, now time.Time) error {
	if expiresAt.IsZero() {
		return NewValidationError("expiresAt is required.")
	}
	minTTL := time.Hour
	maxTTL := 90 * 24 * time.Hour
	if s.cfg != nil {
		if s.cfg.InviteMinTTL > 0 {
			minTTL = s.cfg.InviteMinTTL
		}
		if s.cfg.InviteMaxTTL > 0 {
			maxTTL = s.cfg.InviteMaxTTL
		}
	}
	diff := expiresAt.Sub(now)
	if diff < minTTL {
		return NewValidationError(fmt.Sprintf("expiresAt must be at least %s in the future.", minTTL))
	}
	if diff > maxTTL {
		return NewValidationError(fmt.Sprintf("expiresAt cannot exceed %s in the future.", maxTTL))
	}
	return nil
}

func (s *Service) sendInviteEmail(ctx context.Context, toEmail, role, deptName string, teamName *string, rawToken string, expiresAt time.Time) {
	if s.mailer == nil {
		return
	}
	base := "http://localhost:5173"
	if s.cfg != nil && s.cfg.FrontendURL != "" {
		base = s.cfg.FrontendURL
	}
	link := fmt.Sprintf("%s/accept-invite?token=%s", strings.TrimRight(base, "/"), url.QueryEscape(rawToken))
	expiryEAT := expiresAt.In(s.eatLoc).Format("2006-01-02 15:04:05 Africa/Addis_Ababa")
	teamLine := ""
	if teamName != nil && *teamName != "" {
		teamLine = fmt.Sprintf("Team: %s\n", *teamName)
	}
	body := fmt.Sprintf(
		"You have been invited to join WMP.\n\nRole: %s\nDepartment: %s\n%s\nAccept your invitation here:\n%s\n\nThis invitation expires on %s.\n",
		role, deptName, teamLine, link, expiryEAT,
	)
	if err := s.mailer.Send(ctx, mailer.Message{
		To:       toEmail,
		Subject:  "You are invited to WMP",
		TextBody: body,
	}); err != nil && s.logger != nil {
		s.logger.Warn("invite_email_send_failed", "error", err)
	}
}

func (s *Service) recordAudit(ctx context.Context, orgID string, userID *string, meta RequestMeta, action, entityID string, before, after any) {
	if s.audit == nil {
		return
	}
	ch := meta.Channel
	if ch == "" {
		ch = "web"
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID:     &orgID,
		UserID:    userID,
		Channel:   ch,
		Action:    action,
		Entity:    "invitation",
		EntityID:  &entityID,
		Before:    before,
		After:     after,
		IP:        meta.IP,
		RequestID: meta.RequestID,
	})
}

func isValidInviteRole(role string) bool {
	switch role {
	case RoleAdmin, RoleManager, RoleDepartmentHead, RoleTeamLead, RoleTeamLeader, RoleMember, RoleEmployee, RoleIntern, RoleGuest, RoleViewer:
		return true
	default:
		return false
	}
}

func roleRequiresDepartment(role string) bool {
	switch role {
	case RoleManager, RoleDepartmentHead, RoleTeamLead, RoleTeamLeader, RoleMember, RoleEmployee, RoleIntern:
		return true
	default:
		return false
	}
}

func roleRequiresTeam(role string) bool {
	return role == RoleTeamLead || role == RoleTeamLeader
}

func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
