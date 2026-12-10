# WMP Architecture

## Overview

Modular monolith in Go (`net/http`) with PostgreSQL 18. Layers: **handler → service → store**. All `org_id` / `user_id` values come from the JWT, never from client body/path for authorization.

```mermaid
flowchart TB
  Client[Web / Mobile Client]
  Caddy[Caddy TLS reverse proxy]
  API[cmd/api]
  Worker[cmd/worker]
  PG[(PostgreSQL 18)]
  SMTP[SMTP / Mailpit]

  Client --> Caddy --> API
  API --> PG
  Worker --> PG
  Worker --> SMTP
  API -. embedded worker .-> SMTP
```

## Packages

| Package | Responsibility |
|---------|----------------|
| `internal/auth` | Register, OTP, login, refresh rotation, password reset |
| `internal/rbac` | 7 SRS roles, permission checks, middleware |
| `internal/org` | Departments, teams, groups, programs, users |
| `internal/projects` | Projects, members, milestones, progress views |
| `internal/tasks` | Tasks, assignees, checklists, hierarchy, late joiners |
| `internal/penalties` | Policies, late penalties, nightly scheduler |
| `internal/worklogs` | Work logs, time entries, periods |
| `internal/collaboration` | Task comments & activity |
| `internal/dashboards` | Personal & project KPIs |
| `internal/notifications` | In-app + email outbox, prefs, quiet hours |
| `internal/imports` | Cohort Excel dry-run / commit / rollback |
| `internal/audit` | Append-only audit log + scoped search |
| `internal/mailer` | SMTP + async + fake |
| `internal/helpers` | ProblemDetail, CORS, security headers, rate limit, body limit |

## Outbox / notification flow

```mermaid
sequenceDiagram
  participant S as Domain Service
  participant N as notifications.Service
  participant O as outbox table
  participant W as Worker
  participant M as SMTP

  S->>N: EventBridge.Notify(...)
  N->>O: INSERT pending row
  W->>O: claim batch (FOR UPDATE SKIP LOCKED)
  W->>M: send email (if channel=email)
  W->>O: mark sent / retry with backoff
```

- Security-sensitive notifications (`is_security`) ignore quiet hours.
- Evaluation / penalty emails strip raw score totals and peer details (`BR-07`, `FR-EVL-12`).
- Daily digests run at configurable `org_settings.digest_hour_eat` (default 08:00 Africa/Addis_Ababa).

## Production topology

- **api**: HTTP API only (`WORKER_MODE=external`)
- **worker**: outbox processor + penalty nightly scheduler
- **db**: Postgres 18, private network, no published host port
- **caddy**: TLS 1.2+, HSTS, forwards `X-Forwarded-*`

See `docker-compose.prod.yml`, `Dockerfile`, and `docs/runbook.md`.
