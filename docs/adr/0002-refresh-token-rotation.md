# ADR 0002: Refresh Token Rotation with Family Reuse Detection

- **Status:** Accepted
- **Date:** 2026-12-04

## Context

`FR-AUTH-06` requires short-lived access tokens (15 minutes) paired with rotating 7-day refresh tokens in `httpOnly`, `Secure`, `SameSite` cookies. If a refresh token is stolen and replayed, a simple single-token check is insufficient to contain compromise.

## Decision

Store SHA-256 hashes of opaque 256-bit refresh tokens in `refresh_tokens` with a shared `family_id` per sign-in session and a `replaced_by` pointer:
1. On `POST /api/v1/auth/refresh`, a valid token creates a successor token in the same `family_id`, sets `revoked_at` and `replaced_by` on the old row inside a single PostgreSQL transaction, and sends the new `httpOnly` cookie.
2. If any token with `revoked_at IS NOT NULL` or `replaced_by IS NOT NULL` is presented again, all active tokens in that `family_id` are immediately revoked and `auth.refresh_reuse_detected` is written to `audit_log`.

## Consequences

- Compromised refresh tokens are detected on reuse and force re-authentication for that session family.
- Raw refresh tokens never exist in PostgreSQL (`token_hash` only).
