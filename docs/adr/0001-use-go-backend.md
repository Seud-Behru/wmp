# ADR 0001: Use Go for the WMP Back End

- **Status:** Accepted (approved by product owner)
- **Date:** 2026-12-04

## Context

`Software Requirements Specification.docx` (SRS-WMP-001 v0.2) contains a conflict: the document metadata table lists `Technology: Go (server), PostgreSQL (database)`, while Sections `2.2`, `2.5`, `2.6`, `5 (NFR-MNT-01)`, and `6.1` fix `Node.js` and `TypeScript`. The project starter repository in `wmp/` was initialized in Go 1.27 with `pgx/v5` and `net/http`.

## Decision

We will build the WMP back end in **Go 1.27** using the standard library `net/http` (`ServeMux` with method patterns), `pgx/v5` (`pgxpool`) with handwritten parameterized SQL, `golang-migrate` for versioned SQL up/down migrations, `bcrypt` (cost >= 12) for passwords, `golang-jwt/jwt/v5` for access tokens, and `swaggo` for OpenAPI/Swagger documentation.

All other SRS architectural and business constraints remain binding:
- Modular monolith layered as `handler -> service -> store`
- PostgreSQL 18 as the single primary database (`org_id` isolation, DB constraints)
- REST JSON API under `/api/v1` with SRS Section 8.1 error envelopes
- Deny-by-default server-side RBAC and append-only `audit_log`

## Consequences

- Single static binary deployment with low memory footprint and strong concurrency via goroutines.
- Standard-library `net/http` routing avoids framework lock-in while keeping handlers small and testable.
- `swaggo` annotations keep OpenAPI/Swagger documentation generated directly from Go handler code (`NFR-MNT-03`).
