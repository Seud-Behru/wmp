package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"wmp/internal/audit"
	"wmp/internal/config"
	"wmp/internal/mailer"
)

type fakeAudit struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (a *fakeAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, e)
	return nil
}

func (a *fakeAudit) hasAction(action string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.entries {
		if e.Action == action {
			return true
		}
	}
	return false
}

type fakeStore struct {
	mu       sync.Mutex
	orgID    string
	users    map[string]*User
	otps     []*OTPCode
	tokens   map[string]*RefreshToken
	seq      int
	hasAdmin bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		orgID:  "00000000-0000-4000-8000-000000000001",
		users:  make(map[string]*User),
		tokens: make(map[string]*RefreshToken),
	}
}

func (s *fakeStore) nextID() string {
	s.seq++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", s.seq)
}

func (s *fakeStore) EnsureDefaultOrg(_ context.Context, _, _ string) (string, error) {
	return s.orgID, nil
}

func (s *fakeStore) GetUserByEmail(_ context.Context, orgID, email string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.OrgID == orgID && strings.EqualFold(u.Email, email) {
			cp := *u
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (s *fakeStore) GetUserByID(_ context.Context, userID string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *u
	return &cp, nil
}

func (s *fakeStore) CreateUserWithOTP(_ context.Context, user *User, otp *OTPCode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.users {
		if existing.OrgID == user.OrgID && strings.EqualFold(existing.Email, user.Email) {
			return ErrNotFound
		}
	}
	user.ID = s.nextID()
	cpU := *user
	s.users[user.ID] = &cpU
	otp.ID = s.nextID()
	otp.UserID = user.ID
	cpO := *otp
	s.otps = append(s.otps, &cpO)
	return nil
}

func (s *fakeStore) GetNewestActiveOTP(_ context.Context, userID, purpose string) (*OTPCode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.otps) - 1; i >= 0; i-- {
		o := s.otps[i]
		if o.UserID == userID && o.Purpose == purpose && o.UsedAt == nil && o.InvalidatedAt == nil {
			cp := *o
			return &cp, nil
		}
	}
	return nil, ErrInvalidOTP
}

func (s *fakeStore) GetLatestOTPCreatedAt(_ context.Context, userID, purpose string) (*time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.otps) - 1; i >= 0; i-- {
		o := s.otps[i]
		if o.UserID == userID && o.Purpose == purpose {
			t := o.CreatedAt
			return &t, nil
		}
	}
	return nil, nil
}

func (s *fakeStore) ReplaceActiveOTP(_ context.Context, otp *OTPCode, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.otps {
		if o.UserID == otp.UserID && o.Purpose == otp.Purpose && o.UsedAt == nil && o.InvalidatedAt == nil {
			t := now
			o.InvalidatedAt = &t
		}
	}
	otp.ID = s.nextID()
	cp := *otp
	s.otps = append(s.otps, &cp)
	return nil
}

func (s *fakeStore) RecordFailedOTPAttempt(_ context.Context, otpID string, maxAttempts int, now time.Time) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.otps {
		if o.ID == otpID {
			o.Attempts++
			if o.Attempts >= maxAttempts {
				t := now
				o.InvalidatedAt = &t
				return o.Attempts, true, nil
			}
			return o.Attempts, false, nil
		}
	}
	return 0, false, ErrInvalidOTP
}

func (s *fakeStore) ConsumeOTPAndActivateUser(_ context.Context, otpID, userID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.otps {
		if o.ID == otpID {
			if o.UsedAt != nil || o.InvalidatedAt != nil {
				return ErrInvalidOTP
			}
			t := now
			o.UsedAt = &t
		}
	}
	u := s.users[userID]
	t := now
	u.Status = UserStatusActive
	u.EmailVerifiedAt = &t
	return nil
}

func (s *fakeStore) RecordFailedLogin(_ context.Context, userID string, threshold int, window, lockDuration time.Duration, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[userID]
	if u.FailedWindowStart == nil || now.Sub(*u.FailedWindowStart) > window {
		t := now
		u.FailedWindowStart = &t
		u.FailedLoginCount = 1
	} else {
		u.FailedLoginCount++
	}
	if u.FailedLoginCount >= threshold {
		lu := now.Add(lockDuration)
		u.LockedUntil = &lu
		return true, nil
	}
	return false, nil
}

func (s *fakeStore) ResetLoginFailures(_ context.Context, userID string, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[userID]
	u.FailedLoginCount = 0
	u.FailedWindowStart = nil
	u.LockedUntil = nil
	return nil
}

func (s *fakeStore) CreateRefreshToken(_ context.Context, rt *RefreshToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt.ID = s.nextID()
	cp := *rt
	s.tokens[rt.ID] = &cp
	return nil
}

func (s *fakeStore) GetRefreshTokenByHash(_ context.Context, tokenHash string) (*RefreshToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rt := range s.tokens {
		if rt.TokenHash == tokenHash {
			cp := *rt
			return &cp, nil
		}
	}
	return nil, ErrInvalidToken
}

func (s *fakeStore) RotateRefreshToken(_ context.Context, oldID string, next *RefreshToken, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.tokens[oldID]
	if !ok || old.RevokedAt != nil {
		return ErrTokenReuse
	}
	next.ID = s.nextID()
	cp := *next
	s.tokens[next.ID] = &cp
	t := now
	old.RevokedAt = &t
	old.ReplacedBy = &next.ID
	return nil
}

func (s *fakeStore) RevokeRefreshToken(_ context.Context, tokenID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt, ok := s.tokens[tokenID]; ok && rt.RevokedAt == nil {
		t := now
		rt.RevokedAt = &t
	}
	return nil
}

func (s *fakeStore) RevokeRefreshFamily(_ context.Context, familyID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := now
	for _, rt := range s.tokens {
		if rt.FamilyID == familyID && rt.RevokedAt == nil {
			rt.RevokedAt = &t
		}
	}
	return nil
}

func (s *fakeStore) HasAdminOrOwner(_ context.Context, _ string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasAdmin, nil
}

func (s *fakeStore) CreateInitialAdmin(_ context.Context, orgID, email, fullName, passwordHash string, now time.Time) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasAdmin {
		return nil, nil
	}
	u := &User{
		ID:                 s.nextID(),
		OrgID:              orgID,
		Email:              strings.ToLower(email),
		FullName:           fullName,
		PasswordHash:       passwordHash,
		Status:             UserStatusActive,
		EmailVerifiedAt:    &now,
		MustChangePassword: true,
		CreatedAt:          now,
	}
	s.users[u.ID] = u
	s.hasAdmin = true
	return u, nil
}

func (s *fakeStore) ChangePasswordAndRevokeOtherSessions(_ context.Context, userID, passwordHash, keepTokenHash string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return ErrNotFound
	}
	u.PasswordHash = passwordHash
	u.MustChangePassword = false
	t := now
	for _, rt := range s.tokens {
		if rt.UserID == userID && rt.RevokedAt == nil && (keepTokenHash == "" || rt.TokenHash != keepTokenHash) {
			rt.RevokedAt = &t
		}
	}
	return nil
}

func (s *fakeStore) ConsumeOTPAndResetPassword(_ context.Context, otpID, userID, passwordHash string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.otps {
		if o.ID == otpID {
			if o.UsedAt != nil || o.InvalidatedAt != nil {
				return ErrInvalidOTP
			}
			t := now
			o.UsedAt = &t
		}
	}
	u := s.users[userID]
	u.PasswordHash = passwordHash
	u.FailedLoginCount = 0
	u.FailedWindowStart = nil
	u.LockedUntil = nil
	t := now
	for _, rt := range s.tokens {
		if rt.UserID == userID && rt.RevokedAt == nil {
			rt.RevokedAt = &t
		}
	}
	return nil
}

func testCfg() *config.Config {
	return &config.Config{
		Env:             "test",
		JWTSecret:       "unit-test-secret-that-is-over-32-characters",
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 7 * 24 * time.Hour,
		DefaultOrgName:  "Simbatech Trading PLC",
		DefaultTimezone: "Africa/Addis_Ababa",
	}
}

var sixDigitRe = regexp.MustCompile(`\b(\d{6})\b`)

func mustExtractCode(t *testing.T, fm *mailer.FakeMailer) string {
	t.Helper()
	msg, ok := fm.Last()
	if !ok {
		t.Fatal("expected email to be sent")
	}
	m := sixDigitRe.FindStringSubmatch(msg.TextBody)
	if len(m) < 2 {
		t.Fatalf("missing 6-digit OTP in %q", msg.TextBody)
	}
	return m[1]
}

func seedUserWithOTP(t *testing.T, svc *Service, store *fakeStore, email, fullName, password string) string {
	t.Helper()
	if msg := ValidatePassword(password); msg != "" {
		t.Fatalf("seedUserWithOTP invalid password: %s", msg)
	}
	pwHash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	code, err := GenerateOTPCode()
	if err != nil {
		t.Fatal(err)
	}
	now := svc.nowFn().UTC()
	u := &User{
		OrgID:        store.orgID,
		Email:        NormalizeEmail(email),
		FullName:     fullName,
		PasswordHash: pwHash,
		Status:       UserStatusInvited,
	}
	otp := &OTPCode{
		OrgID:     store.orgID,
		Purpose:   PurposeVerifyEmail,
		CodeHash:  HashSecret(code),
		ExpiresAt: now.Add(verifyOTPTTL),
		CreatedAt: now,
	}
	if err := store.CreateUserWithOTP(context.Background(), u, otp); err != nil {
		t.Fatal(err)
	}
	return code
}

func TestPasswordPolicyTableDriven(t *testing.T) {
	tests := []struct {
		name     string
		password string
		wantErr  bool
	}{
		{"too short", "Short123", true},
		{"too long over 72 bytes", strings.Repeat("a1", 37), true},
		{"common password", "Password123", true},
		{"simbatech common", "Simbatech123", true},
		{"letters only", "OnlyLettersHere", true},
		{"digits only", "123456789012", true},
		{"valid strong password", "WmpIntern#2026", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg := ValidatePassword(tc.password)
			if tc.wantErr && msg == "" {
				t.Fatalf("expected validation error for %q", tc.password)
			}
			if !tc.wantErr && msg != "" {
				t.Fatalf("expected valid password, got %s", msg)
			}
		})
	}
}

func TestRegisterDisabledRequiresInvitationAndLoginBeforeVerify(t *testing.T) {
	store := newFakeStore()
	fm := &mailer.FakeMailer{}
	aud := &fakeAudit{}
	svc := NewService(store, fm, aud, testCfg())
	ctx := context.Background()

	if _, err := svc.Register(ctx, RegisterInput{
		Email:    "hana@simbatech.et",
		FullName: "Hana Bekele",
		Password: "StrongPassword#9",
	}, RequestMeta{IP: "127.0.0.1"}); err != ErrInvitationRequired {
		t.Fatalf("expected ErrInvitationRequired, got %v", err)
	}

	// Unverified (INVITED) user still receives identical ErrInvalidCredentials before OTP verification.
	_ = seedUserWithOTP(t, svc, store, "hana@simbatech.et", "Hana Bekele", "StrongPassword#9")
	_, err := svc.Login(ctx, LoginInput{Email: "hana@simbatech.et", Password: "StrongPassword#9"}, RequestMeta{})
	if err != ErrInvalidCredentials {
		t.Fatalf("expected ErrInvalidCredentials before verify, got %v", err)
	}
}

func TestOTPVerifyWrongExpiredReusedMaxAttemptsAndResendCooldown(t *testing.T) {
	store := newFakeStore()
	fm := &mailer.FakeMailer{}
	aud := &fakeAudit{}
	svc := NewService(store, fm, aud, testCfg())
	ctx := context.Background()

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })

	firstCode := seedUserWithOTP(t, svc, store, "otp@simbatech.et", "OTP Tester", "StrongPassword#9")

	// 1. Resend within 60s fails with cooldown
	now = now.Add(30 * time.Second)
	if _, err := svc.ResendOTP(ctx, ResendOTPInput{Email: "otp@simbatech.et"}, RequestMeta{}); err != ErrRateLimited {
		t.Fatalf("expected ErrRateLimited within 60s, got %v", err)
	}

	// 2. Resend after 60s invalidates older code (trying firstCode counts as wrong attempt 1 on secondCode)
	now = now.Add(35 * time.Second)
	if _, err := svc.ResendOTP(ctx, ResendOTPInput{Email: "otp@simbatech.et"}, RequestMeta{}); err != nil {
		t.Fatalf("resend failed: %v", err)
	}
	secondCode := mustExtractCode(t, fm)
	if _, err := svc.VerifyOTP(ctx, VerifyOTPInput{Email: "otp@simbatech.et", Code: firstCode}, RequestMeta{}); err != ErrInvalidOTP {
		t.Fatalf("expected older OTP to be invalidated, got %v", err)
	}

	// 3. Remaining 4 wrong attempts (5 total) kills the newest code
	for i := 2; i <= 4; i++ {
		if _, err := svc.VerifyOTP(ctx, VerifyOTPInput{Email: "otp@simbatech.et", Code: "000000"}, RequestMeta{}); err != ErrInvalidOTP {
			t.Fatalf("attempt %d: expected ErrInvalidOTP, got %v", i, err)
		}
	}
	if _, err := svc.VerifyOTP(ctx, VerifyOTPInput{Email: "otp@simbatech.et", Code: "000000"}, RequestMeta{}); err != ErrOTPMaxAttempts {
		t.Fatalf("5th attempt: expected ErrOTPMaxAttempts, got %v", err)
	}
	// Even the real secondCode is now dead
	if _, err := svc.VerifyOTP(ctx, VerifyOTPInput{Email: "otp@simbatech.et", Code: secondCode}, RequestMeta{}); err != ErrInvalidOTP {
		t.Fatalf("expected killed OTP to fail, got %v", err)
	}

	// 4. Resend again, let it expire past 10 minutes
	now = now.Add(65 * time.Second)
	if _, err := svc.ResendOTP(ctx, ResendOTPInput{Email: "otp@simbatech.et"}, RequestMeta{}); err != nil {
		t.Fatal(err)
	}
	thirdCode := mustExtractCode(t, fm)
	now = now.Add(11 * time.Minute)
	if _, err := svc.VerifyOTP(ctx, VerifyOTPInput{Email: "otp@simbatech.et", Code: thirdCode}, RequestMeta{}); err != ErrOTPExpired {
		t.Fatalf("expected ErrOTPExpired, got %v", err)
	}

	// 5. Resend fresh code, verify successfully, then reuse fails
	if _, err := svc.ResendOTP(ctx, ResendOTPInput{Email: "otp@simbatech.et"}, RequestMeta{}); err != nil {
		t.Fatal(err)
	}
	fourthCode := mustExtractCode(t, fm)
	if _, err := svc.VerifyOTP(ctx, VerifyOTPInput{Email: "otp@simbatech.et", Code: fourthCode}, RequestMeta{}); err != nil {
		t.Fatalf("expected valid OTP to verify, got %v", err)
	}
	if _, err := svc.VerifyOTP(ctx, VerifyOTPInput{Email: "otp@simbatech.et", Code: fourthCode}, RequestMeta{}); err != ErrInvalidOTP {
		t.Fatalf("expected reused OTP to fail, got %v", err)
	}
}

func TestLockoutRotationReuseLogoutAndResetPassword(t *testing.T) {
	store := newFakeStore()
	fm := &mailer.FakeMailer{}
	aud := &fakeAudit{}
	svc := NewService(store, fm, aud, testCfg())
	ctx := context.Background()

	now := time.Date(2026, 12, 4, 11, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })

	code := seedUserWithOTP(t, svc, store, "bob@simbatech.et", "Bob", "StrongPassword#9")
	_, _ = svc.VerifyOTP(ctx, VerifyOTPInput{Email: "bob@simbatech.et", Code: code}, RequestMeta{})

	// 5 failed logins lock account for 15 minutes
	for i := 1; i <= 4; i++ {
		if _, err := svc.Login(ctx, LoginInput{Email: "bob@simbatech.et", Password: "WrongPassword#9"}, RequestMeta{}); err != ErrInvalidCredentials {
			t.Fatalf("attempt %d: expected ErrInvalidCredentials, got %v", i, err)
		}
	}
	if _, err := svc.Login(ctx, LoginInput{Email: "bob@simbatech.et", Password: "WrongPassword#9"}, RequestMeta{}); err != ErrAccountLocked {
		t.Fatalf("5th failure: expected ErrAccountLocked, got %v", err)
	}
	if !aud.hasAction("auth.account_locked") {
		t.Fatal("expected auth.account_locked in audit log")
	}

	// Even correct password fails during lockout
	if _, err := svc.Login(ctx, LoginInput{Email: "bob@simbatech.et", Password: "StrongPassword#9"}, RequestMeta{}); err != ErrAccountLocked {
		t.Fatalf("expected ErrAccountLocked during lock window, got %v", err)
	}

	// Advance past 15 minutes -> login succeeds
	now = now.Add(16 * time.Minute)
	tok1, err := svc.Login(ctx, LoginInput{Email: "bob@simbatech.et", Password: "StrongPassword#9"}, RequestMeta{})
	if err != nil {
		t.Fatalf("login after lockout expiry failed: %v", err)
	}

	// Refresh rotation + reuse detection
	tok2, err := svc.Refresh(ctx, tok1.RefreshToken, RequestMeta{})
	if err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	if _, err := svc.Refresh(ctx, tok1.RefreshToken, RequestMeta{}); err != ErrTokenReuse {
		t.Fatalf("expected ErrTokenReuse on old token, got %v", err)
	}
	if _, err := svc.Refresh(ctx, tok2.RefreshToken, RequestMeta{}); err != ErrTokenReuse {
		t.Fatalf("expected entire family to be revoked after reuse, got %v", err)
	}

	// Login again and test Logout revokes
	tok3, err := svc.Login(ctx, LoginInput{Email: "bob@simbatech.et", Password: "StrongPassword#9"}, RequestMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Logout(ctx, tok3.RefreshToken, RequestMeta{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(ctx, tok3.RefreshToken, RequestMeta{}); err != ErrTokenReuse {
		t.Fatalf("expected revoked token after logout to fail, got %v", err)
	}

	// Forgot + Reset Password (30-min OTP)
	if _, err := svc.ForgotPassword(ctx, ForgotPasswordInput{Email: "bob@simbatech.et"}, RequestMeta{}); err != nil {
		t.Fatal(err)
	}
	resetCode := mustExtractCode(t, fm)
	if _, err := svc.ResetPassword(ctx, ResetPasswordInput{
		Email:       "bob@simbatech.et",
		Code:        resetCode,
		NewPassword: "BrandNewPassword#9",
	}, RequestMeta{}); err != nil {
		t.Fatalf("reset password failed: %v", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: "bob@simbatech.et", Password: "BrandNewPassword#9"}, RequestMeta{}); err != nil {
		t.Fatalf("login with new password failed: %v", err)
	}
}

func TestJWTValidationExpiredAndTampered(t *testing.T) {
	cfg := testCfg()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	tok, err := SignAccessToken(cfg.JWTSecret, "user-1", "org-1", now, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := VerifyAccessToken(cfg.JWTSecret, tok, func() time.Time { return now.Add(5 * time.Minute) }); err != nil {
		t.Fatalf("expected valid token at +5m, got %v", err)
	}
	if _, err := VerifyAccessToken(cfg.JWTSecret, tok, func() time.Time { return now.Add(16 * time.Minute) }); err != ErrTokenExpired {
		t.Fatalf("expected ErrTokenExpired at +16m, got %v", err)
	}
	tampered := tok[:len(tok)-4] + "XXXX"
	if _, err := VerifyAccessToken(cfg.JWTSecret, tampered, func() time.Time { return now }); err != ErrInvalidToken {
		t.Fatalf("expected ErrInvalidToken for tampered JWT, got %v", err)
	}
}

func TestInitialAdminBootstrapAndForcedPasswordChange(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	aud := &fakeAudit{}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	// Missing env vars when no admin exists -> fails fast
	badCfg := testCfg()
	badSvc := NewService(st, &mailer.FakeMailer{}, aud, badCfg)
	if err := badSvc.EnsureInitialAdmin(ctx); err == nil {
		t.Fatal("expected EnsureInitialAdmin to fail when env vars missing and no admin exists")
	}

	// First boot creates admin with mustChangePassword = true
	cfg := testCfg()
	cfg.AdminEmail = "admin@simbatech.et"
	cfg.AdminInitialPassword = "TempPassword!99"
	cfg.AdminName = "Initial Admin"
	svc := NewService(st, &mailer.FakeMailer{}, aud, cfg)
	svc.SetClock(func() time.Time { return now })
	if err := svc.EnsureInitialAdmin(ctx); err != nil {
		t.Fatalf("first EnsureInitialAdmin failed: %v", err)
	}
	if len(st.users) != 1 {
		t.Fatalf("expected 1 admin user, got %d", len(st.users))
	}

	// Second boot does not duplicate
	if err := svc.EnsureInitialAdmin(ctx); err != nil {
		t.Fatalf("second EnsureInitialAdmin failed: %v", err)
	}
	if len(st.users) != 1 {
		t.Fatalf("expected idempotent admin seed (1 user), got %d", len(st.users))
	}

	// Login includes mustChangePassword=true
	loginRes, err := svc.Login(ctx, LoginInput{Email: "admin@simbatech.et", Password: "TempPassword!99"}, RequestMeta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatalf("admin login failed: %v", err)
	}
	if loginRes.User == nil || !loginRes.User.MustChangePassword {
		t.Fatalf("expected loginRes.User.MustChangePassword=true, got %+v", loginRes.User)
	}

	// Create a second refresh session so we can verify other tokens get revoked on change-password
	loginRes2, err := svc.Login(ctx, LoginInput{Email: "admin@simbatech.et", Password: "TempPassword!99"}, RequestMeta{IP: "127.0.0.2"})
	if err != nil {
		t.Fatalf("second admin login failed: %v", err)
	}

	// Blocked-endpoint behavior while mustChangePassword is true
	h := NewHandler(svc, cfg, nil)
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/me", h.RequireAuth(http.HandlerFunc(h.Me)))
	mux.Handle("POST /api/v1/auth/change-password", h.RequireAuth(http.HandlerFunc(h.ChangePassword)))
	mux.Handle("POST /api/v1/auth/refresh", http.HandlerFunc(h.Refresh))
	mux.Handle("POST /api/v1/auth/logout", http.HandlerFunc(h.Logout))
	mux.Handle("GET /api/v1/projects", h.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	reqBlocked := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	reqBlocked.Header.Set("Authorization", "Bearer "+loginRes.AccessToken)
	rrBlocked := httptest.NewRecorder()
	mux.ServeHTTP(rrBlocked, reqBlocked)
	if rrBlocked.Code != http.StatusForbidden || !strings.Contains(rrBlocked.Body.String(), "PASSWORD_CHANGE_REQUIRED") {
		t.Fatalf("expected 403 PASSWORD_CHANGE_REQUIRED, got %d %s", rrBlocked.Code, rrBlocked.Body.String())
	}

	reqMe := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqMe.Header.Set("Authorization", "Bearer "+loginRes.AccessToken)
	rrMe := httptest.NewRecorder()
	mux.ServeHTTP(rrMe, reqMe)
	if rrMe.Code != http.StatusOK || !strings.Contains(rrMe.Body.String(), `"mustChangePassword":true`) {
		t.Fatalf("expected /me 200 with mustChangePassword=true, got %d %s", rrMe.Code, rrMe.Body.String())
	}

	reqRefresh := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
	reqRefresh.AddCookie(&http.Cookie{Name: RefreshCookieName, Value: loginRes2.RefreshToken})
	rrRefresh := httptest.NewRecorder()
	mux.ServeHTTP(rrRefresh, reqRefresh)
	if rrRefresh.Code != http.StatusForbidden || !strings.Contains(rrRefresh.Body.String(), "PASSWORD_CHANGE_REQUIRED") {
		t.Fatalf("expected refresh 403 PASSWORD_CHANGE_REQUIRED, got %d %s", rrRefresh.Code, rrRefresh.Body.String())
	}

	// Change password clears flag and revokes other refresh sessions
	body := strings.NewReader(`{"currentPassword":"TempPassword!99","newPassword":"NewStrongPass!42","confirmPassword":"NewStrongPass!42"}`)
	reqChange := httptest.NewRequest(http.MethodPost, "/api/v1/auth/change-password", body)
	reqChange.Header.Set("Authorization", "Bearer "+loginRes.AccessToken)
	reqChange.Header.Set("Content-Type", "application/json")
	reqChange.AddCookie(&http.Cookie{Name: RefreshCookieName, Value: loginRes.RefreshToken})
	rrChange := httptest.NewRecorder()
	mux.ServeHTTP(rrChange, reqChange)
	if rrChange.Code != http.StatusOK {
		t.Fatalf("expected change-password 200, got %d %s", rrChange.Code, rrChange.Body.String())
	}
	if !aud.hasAction("auth.password_changed") {
		t.Fatal("expected auth.password_changed audit entry")
	}

	// Previously blocked route now succeeds
	reqAllowed := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	reqAllowed.Header.Set("Authorization", "Bearer "+loginRes.AccessToken)
	rrAllowed := httptest.NewRecorder()
	mux.ServeHTTP(rrAllowed, reqAllowed)
	if rrAllowed.Code != http.StatusOK {
		t.Fatalf("expected /projects 200 after password change, got %d %s", rrAllowed.Code, rrAllowed.Body.String())
	}

	// Other session's refresh token was revoked; current session's refresh token still works
	if _, err := svc.Refresh(ctx, loginRes2.RefreshToken, RequestMeta{}); err == nil {
		t.Fatal("expected other session refresh token to be revoked after password change")
	}
	if _, err := svc.Refresh(ctx, loginRes.RefreshToken, RequestMeta{}); err != nil {
		t.Fatalf("expected current session refresh token to remain valid, got %v", err)
	}
}
