# ADR 0003: Email OTP Generation, Hashing, and Lifecycle

- **Status:** Accepted
- **Date:** 2026-12-04

## Context

Account registration verification (`POST /register`, `POST /verify-otp`, `POST /resend-otp`) and password reset (`POST /forgot-password`, `POST /reset-password`) use 6-digit email OTP codes alongside SRS `FR-AUTH-03` (invites) and `FR-AUTH-04` (password reset).

## Decision

1. Generate 6-digit numeric codes strictly with `crypto/rand.Int`.
2. Store only the SHA-256 hex digest (`code_hash`) in `otp_codes` and compare hashes using `crypto/subtle.ConstantTimeCompare`.
3. Enforce single-use (`used_at`), TTL (`10m` for `VERIFY_EMAIL`, `30m` for `RESET_PASSWORD`), a maximum of 5 wrong attempts before setting `invalidated_at`, and a 60-second resend cooldown.
4. Issuing a new OTP marks all prior unused OTPs for the same `(user_id, purpose)` with `invalidated_at` inside a transaction so only the newest code is active.
5. Dispatch SMTP messages asynchronously via `AsyncMailer` with retries so email latency or outages never block or leak errors to HTTP responses.

## Consequences

- A database read leak of `otp_codes` does not expose usable OTPs.
- Brute-forcing 6-digit OTPs is blocked by per-IP limits, per-email limits, and the 5-attempt invalidation threshold.
