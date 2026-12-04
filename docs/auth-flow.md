# Auth & Email OTP Route Flowchart

```text
POST /api/v1/auth/register
  │  (validates email + 10-72 byte password, creates INVITED user if new, 10m VERIFY_EMAIL OTP)
  ▼  201 neutral message (never reveals duplicate email)
Mailpit / SMTP delivers 6-digit OTP
  │
  ├──► POST /api/v1/auth/resend-otp (60s cooldown, invalidates older OTPs) ──► 202 neutral
  │
  ▼
POST /api/v1/auth/verify-otp (email + 6-digit code, max 5 wrong tries)
  │  sets users.status = 'ACTIVE', email_verified_at = now()
  ▼  200 OK
POST /api/v1/auth/login (ACTIVE users only, 5 failures in 15m -> 15m lock)
  │  returns 15m JWT accessToken + sets 7d httpOnly refresh cookie
  ├──► GET /api/v1/me (Bearer JWT or access cookie) ──► 200 UserProfile
  ├──► POST /api/v1/auth/refresh (rotates cookie; reuse revokes family) ──► 200 new tokens
  └──► POST /api/v1/auth/logout (revokes refresh token & clears cookies) ──► 200 OK

Password Reset:
POST /api/v1/auth/forgot-password ──► 202 neutral (30m RESET_PASSWORD OTP)
  └──► POST /api/v1/auth/reset-password ──► updates bcrypt hash & revokes all sessions
```
