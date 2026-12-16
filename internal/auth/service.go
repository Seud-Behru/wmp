package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/config"
	"wmp/internal/helpers"
	"wmp/internal/mailer"
)

const (
	verifyOTPTTL       = 10 * time.Minute
	resetOTPTTL        = 30 * time.Minute
	otpResendCooldown  = 60 * time.Second
	otpMaxWrongTries   = 5
	lockoutThreshold   = 5
	lockoutWindow      = 15 * time.Minute
	lockoutDuration    = 15 * time.Minute
	neutralRegisterMsg = "If this email is eligible, a 6-digit verification code has been sent."
	neutralResendMsg   = "If an unverified account exists for this email, a new verification code has been sent."
	neutralForgotMsg   = "If an eligible account exists for this email, a password reset code has been sent."
)

// Service encapsulates all authentication, OTP, lockout, and token rotation business rules without HTTP details.
type Service struct {
	store                 Store
	mailer                mailer.Mailer
	audit                 audit.Recorder
	cfg                   *config.Config
	nowFn                 func() time.Time
	verifyLimiter         *helpers.RateLimiter
	resendLimiter         *helpers.RateLimiter
	changePasswordLimiter *helpers.RateLimiter
}

// NewService constructs an auth Service with UTC clock and per-email OTP rate limiters.
func NewService(store Store, mail mailer.Mailer, aud audit.Recorder, cfg *config.Config) *Service {
	return &Service{
		store:                 store,
		mailer:                mail,
		audit:                 aud,
		cfg:                   cfg,
		nowFn:                 func() time.Time { return time.Now().UTC() },
		verifyLimiter:         helpers.NewRateLimiter(10, 5*time.Minute),
		resendLimiter:         helpers.NewRateLimiter(1, otpResendCooldown),
		changePasswordLimiter: helpers.NewRateLimiter(5, 15*time.Minute),
	}
}

// SetClock overrides the service clock (used in tests to verify expiry, cooldowns, and lockouts deterministically).
func (s *Service) SetClock(fn func() time.Time) {
	s.nowFn = fn
	s.verifyLimiter = helpers.NewRateLimiterWithClock(10, 5*time.Minute, fn)
	s.resendLimiter = helpers.NewRateLimiterWithClock(1, otpResendCooldown, fn)
	s.changePasswordLimiter = helpers.NewRateLimiterWithClock(5, 15*time.Minute, fn)
}

// Register is disabled because onboarding is strictly invitation-only.
func (s *Service) Register(_ context.Context, _ RegisterInput, _ RequestMeta) (*MessageResponse, error) {
	return nil, ErrInvitationRequired
}

// BuildTokenResponse signs a 15-minute access JWT for an already-persisted session.
func (s *Service) BuildTokenResponse(user *User, rawRefresh string, now time.Time) (*AuthTokensResponse, error) {
	accessToken, err := SignAccessToken(s.cfg.JWTSecret, user.ID, user.OrgID, now, s.cfg.AccessTokenTTL)
	if err != nil {
		return nil, err
	}
	return &AuthTokensResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int(s.cfg.AccessTokenTTL.Seconds()),
		RefreshToken: rawRefresh,
		User:         toUserProfile(user),
	}, nil
}

// VerifyOTP validates a 6-digit VERIFY_EMAIL OTP and activates the user inside a transaction.
func (s *Service) VerifyOTP(ctx context.Context, in VerifyOTPInput, meta RequestMeta) (*MessageResponse, error) {
	email := NormalizeEmail(in.Email)
	code := strings.TrimSpace(in.Code)
	if !ValidateEmail(email) {
		return nil, NewValidationError("A valid email address is required.")
	}
	if !isSixDigits(code) {
		return nil, NewValidationError("Verification code must be 6 digits.")
	}

	if !s.verifyLimiter.Allow("verify:" + email) {
		return nil, ErrRateLimited
	}

	orgID, err := s.store.EnsureDefaultOrg(ctx, s.cfg.DefaultOrgName, s.cfg.DefaultTimezone)
	if err != nil {
		return nil, fmt.Errorf("resolve org: %w", err)
	}

	user, err := s.store.GetUserByEmail(ctx, orgID, email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidOTP
		}
		return nil, fmt.Errorf("lookup user for otp: %w", err)
	}
	if user.Status == UserStatusDeactivated {
		return nil, ErrInvalidOTP
	}

	now := s.nowFn().UTC()
	otp, err := s.store.GetNewestActiveOTP(ctx, user.ID, PurposeVerifyEmail)
	if err != nil {
		return nil, err
	}
	if !otp.ExpiresAt.After(now) {
		return nil, ErrOTPExpired
	}
	if otp.Attempts >= otpMaxWrongTries {
		return nil, ErrOTPMaxAttempts
	}

	if !ConstantTimeHashEqual(HashSecret(code), otp.CodeHash) {
		_, invalidated, recErr := s.store.RecordFailedOTPAttempt(ctx, otp.ID, otpMaxWrongTries, now)
		if recErr != nil {
			return nil, fmt.Errorf("record failed otp: %w", recErr)
		}
		if invalidated {
			return nil, ErrOTPMaxAttempts
		}
		return nil, ErrInvalidOTP
	}

	if err := s.store.ConsumeOTPAndActivateUser(ctx, otp.ID, user.ID, now); err != nil {
		return nil, err
	}

	s.recordAudit(ctx, &orgID, &user.ID, meta, "auth.verify_otp", "user", &user.ID)
	return &MessageResponse{Message: "Email verified. You may now sign in."}, nil
}

// ResendOTP enforces a 60-second per-email cooldown and replaces older unused codes with a fresh 6-digit OTP.
func (s *Service) ResendOTP(ctx context.Context, in ResendOTPInput, meta RequestMeta) (*MessageResponse, error) {
	email := NormalizeEmail(in.Email)
	if !ValidateEmail(email) {
		return nil, NewValidationError("A valid email address is required.")
	}

	orgID, err := s.store.EnsureDefaultOrg(ctx, s.cfg.DefaultOrgName, s.cfg.DefaultTimezone)
	if err != nil {
		return nil, fmt.Errorf("resolve org: %w", err)
	}

	now := s.nowFn().UTC()
	user, err := s.store.GetUserByEmail(ctx, orgID, email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// Apply per-email limiter even for missing emails so cooldown timing/429 does not enumerate accounts.
			if !s.resendLimiter.Allow("resend:" + email) {
				return nil, ErrRateLimited
			}
			return &MessageResponse{Message: neutralResendMsg}, nil
		}
		return nil, fmt.Errorf("lookup user for resend: %w", err)
	}

	// Check DB timestamp against injectable clock so cooldown works deterministically in both real time and tests.
	latestAt, err := s.store.GetLatestOTPCreatedAt(ctx, user.ID, PurposeVerifyEmail)
	if err != nil {
		return nil, err
	}
	if latestAt != nil && now.Sub(*latestAt) < otpResendCooldown {
		return nil, ErrRateLimited
	}

	if user.Status != UserStatusInvited {
		return &MessageResponse{Message: neutralResendMsg}, nil
	}

	code, err := GenerateOTPCode()
	if err != nil {
		return nil, err
	}
	otp := &OTPCode{
		OrgID:     orgID,
		UserID:    user.ID,
		Purpose:   PurposeVerifyEmail,
		CodeHash:  HashSecret(code),
		ExpiresAt: now.Add(verifyOTPTTL),
		CreatedAt: now,
	}
	if err := s.store.ReplaceActiveOTP(ctx, otp, now); err != nil {
		return nil, err
	}

	s.sendEmailBestEffort(ctx, mailer.Message{
		To:       email,
		Subject:  "Your new WMP verification code",
		TextBody: fmt.Sprintf("Your new 6-digit verification code is: %s\nIt expires in 10 minutes.\n", code),
	})

	s.recordAudit(ctx, &orgID, &user.ID, meta, "auth.resend_otp", "otp_code", &otp.ID)
	return &MessageResponse{Message: neutralResendMsg}, nil
}

// Login allows only ACTIVE users, enforces 5-failure/15-minute lockout, and issues 15m JWT + 7d refresh token.
func (s *Service) Login(ctx context.Context, in LoginInput, meta RequestMeta) (*AuthTokensResponse, error) {
	email := NormalizeEmail(in.Email)
	if !ValidateEmail(email) || in.Password == "" {
		return nil, NewValidationError("Email and password are required.")
	}

	orgID, err := s.store.EnsureDefaultOrg(ctx, s.cfg.DefaultOrgName, s.cfg.DefaultTimezone)
	if err != nil {
		return nil, fmt.Errorf("resolve org: %w", err)
	}

	now := s.nowFn().UTC()
	user, err := s.store.GetUserByEmail(ctx, orgID, email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			VerifyDummyPassword(in.Password)
			return nil, ErrInvalidCredentials
		}
		return nil, fmt.Errorf("lookup user for login: %w", err)
	}

	if user.LockedUntil != nil && user.LockedUntil.After(now) {
		return nil, ErrAccountLocked
	}

	if user.Status != UserStatusActive {
		// Execute dummy check and return the exact same error message as bad credentials.
		VerifyDummyPassword(in.Password)
		return nil, ErrInvalidCredentials
	}

	if !VerifyPassword(in.Password, user.PasswordHash) {
		lockedNow, recErr := s.store.RecordFailedLogin(ctx, user.ID, lockoutThreshold, lockoutWindow, lockoutDuration, now)
		if recErr != nil {
			return nil, fmt.Errorf("record failed login: %w", recErr)
		}
		if lockedNow {
			s.recordAudit(ctx, &orgID, &user.ID, meta, "auth.account_locked", "user", &user.ID)
			return nil, ErrAccountLocked
		}
		s.recordAudit(ctx, &orgID, &user.ID, meta, "auth.login_failed", "user", &user.ID)
		return nil, ErrInvalidCredentials
	}

	if err := s.store.ResetLoginFailures(ctx, user.ID, now); err != nil {
		return nil, err
	}

	rawRefresh, err := GenerateOpaqueToken(32)
	if err != nil {
		return nil, err
	}
	familyID, err := newUUIDv4()
	if err != nil {
		return nil, fmt.Errorf("generate family id: %w", err)
	}

	rt := &RefreshToken{
		OrgID:     user.OrgID,
		UserID:    user.ID,
		FamilyID:  familyID,
		TokenHash: HashSecret(rawRefresh),
		ExpiresAt: now.Add(s.cfg.RefreshTokenTTL),
		CreatedAt: now,
		UserAgent: meta.UserAgent,
		IP:        meta.IP,
	}
	if err := s.store.CreateRefreshToken(ctx, rt); err != nil {
		return nil, err
	}

	accessToken, err := SignAccessToken(s.cfg.JWTSecret, user.ID, user.OrgID, now, s.cfg.AccessTokenTTL)
	if err != nil {
		return nil, err
	}

	s.recordAudit(ctx, &user.OrgID, &user.ID, meta, "auth.login", "refresh_token", &rt.ID)
	return &AuthTokensResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int(s.cfg.AccessTokenTTL.Seconds()),
		RefreshToken: rawRefresh,
		User:         toUserProfile(user),
	}, nil
}

// Refresh rotates a valid refresh token and revokes the entire token family if reuse is detected (FR-AUTH-06).
func (s *Service) Refresh(ctx context.Context, rawRefreshToken string, meta RequestMeta) (*AuthTokensResponse, error) {
	if strings.TrimSpace(rawRefreshToken) == "" {
		return nil, ErrInvalidToken
	}

	now := s.nowFn().UTC()
	existing, err := s.store.GetRefreshTokenByHash(ctx, HashSecret(rawRefreshToken))
	if err != nil {
		return nil, err
	}

	if existing.RevokedAt != nil || existing.ReplacedBy != nil {
		_ = s.store.RevokeRefreshFamily(ctx, existing.FamilyID, now)
		s.recordAudit(ctx, &existing.OrgID, &existing.UserID, meta, "auth.refresh_reuse_detected", "refresh_token", &existing.FamilyID)
		return nil, ErrTokenReuse
	}
	if !existing.ExpiresAt.After(now) {
		return nil, ErrTokenExpired
	}

	user, err := s.store.GetUserByID(ctx, existing.UserID)
	if err != nil {
		return nil, fmt.Errorf("load user for refresh: %w", err)
	}
	if user.Status != UserStatusActive {
		_ = s.store.RevokeRefreshFamily(ctx, existing.FamilyID, now)
		return nil, ErrInvalidToken
	}
	if user.MustChangePassword {
		return nil, ErrPasswordChangeRequired
	}

	newRaw, err := GenerateOpaqueToken(32)
	if err != nil {
		return nil, err
	}
	next := &RefreshToken{
		OrgID:     user.OrgID,
		UserID:    user.ID,
		FamilyID:  existing.FamilyID,
		TokenHash: HashSecret(newRaw),
		ExpiresAt: now.Add(s.cfg.RefreshTokenTTL),
		CreatedAt: now,
		UserAgent: meta.UserAgent,
		IP:        meta.IP,
	}

	if err := s.store.RotateRefreshToken(ctx, existing.ID, next, now); err != nil {
		if errors.Is(err, ErrTokenReuse) {
			_ = s.store.RevokeRefreshFamily(ctx, existing.FamilyID, now)
			s.recordAudit(ctx, &existing.OrgID, &existing.UserID, meta, "auth.refresh_reuse_detected", "refresh_token", &existing.FamilyID)
		}
		return nil, err
	}

	accessToken, err := SignAccessToken(s.cfg.JWTSecret, user.ID, user.OrgID, now, s.cfg.AccessTokenTTL)
	if err != nil {
		return nil, err
	}

	s.recordAudit(ctx, &user.OrgID, &user.ID, meta, "auth.refresh", "refresh_token", &next.ID)
	return &AuthTokensResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int(s.cfg.AccessTokenTTL.Seconds()),
		RefreshToken: newRaw,
		User:         toUserProfile(user),
	}, nil
}

// Logout revokes the presented refresh token so it cannot be exchanged for new access tokens (FR-AUTH-06).
func (s *Service) Logout(ctx context.Context, rawRefreshToken string, meta RequestMeta) error {
	if strings.TrimSpace(rawRefreshToken) == "" {
		return nil
	}
	now := s.nowFn().UTC()
	rt, err := s.store.GetRefreshTokenByHash(ctx, HashSecret(rawRefreshToken))
	if err != nil {
		return nil
	}
	if err := s.store.RevokeRefreshToken(ctx, rt.ID, now); err != nil {
		return err
	}
	s.recordAudit(ctx, &rt.OrgID, &rt.UserID, meta, "auth.logout", "refresh_token", &rt.ID)
	return nil
}

// Me loads the authenticated user's profile using only the userID from a verified JWT (never from request input).
func (s *Service) Me(ctx context.Context, userID string) (*UserProfile, error) {
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user.Status != UserStatusActive {
		return nil, ErrInvalidToken
	}
	return toUserProfile(user), nil
}

// ForgotPassword issues a 30-minute RESET_PASSWORD OTP neutrally without revealing account existence (FR-AUTH-04).
func (s *Service) ForgotPassword(ctx context.Context, in ForgotPasswordInput, meta RequestMeta) (*MessageResponse, error) {
	email := NormalizeEmail(in.Email)
	if !ValidateEmail(email) {
		return nil, NewValidationError("A valid email address is required.")
	}

	orgID, err := s.store.EnsureDefaultOrg(ctx, s.cfg.DefaultOrgName, s.cfg.DefaultTimezone)
	if err != nil {
		return nil, fmt.Errorf("resolve org: %w", err)
	}

	now := s.nowFn().UTC()
	user, err := s.store.GetUserByEmail(ctx, orgID, email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return &MessageResponse{Message: neutralForgotMsg}, nil
		}
		return nil, fmt.Errorf("lookup user for forgot password: %w", err)
	}
	if user.Status != UserStatusActive {
		return &MessageResponse{Message: neutralForgotMsg}, nil
	}

	latestAt, err := s.store.GetLatestOTPCreatedAt(ctx, user.ID, PurposeResetPassword)
	if err != nil {
		return nil, err
	}
	if latestAt != nil && now.Sub(*latestAt) < otpResendCooldown {
		return nil, ErrRateLimited
	}

	code, err := GenerateOTPCode()
	if err != nil {
		return nil, err
	}
	otp := &OTPCode{
		OrgID:     orgID,
		UserID:    user.ID,
		Purpose:   PurposeResetPassword,
		CodeHash:  HashSecret(code),
		ExpiresAt: now.Add(resetOTPTTL),
		CreatedAt: now,
	}
	if err := s.store.ReplaceActiveOTP(ctx, otp, now); err != nil {
		return nil, err
	}

	s.sendEmailBestEffort(ctx, mailer.Message{
		To:       email,
		Subject:  "Reset your WMP password",
		TextBody: fmt.Sprintf("Your 6-digit password reset code is: %s\nIt expires in 30 minutes.\n", code),
	})

	s.recordAudit(ctx, &orgID, &user.ID, meta, "auth.forgot_password", "otp_code", &otp.ID)
	return &MessageResponse{Message: neutralForgotMsg}, nil
}

// ResetPassword verifies a 30-minute RESET_PASSWORD OTP, enforces password policy, and revokes active sessions.
func (s *Service) ResetPassword(ctx context.Context, in ResetPasswordInput, meta RequestMeta) (*MessageResponse, error) {
	email := NormalizeEmail(in.Email)
	code := strings.TrimSpace(in.Code)
	if !ValidateEmail(email) {
		return nil, NewValidationError("A valid email address is required.")
	}
	if !isSixDigits(code) {
		return nil, NewValidationError("Reset code must be 6 digits.")
	}
	if msg := ValidatePassword(in.NewPassword); msg != "" {
		return nil, NewValidationError(msg)
	}

	if !s.verifyLimiter.Allow("reset:" + email) {
		return nil, ErrRateLimited
	}

	orgID, err := s.store.EnsureDefaultOrg(ctx, s.cfg.DefaultOrgName, s.cfg.DefaultTimezone)
	if err != nil {
		return nil, fmt.Errorf("resolve org: %w", err)
	}

	user, err := s.store.GetUserByEmail(ctx, orgID, email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidOTP
		}
		return nil, fmt.Errorf("lookup user for reset: %w", err)
	}

	now := s.nowFn().UTC()
	otp, err := s.store.GetNewestActiveOTP(ctx, user.ID, PurposeResetPassword)
	if err != nil {
		return nil, err
	}
	if !otp.ExpiresAt.After(now) {
		return nil, ErrOTPExpired
	}
	if otp.Attempts >= otpMaxWrongTries {
		return nil, ErrOTPMaxAttempts
	}

	if !ConstantTimeHashEqual(HashSecret(code), otp.CodeHash) {
		_, invalidated, recErr := s.store.RecordFailedOTPAttempt(ctx, otp.ID, otpMaxWrongTries, now)
		if recErr != nil {
			return nil, fmt.Errorf("record failed reset otp: %w", recErr)
		}
		if invalidated {
			return nil, ErrOTPMaxAttempts
		}
		return nil, ErrInvalidOTP
	}

	pwHash, err := HashPassword(in.NewPassword)
	if err != nil {
		return nil, err
	}
	if err := s.store.ConsumeOTPAndResetPassword(ctx, otp.ID, user.ID, pwHash, now); err != nil {
		return nil, err
	}

	s.recordAudit(ctx, &orgID, &user.ID, meta, "auth.reset_password", "user", &user.ID)
	return &MessageResponse{Message: "Password has been reset. Please sign in with your new password."}, nil
}

func (s *Service) sendEmailBestEffort(ctx context.Context, msg mailer.Message) {
	if s.mailer == nil {
		return
	}
	// Mailer failure must never leak SMTP details or break neutral registration/resend responses.
	_ = s.mailer.Send(ctx, msg)
}

func (s *Service) recordAudit(ctx context.Context, orgID, userID *string, meta RequestMeta, action, entity string, entityID *string) {
	if s.audit == nil {
		return
	}
	ch := meta.Channel
	if ch == "" {
		ch = "web"
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID:     orgID,
		UserID:    userID,
		Channel:   ch,
		Action:    action,
		Entity:    entity,
		EntityID:  entityID,
		IP:        meta.IP,
		RequestID: meta.RequestID,
	})
}

func toUserProfile(u *User) *UserProfile {
	return &UserProfile{
		ID:                 u.ID,
		OrgID:              u.OrgID,
		Email:              u.Email,
		FullName:           u.FullName,
		Status:             u.Status,
		EmailVerifiedAt:    u.EmailVerifiedAt,
		MustChangePassword: u.MustChangePassword,
	}
}

// EnsureInitialAdmin seeds the first OWNER account from ADMIN_EMAIL, ADMIN_INITIAL_PASSWORD, and ADMIN_NAME
// if no ADMIN/OWNER exists yet, failing fast when those environment variables are missing.
func (s *Service) EnsureInitialAdmin(ctx context.Context) error {
	orgID, err := s.store.EnsureDefaultOrg(ctx, s.cfg.DefaultOrgName, s.cfg.DefaultTimezone)
	if err != nil {
		return err
	}
	hasAdmin, err := s.store.HasAdminOrOwner(ctx, orgID)
	if err != nil {
		return err
	}
	if hasAdmin {
		return nil
	}

	email := NormalizeEmail(s.cfg.AdminEmail)
	fullName := strings.TrimSpace(s.cfg.AdminName)
	initialPW := s.cfg.AdminInitialPassword
	if email == "" || initialPW == "" || fullName == "" {
		return fmt.Errorf("no ADMIN or OWNER exists; ADMIN_EMAIL, ADMIN_INITIAL_PASSWORD, and ADMIN_NAME are required")
	}
	if !ValidateEmail(email) {
		return fmt.Errorf("ADMIN_EMAIL must be a valid email address")
	}
	if msg := ValidatePassword(initialPW); msg != "" {
		return fmt.Errorf("ADMIN_INITIAL_PASSWORD invalid: %s", msg)
	}

	pwHash, err := HashPassword(initialPW)
	if err != nil {
		return err
	}
	now := s.nowFn().UTC()
	u, err := s.store.CreateInitialAdmin(ctx, orgID, email, fullName, pwHash, now)
	if err != nil {
		return err
	}
	if u != nil {
		s.recordAudit(ctx, &orgID, &u.ID, RequestMeta{Channel: "system"}, "auth.initial_admin_seeded", "user", &u.ID)
	}
	return nil
}

// ChangePassword verifies currentPassword, enforces password policy, clears must_change_password, and revokes other refresh sessions.
func (s *Service) ChangePassword(ctx context.Context, orgID, userID string, in ChangePasswordInput, currentRefreshToken string, meta RequestMeta) (*MessageResponse, error) {
	if s.changePasswordLimiter != nil && !s.changePasswordLimiter.Allow(userID) {
		return nil, ErrRateLimited
	}
	if in.NewPassword != in.ConfirmPassword {
		return nil, NewValidationError("newPassword and confirmPassword do not match.")
	}
	if in.NewPassword == in.CurrentPassword {
		return nil, NewValidationError("New password must be different from current password.")
	}
	if msg := ValidatePassword(in.NewPassword); msg != "" {
		return nil, NewValidationError(msg)
	}

	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !VerifyPassword(in.CurrentPassword, user.PasswordHash) {
		return nil, ErrInvalidCredentials
	}

	pwHash, err := HashPassword(in.NewPassword)
	if err != nil {
		return nil, err
	}
	keepHash := ""
	if strings.TrimSpace(currentRefreshToken) != "" {
		keepHash = HashSecret(strings.TrimSpace(currentRefreshToken))
	}
	if err := s.store.ChangePasswordAndRevokeOtherSessions(ctx, userID, pwHash, keepHash, s.nowFn().UTC()); err != nil {
		return nil, err
	}
	s.recordAudit(ctx, &orgID, &userID, meta, "auth.password_changed", "user", &userID)
	return &MessageResponse{Message: "Password changed successfully."}, nil
}

func isSixDigits(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}
