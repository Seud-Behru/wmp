package auth

import (
	"log/slog"
	"net/http"
	"time"

	"wmp/internal/config"
	"wmp/internal/helpers"
)

// Handler translates HTTP requests into auth Service calls without embedding business rules.
type Handler struct {
	svc        *Service
	cfg        *config.Config
	logger     *slog.Logger
	authLimit  *helpers.RateLimiter
	otpIPLimit *helpers.RateLimiter
}

// NewHandler creates an auth HTTP handler with strict IP rate limiters on auth and OTP routes (NFR-SEC-05).
func NewHandler(svc *Service, cfg *config.Config, logger *slog.Logger) *Handler {
	return &Handler{
		svc:        svc,
		cfg:        cfg,
		logger:     logger,
		authLimit:  helpers.NewRateLimiter(20, time.Minute),
		otpIPLimit: helpers.NewRateLimiter(10, time.Minute),
	}
}

// AuthIPRateLimit enforces per-IP rate limiting on login, register, and refresh endpoints.
func (h *Handler) AuthIPRateLimit() func(http.Handler) http.Handler {
	return h.authLimit.Middleware("auth_ip")
}

// OTPIPRateLimit enforces stricter per-IP rate limiting on OTP verification and resend endpoints.
func (h *Handler) OTPIPRateLimit() func(http.Handler) http.Handler {
	return h.otpIPLimit.Middleware("otp_ip")
}

// Register godoc
// @Summary      Public registration disabled (invitation required)
// @Description  Self-registration is disabled; new users must join via an administrator or department head invitation.
// @Tags         Auth
// @Accept       json
// @Produce      json
// @Param        request  body      RegisterInput    false  "Unused"
// @Failure      403      {object}  helpers.ProblemDetail
// @Router       /auth/register [post]
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	helpers.WriteProblem(w, ErrInvitationRequired.HTTPStatus, ErrInvitationRequired.Code, ErrInvitationRequired.Title)
}

// VerifyOTP godoc
// @Summary      Verify email OTP
// @Description  Verifies the 6-digit OTP sent to the user's email and activates the account.
// @Tags         Auth
// @Accept       json
// @Produce      json
// @Param        request  body      VerifyOTPInput   true  "Email and 6-digit OTP code"
// @Success      200      {object}  MessageResponse
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Failure      429      {object}  helpers.ProblemDetail
// @Router       /auth/verify-otp [post]
func (h *Handler) VerifyOTP(w http.ResponseWriter, r *http.Request) {
	var in VerifyOTPInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.VerifyOTP(r.Context(), in, metaFromRequest(r))
	if err != nil {
		h.handleError(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ResendOTP godoc
// @Summary      Resend verification OTP
// @Description  Enforces a 60-second cooldown, invalidates older unused OTPs, and emails a fresh 6-digit OTP.
// @Tags         Auth
// @Accept       json
// @Produce      json
// @Param        request  body      ResendOTPInput   true  "Account email"
// @Success      202      {object}  MessageResponse
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Failure      429      {object}  helpers.ProblemDetail
// @Router       /auth/resend-otp [post]
func (h *Handler) ResendOTP(w http.ResponseWriter, r *http.Request) {
	var in ResendOTPInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.ResendOTP(r.Context(), in, metaFromRequest(r))
	if err != nil {
		h.handleError(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusAccepted, res)
}

// Login godoc
// @Summary      Sign in with email and password
// @Description  Authenticates an ACTIVE user, returns a 15-minute JWT access token, and sets a 7-day rotating refresh token in an httpOnly cookie.
// @Tags         Auth
// @Accept       json
// @Produce      json
// @Param        request  body      LoginInput          true  "Login credentials"
// @Success      200      {object}  AuthTokensResponse
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      401      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Failure      429      {object}  helpers.ProblemDetail
// @Router       /auth/login [post]
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var in LoginInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.Login(r.Context(), in, metaFromRequest(r))
	if err != nil {
		h.handleError(w, r, err)
		return
	}
	h.SetAuthCookies(w, res)
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// Refresh godoc
// @Summary      Rotate refresh token
// @Description  Rotates the httpOnly refresh token cookie, revokes the old token, and revokes the entire token family if reuse is detected.
// @Tags         Auth
// @Produce      json
// @Success      200  {object}  AuthTokensResponse
// @Failure      401  {object}  helpers.ProblemDetail
// @Failure      429  {object}  helpers.ProblemDetail
// @Router       /auth/refresh [post]
func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	var rawRefresh string
	if c, err := r.Cookie(RefreshCookieName); err == nil {
		rawRefresh = c.Value
	}
	res, err := h.svc.Refresh(r.Context(), rawRefresh, metaFromRequest(r))
	if err != nil {
		h.clearAuthCookies(w)
		h.handleError(w, r, err)
		return
	}
	h.SetAuthCookies(w, res)
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// Logout godoc
// @Summary      Sign out
// @Description  Revokes the current refresh token and clears authentication cookies.
// @Tags         Auth
// @Produce      json
// @Success      200  {object}  MessageResponse
// @Router       /auth/logout [post]
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	var rawRefresh string
	if c, err := r.Cookie(RefreshCookieName); err == nil {
		rawRefresh = c.Value
	}
	if err := h.svc.Logout(r.Context(), rawRefresh, metaFromRequest(r)); err != nil {
		h.handleError(w, r, err)
		return
	}
	h.clearAuthCookies(w)
	_ = helpers.WriteJSON(w, http.StatusOK, MessageResponse{Message: "Signed out."})
}

// Me godoc
// @Summary      Get current authenticated user
// @Description  Returns the profile of the caller identified by the verified JWT access token.
// @Tags         Auth
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  UserProfile
// @Failure      401  {object}  helpers.ProblemDetail
// @Router       /me [get]
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	p, ok := PrincipalFromContext(r.Context())
	if !ok {
		helpers.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	profile, err := h.svc.Me(r.Context(), p.UserID)
	if err != nil {
		h.handleError(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, profile)
}

// ForgotPassword godoc
// @Summary      Request password reset OTP
// @Description  Sends a 30-minute RESET_PASSWORD 6-digit OTP to the account email if eligible.
// @Tags         Auth
// @Accept       json
// @Produce      json
// @Param        request  body      ForgotPasswordInput  true  "Account email"
// @Success      202      {object}  MessageResponse
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Failure      429      {object}  helpers.ProblemDetail
// @Router       /auth/forgot-password [post]
func (h *Handler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var in ForgotPasswordInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.ForgotPassword(r.Context(), in, metaFromRequest(r))
	if err != nil {
		h.handleError(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusAccepted, res)
}

// ResetPassword godoc
// @Summary      Reset password using OTP
// @Description  Verifies the 30-minute RESET_PASSWORD OTP, updates the password hash, and revokes existing refresh sessions.
// @Tags         Auth
// @Accept       json
// @Produce      json
// @Param        request  body      ResetPasswordInput  true  "Email, OTP code, and new password"
// @Success      200      {object}  MessageResponse
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Failure      429      {object}  helpers.ProblemDetail
// @Router       /auth/reset-password [post]
func (h *Handler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var in ResetPasswordInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.ResetPassword(r.Context(), in, metaFromRequest(r))
	if err != nil {
		h.handleError(w, r, err)
		return
	}
	h.clearAuthCookies(w)
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ChangePassword godoc
// @Summary      Change authenticated user's password
// @Description  Verifies currentPassword, updates password, clears mustChangePassword, and revokes other refresh sessions.
// @Tags         Auth
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      ChangePasswordInput  true  "Current and new password"
// @Success      200      {object}  MessageResponse
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      401      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Failure      429      {object}  helpers.ProblemDetail
// @Router       /auth/change-password [post]
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	p, ok := PrincipalFromContext(r.Context())
	if !ok {
		helpers.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	var in ChangePasswordInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	var rawRefresh string
	if c, err := r.Cookie(RefreshCookieName); err == nil {
		rawRefresh = c.Value
	}
	res, err := h.svc.ChangePassword(r.Context(), p.OrgID, p.UserID, in, rawRefresh, metaFromRequest(r))
	if err != nil {
		h.handleError(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// SetAuthCookies writes the access and rotating refresh cookies using the server cookie policy.
func (h *Handler) SetAuthCookies(w http.ResponseWriter, res *AuthTokensResponse) {
	if res == nil {
		return
	}
	if res.RefreshToken != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     RefreshCookieName,
			Value:    res.RefreshToken,
			Path:     "/api/v1/auth",
			MaxAge:   int(h.cfg.RefreshTokenTTL.Seconds()),
			HttpOnly: true,
			Secure:   h.cfg.CookieSecure,
			SameSite: http.SameSiteLaxMode,
		})
	}
	if res.AccessToken != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     AccessCookieName,
			Value:    res.AccessToken,
			Path:     "/api",
			MaxAge:   int(h.cfg.AccessTokenTTL.Seconds()),
			HttpOnly: true,
			Secure:   h.cfg.CookieSecure,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func (h *Handler) clearAuthCookies(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     RefreshCookieName,
		Value:    "",
		Path:     "/api/v1/auth",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     AccessCookieName,
		Value:    "",
		Path:     "/api",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) handleError(w http.ResponseWriter, r *http.Request, err error) {
	if ae, ok := AsAppError(err); ok {
		helpers.WriteProblem(w, ae.HTTPStatus, ae.Code, ae.Title)
		return
	}
	if h.logger != nil {
		h.logger.Error("auth_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func writeAppError(w http.ResponseWriter, err error) {
	if ae, ok := AsAppError(err); ok {
		helpers.WriteProblem(w, ae.HTTPStatus, ae.Code, ae.Title)
		return
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func metaFromRequest(r *http.Request) RequestMeta {
	return RequestMeta{
		IP:        helpers.ClientIP(r),
		UserAgent: r.UserAgent(),
		RequestID: helpers.RequestIDFromContext(r.Context()),
		Channel:   "web",
	}
}
