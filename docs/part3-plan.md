# WMP Part 3 Plan — Finish SRS Phase 1 & Production Delivery (Phase 0)

**Status:** Approved (`2026-12-09`)  
**Source of Truth:** `Software Requirements Specification.docx` (SRS-WMP-001 v0.2) — Sections `3.7`, `3.11`, `3.17`, `5`, `6`, `11`, `13`, `14`, and `docs/progress.md`.  
**Stack & Standards:** Go 1.27 (`net/http`), PostgreSQL 18, `pgx/v5` (handwritten SQL), `golang-migrate` (`.up.sql` & `.down.sql`), `handler -> service -> store`, SRS 8.1 `ProblemDetail`, `org_id`/`user_id` strictly from JWT, PowerShell commands for local Windows + Bash for Linux server/CI.

---

## 1. Existing Inventory (Part 1 + Part 2 Reuse)

- **Migrations `001`–`010` completed:**
  - `001`–`003`: `organizations`, `users`, `otp_codes`, `refresh_tokens`, `audit_log`
  - `004`: RBAC (`roles`, `permissions`, `role_permissions`, `user_roles` with 7 SRS roles)
  - `005`: Org units (`departments`, `teams`, `groups`, `programs`, `org_settings`)
  - `006`: Projects (`project_categories`, `projects`, `project_members`, `milestones`, `project_counters`, `v_project_progress`)
  - `007`: Tasks (`tasks`, `task_assignees` with `completed_at` in `008`, `task_checklists`, `task_history`, `v_task_progress`)
  - `008`: Penalties & SRS Evaluation Core (`penalty_policies`, `scoring_models`, `score_entries`, `score_adjustments`, `evaluation_visibility_policies`, `task_dependencies`, `task_extensions`, `user_absences`, `notifications`, `v_daily_totals`, `v_task_final_scores`, `v_daily_final_scores`)
  - `009`: Work logs (`work_logs`, `time_entries`, `work_periods`)
  - `010`: Collaboration & Dashboards (`task_comments`, `v_project_kpis`, `v_personal_kpis`)
- **Packages reused:** `config`, `audit` (append-only + scoped search), `mailer` (`Mailer`, `SMTPMailer`, `AsyncMailer`, `FakeMailer`), `helpers` (middleware, `ListParams`, `ProblemDetail`), `rbac`, `auth`, `org`, `projects`, `tasks`, `penalties`, `worklogs`, `collaboration`, `dashboards`.

---

## 2. Milestones M7–M10 Scope, Migrations & Routes

### M7. Notifications (`FR-NTF-01..07`, `BR-12`)
- **Migration `011_notifications_outbox.{up,down}.sql`:**
  - Extend existing `notifications` table (from `008`): add `event_type`, `channel` (`in_app` default), `is_security boolean NOT NULL DEFAULT false`, `metadata jsonb NOT NULL DEFAULT '{}'::jsonb`.
  - Create `notification_prefs` (`id`, `org_id`, `user_id`, `event_type`, `channel` `in_app | email | telegram`, `enabled`, `digest_frequency` `NONE | DAILY | WEEKLY`, `quiet_start`, `quiet_end`, `UNIQUE (org_id, user_id, event_type, channel)`). Security events (`AUTH_OTP`, `PASSWORD_RESET`, `ACCOUNT_LOCKED`) cannot be disabled.
  - Create `outbox` (`id`, `org_id`, `event_type`, `aggregate_type`, `aggregate_id`, `recipient_user_id`, `channel` `in_app | email | telegram`, `payload jsonb`, `dedupe_key`, `status` `PENDING | PROCESSING | SENT | FAILED | DEAD`, `attempts`, `max_attempts`, `next_attempt_at`, `last_error`, `locked_by`, `locked_at`, `sent_at`, `created_at`).
- **Module `internal/notifications`:**
  - Transactional enqueue API + channel-agnostic dispatcher (`in_app | email | telegram`, stubbing `telegram` cleanly for SRS Phase 2).
  - Background outbox worker (`cmd/worker` or `--worker` mode) with PostgreSQL `FOR UPDATE SKIP LOCKED` + advisory lock (`pg_try_advisory_lock`) so two instances never deliver the same row twice, exponential backoff retries, burst throttling / `dedupe_key` grouping, quiet hours deferrals, daily digest batching, and graceful shutdown.
  - Hook existing events cleanly via interfaces (no circular imports): task assigned (`tasks`), `@mention` (`collaboration`), due soon / overdue / penalty proposed (`penalties` — strictly free of confidential totals per `BR-07`/`FR-EVL-12`), and missing work log reminders (`worklogs` / nightly check).
- **Routes (`/api/v1`):**
  - `GET /me/notifications` (filter `unreadOnly`, paginated)
  - `PATCH /me/notifications/{id}/read`, `POST /me/notifications/read-all`
  - `GET /me/notification-prefs`, `PUT /me/notification-prefs`

### M8. Cohort 1 Excel Import (`FR-IMP-01, 02, 04, 05`; SRS `11`)
- **Migration `012_imports.{up,down}.sql`:**
  - `import_batches` (`id`, `org_id`, `uploaded_by`, `source_filename`, `file_sha256`, `status` `DRY_RUN | COMMITTED | ROLLED_BACK | FAILED`, `mapping_config jsonb`, `validation_report jsonb`, `reconciliation_report jsonb`, `created_ids jsonb`, `created_at`, `committed_at`, `rolled_back_at`).
  - `assessment_templates`, `assessments`, `assessment_participants`, `assessment_scores` (SRS 11.1 Presentation Assessment import target, respecting `BR-05`/`FR-RBAC-06`).
  - Unique idempotency / external-key columns or source mapping (`import_idempotency_keys` mapping `(org_id, entity_type, external_key) -> entity_id`) so re-running an import is duplicate-safe (`FR-IMP-05`).
- **Dependency justification (one line):**
  - `github.com/xuri/excelize/v2`: mature pure-Go `.xlsx` reader required to parse `Intern_Training_Tracker.xlsx` workbooks without CGo or external binaries.
- **Module `internal/imports`:**
  - Read real `Intern_Training_Tracker.xlsx` sheets first upon upload/provision and report any differences from SRS 11.1 before mapping.
  - Strict upload limit (e.g. `10 MiB` per SRS section 4, `.xlsx`/`.csv` MIME + ZIP/extension validation). Never import or log passwords (imported users start `INVITED` with `password_hash = NULL`).
  - Admin-only (`OWNER` / `ADMIN`), `audit_log` recorded on dry run, commit, and rollback.
  - Dry run writes **zero** domain rows; commit executes in a **single transaction** (`NFR-DAT-02`), marks estimated Week 1 scores with `is_estimated = true` (`FR-EVL-14`), and produces a reconciliation report comparing intern/project/task/assignment/score counts & weekly totals against source rows.
- **Routes (`/api/v1`, admin-only):**
  - `POST /imports` (multipart `.xlsx`/`.csv` upload -> runs validation + dry-run report)
  - `GET /imports/{id}` (dry-run / reconciliation report)
  - `POST /imports/{id}/commit`
  - `POST /imports/{id}/rollback`

### M9. Packaging & Production Delivery (SRS `5`, `13`)
- **Containers & Reverse Proxy:**
  - Multi-stage `Dockerfile` (Go 1.27 builder -> non-root minimal Alpine/Distroless runtime, `HEALTHCHECK` against `/health`).
  - `docker-compose.prod.yml`: `api`, `worker`, `db` (`postgres:18` with named volume, **no host port published**), `caddy` reverse proxy (automatic HTTPS TLS 1.2+, HSTS, `X-Forwarded-For`), secrets via `.env`/Docker secrets.
  - Production config hardening (`internal/config`, `cmd/api`): `SWAGGER_ENABLED` (`false` in `production` by default), strict single-origin `CORS_ORIGINS`, `COOKIE_SECURE=true`, real SMTP credentials, configurable `LOG_LEVEL`, `WORKER_MODE` (`embedded | external | worker-only`), graceful shutdown.
- **CI/CD & Ops Scripts:**
  - `.github/workflows/ci.yml`: `gofmt` check, `go vet`, `golangci-lint`, `go test -race ./...` against PostgreSQL 18 service container (with `REQUIRE_INTEGRATION_DB=true` so tests **fail instead of skipping** if DB is unavailable!), `govulncheck`, container build/push, plus manual `workflow_dispatch` SSH deploy job (`pull -> migrate -> restart -> /ready` smoke check -> automatic rollback on failure).
  - `scripts/migrate.sh` (Linux bash counterpart to `scripts/migrate.ps1`), `scripts/backup.sh` (nightly `pg_dump` + GPG/age encrypted off-server copy), `scripts/restore.sh` (with documented staging restore check per `NFR-REL-02/03`).

### M10. Hardening & Documentation (SRS `5`, `12`)
- **Coverage & Acceptance Matrix:** Raise unit/integration test coverage on business rules (`BR-03`–`BR-07`, `FR-RBAC-04`, `FR-EVL-12`, prepared `FR-AI-03` permission-filter interface), execute all `AT-01`–`AT-24` tests that apply to Phase 1/2 features against real PostgreSQL 18, and update `docs/progress.md` accurately (`tested` only when actually executed and passing).
- **OWASP ASVS Level 2 Security Review:** Route-group rate limits (auth, imports, notifications, general API), strict body/upload limits, security headers (`CSP`, `HSTS`), non-leaking error payloads, `govulncheck` scan report + fixing any High findings.
- **Documentation:** Update `README.md`, `docs/runbook.md`, `docs/architecture.md` (module & outbox/data-flow Mermaid diagram), and `docs/openapi.yaml`.

---

## 3. Risks & Mitigations

1. **`Intern_Training_Tracker.xlsx` schema drift vs SRS 11.1:** Real Excel sheets often contain merged headers, misspelled names (SRS 11.2 notes `"Teferi"`), or extra summary tabs. Mitigation: inspect the actual file first before finalizing column mappings, surface spelling/header mismatches in the dry-run report.
2. **Existing `notifications` schema in `008_late_penalties.up.sql`:** M7 must `ALTER TABLE notifications` compatibly rather than recreating it, preserving existing penalty/blocker notifications (`TASK_DUE_SOON_REMINDER`, `PENALTY_PROPOSED_NOTICE`, `WORK_LOG_BLOCKED`).
3. **CI vs local Windows integration & `-race` parity:** Local Windows lacks `gcc` (`CGO_ENABLED=0`) and may stop Docker; CI Linux must enforce `REQUIRE_INTEGRATION_DB=true` and `-race` so skipped DB tests never silently pass in CI.
4. **Confidentiality across email/outbox (`BR-07`, `FR-EVL-12`):** Evaluation/penalty notifications queued into `outbox` and email digests must strip raw score totals and peer details from email subjects/bodies.

---

## 4. Questions for Approval (All in One List)

1. **`Intern_Training_Tracker.xlsx` location:** Where is `Intern_Training_Tracker.xlsx` located (or when will you share/place it in `wmp/`) so I can inspect its real sheets and headers at the start of **M8**?
2. **Worker deployment topology (M7 & M9):** Should `cmd/api` embed the outbox worker by default in local dev (`WORKER_MODE=embedded`) while `docker-compose.prod.yml` runs a dedicated `worker` container (`cmd/worker` or `cmd/api --mode=worker`) alongside `api` (`WORKER_MODE=external`)?
3. **Daily digest schedule (M7):** What local time in `Africa/Addis_Ababa` should the daily notification digest run (e.g., `18:00 EAT` at end of workday or `08:00 EAT` next morning)?
4. **Import rollback scope (M8):** On `POST /imports/{id}/rollback`, should rollback soft-deactivate/archive created records (never hard-deleting rows that already received post-import activity, matching `NFR-DAT-03`) or delete only untouched rows created strictly by that `batch_id`?
5. **Production registry & SSH deploy targets (M9):** Which container registry (`ghcr.io/<owner>/wmp` by default?) and domain/reverse-proxy hostname should I parameterize in `docker-compose.prod.yml`, `Caddyfile`, and `.github/workflows/ci.yml`?
6. **External dependency for Excel import (M8):** Confirm approval to add `github.com/xuri/excelize/v2` when we reach M8 (justified: pure-Go `.xlsx` parser needed to read `Intern_Training_Tracker.xlsx`).

---

## 5. Approved Decisions (2026-12-09)

1. **`Intern_Training_Tracker.xlsx`:** Sample/canonical workbook matching SRS 11.1 will be generated and placed in `wmp/` in M8 so dry-run, commit, and reconciliation are fully exercised.
2. **Worker topology:** `WORKER_MODE=embedded` for local dev and single-service hosting; `WORKER_MODE=external` (dedicated `worker` service) in `docker-compose.prod.yml`.
3. **Daily digest schedule:** `08:00 Africa/Addis_Ababa`, configurable via `org_settings.digest_hour_eat` (not hard-coded).
4. **Import rollback:** Only reverts untouched rows created by `batch_id`; refuses/soft-archives if post-import logs or scores exist (never hard-deletes history).
5. **Registry & domain:** `ghcr.io/seud-behru/wmp` and parameterized `APP_DOMAIN` (`wmp.example.com` placeholder).
6. **Excel parser:** `github.com/xuri/excelize/v2` approved for M8; run `govulncheck` after adding it.
