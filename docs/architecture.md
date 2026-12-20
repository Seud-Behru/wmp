# WMP Architecture

## 1. Architectural Style & Layering

WMP is a Go `net/http` modular monolith backed by PostgreSQL 18 (`pgx/v5`, handwritten SQL, `golang-migrate`).
Every domain module follows strict layering:

1. **Handler (`HTTP`)**: parses JSON/multipart payloads, extracts `Principal` (`org_id`, `user_id`) solely from the verified JWT middleware, checks RBAC permission, and maps errors to SRS 8.1 `ProblemDetail` (`{"code","status","title"}`).
2. **Service (`Business Rules`)**: pure Go logic with injectable clock (`nowFn`), transactional orchestration, audit recording, and event notification hooks — 100% testable without HTTP.
3. **Store (`SQL`)**: PostgreSQL queries using parameterized placeholders only (`$1`, `$2`, ...), database-level foreign keys / `CHECK` / `UNIQUE` constraints, and single-transaction multi-step writes.

## 2. System & Data-Flow Diagram

```mermaid
flowchart TB
  Client["Web / Mobile / PowerShell Client"]
  Caddy["Caddy Reverse Proxy (TLS 1.2+, HSTS)"]

  subgraph API["cmd/api (HTTP Server + Middleware)"]
    MW["RequestID -> Recover -> StructuredLogger -> BodyLimit -> SecurityHeaders -> CORS -> RateLimiter"]
    Handlers["Module Handlers (Auth, RBAC, Org, Projects, Tasks, WorkLogs, Penalties, Audit, Collaboration, Dashboards, Notifications, Telegram, Imports)"]
    Services["Domain Services (Business Rules + Audit Recorder)"]
    Stores["pgxpool Stores (Parameterized SQL)"]
    MW --> Handlers --> Services --> Stores
  end

  subgraph Worker["cmd/worker (or embedded WORKER_MODE=embedded)"]
    OutboxPoller["Outbox Worker (FOR UPDATE SKIP LOCKED + Backoff)"]
    PenaltyJob["Nightly Penalty Scheduler + Daily Digest"]
  end

  PG[("PostgreSQL 18 (org_id isolated, audit_log append-only)")]
  Mail["Mailer Interface (SMTP/Mailpit or Brevo HTTPS)"]
  Telegram["Telegram Bot API (private chats)"]

  Client --> Caddy --> MW
  Stores --> PG
  Services -->|Transactional Outbox| PG
  Worker --> PG
  OutboxPoller --> Mail
  OutboxPoller --> Telegram
  Services -->|OTP / Transactional Email| Mail
```

## 3. Modules & Binaries

### Binaries (`cmd/`)
- `cmd/api`: HTTP REST API server (`/api/v1/*`, `/health`, `/ready`, Swagger/OpenAPI when `SWAGGER_ENABLED=true`).
- `cmd/worker`: Dedicated background outbox email/notification dispatcher + nightly penalty & digest runner (`WORKER_MODE=external` in production).
- `cmd/seed`: Local RBAC & organization bootstrap CLI.
- `cmd/gen-tracker`: Generates sample `Intern_Training_Tracker.xlsx` matching SRS Section 11.1 for Cohort 1 import testing.

### Internal Packages (`internal/`)
| Package | Responsibility |
|---------|----------------|
| `internal/config` | Env & Docker secret (`*_FILE`) loading, fail-fast checks, production CORS/Swagger/cookie rules |
| `internal/helpers` | SRS 8.1 `ProblemDetail`, strict `DecodeJSON`, `BodyLimit`, `RateLimiter`, `SecurityHeaders`, `CORS`, `RequestID`, `StructuredLogger` |
| `internal/audit` | Append-only `audit_log` writer & department/org-scoped `GET /audit` search |
| `internal/auth` | Registration (`INVITED`), SHA-256 Email OTP (`crypto/rand`), login lockout, JWT (15m), rotating refresh cookie (7d + family reuse revocation), password reset |
| `internal/rbac` | 7 SRS roles, scoped `role_permissions` (`ORG|DEPARTMENT|TEAM|PROJECT|OWN`), deny-by-default `Can(...)`, `RequirePermission` middleware |
| `internal/aiguard` | **Prepared `FR-AI-03` interface**: enforces caller RBAC, `PRIVATE` project membership (`FR-RBAC-05`), and group-channel/confidential evaluation redaction (`BR-07`, `FR-EVL-12`) |
| `internal/org` | Departments tree, teams, groups, programs, member lifecycle, people directory, `LateJoinerHook` |
| `internal/projects` | Categories, unique project keys, visibility (`PRIVATE|TEAM|DEPARTMENT|COMPANY`), completion rules, milestones, `v_project_progress` view |
| `internal/tasks` | Concurrency-safe `KEY-seq`, up to 5 subtask levels, `task_assignees` resolution (`ONE|SELECTED|TEAM|GROUP|PROGRAM|ROLE|PROJECT`), late joiners, optimistic `version` locking, EAT overdue, checklists, `GET /me/tasks` |
| `internal/worklogs` | Composite FK `(task_id, user_id) -> task_assignees` (`BR-05`), 0.25h steps, 24h daily cap, backfill/edit windows, `work_periods` locking, missing-log query, time entries |
| `internal/penalties` | Configurable `penalty_policies`, exemptions, `score_adjustments` (`PROPOSED|APPLIED|WAIVED`), nightly scheduler, `FR-EVL-11` visibility masking |
| `internal/evaluations` | Tenant-scoped score reads/upserts, model limits and cap policies, evaluation-period transitions, persisted-score reports, and audit events |
| `internal/collaboration` | Task comments with `@mentions` and unified activity stream |
| `internal/dashboards` | Personal & project KPI read models (`v_personal_kpis`, `v_project_kpis`) |
| `internal/notifications` | Channel-agnostic (`in_app|email|telegram`) preferences, quiet hours, security override, transactional `outbox`, retry worker, daily digest |
| `internal/telegram` | Expiring one-time deep-link account linking, secret-header webhook handling, private-chat bot messaging, and audited link lifecycle |
| `internal/imports` | `.xlsx` parser (`excelize/v2`), zero-write dry run, single-tx commit, `is_estimated` tracking (`FR-EVL-14`), untouched-row rollback, reconciliation report |
| `internal/mailer` | `Mailer` interface with `SMTPMailer`, `BrevoMailer` (HTTPS), `AsyncMailer`, and `FakeMailer` |

## 4. Transactional Outbox & Notification Flow

```mermaid
sequenceDiagram
  participant S as Domain Service
  participant N as notifications.Service
  participant O as outbox table
  participant W as Outbox Worker
  participant M as Mailer (SMTP / Brevo)
  participant T as Telegram Bot API

  S->>N: EventHook (task assigned / @mention / due soon / overdue / penalty)
  N->>O: INSERT in-app notification + pending outbox row
  W->>O: Claim batch (FOR UPDATE SKIP LOCKED)
  W->>M: Dispatch email (if channel=email & outside quiet hours)
  W->>T: Dispatch Telegram message to linked private chat
  W->>O: Mark sent OR schedule exponential backoff retry
```

- Security notices (`is_security = true`) bypass quiet hours (`BR-12`).
- Telegram remains opt-in and disabled until a user links their private chat; webhook link tokens are hashed at rest and expire after 10 minutes.
- Evaluation / penalty notifications strictly omit numeric score totals and peer data (`BR-07`, `FR-EVL-12`).
