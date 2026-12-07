# WMP Part 2 Plan — Core Work Management Engine (Phase 0)

**Source of Truth:** `Software Requirements Specification.docx` (SRS-WMP-001 v0.2) — Sections `2.8`, `3.2`, `3.3`, `3.4`, `3.5`, `3.7`, `7.2`, `8`, `9`, `12`, `14`.
**Stack & Standards:** Go 1.27, `net/http` (`ServeMux`), PostgreSQL 18 (port `5433`), `pgx/v5` (`pgxpool`, handwritten SQL), `golang-migrate` (`up`/`down`), `swaggo` Swagger UI + `docs/openapi.yaml`, `handler -> service -> store` layering, `org_id` & `user_id` strictly from verified JWT.

---

## 1. Existing Inventory (Part 1 Reuse)

### Current Migrations (Confirmed Numbering)
Next migration starts at **`004_...`**.
- `001_init` (`up`/`down`): `organizations`, `users`, `teams`, `team_members`, `projects`
- `002_foundation_audit` (`up`/`down`): `pgcrypto`, status `CHECK` constraints (`users`, `projects`), `team_members.org_id`, baseline indexes, `audit_log`
- `003_auth_otp` (`up`/`down`): `users` (`email_verified_at`, `failed_login_count`, `failed_window_start`, `locked_until`, `updated_at`), `otp_codes`, `refresh_tokens`

### Existing Packages, Middleware & Helpers Reused
- `internal/config`: `Config`, `Load()`, `DefaultOrgName`, `DefaultTimezone` (`Africa/Addis_Ababa`)
- `internal/helpers`: `ProblemDetail` (`{"code","status","title"}`), `WriteJSON`, `WriteProblem`, `DecodeJSON` (1 MiB limit, strict unknown fields), `ClientIP`, `RequestID`, `RequestIDFromContext`, `StructuredLogger` (`log/slog`), `Recover`, `BodyLimit`, `SecurityHeaders`, `CORS`, `RateLimiter`
- `internal/audit`: `Recorder`, `Store.Record` (`audit_log`)
- `internal/mailer`: `Mailer`, `SMTPMailer`, `AsyncMailer`, `FakeMailer`
- `internal/auth`: `Principal`, `PrincipalFromContext`, `Handler.RequireAuth`, `VerifyAccessToken`
- `cmd/api`: `route.go` (`newRouter`, `RouterDeps`), Swagger UI (`/swagger/index.html`, `/api/v1/openapi.json`, `/api/v1/openapi.yaml`)
- `scripts/migrate.ps1`: PowerShell `golang-migrate` runner

---

## 2. Scope & Delivery Order (Milestones M1–M6)

| Milestone | Scope | SRS References |
|---|---|---|
| **M1. RBAC** | `roles`, `permissions`, `role_permissions`, `user_roles` (scoped); `Can(ctx, userID, action, resource, scope)`; `RequirePermission` middleware; `GET /api/v1/me/permissions`; first-user `OWNER` assignment + dev seed script | `FR-RBAC-01` to `06`, `BR-01`, SRS `3.3` |
| **M2. Organization** | `departments` (tree), `teams` (lead + members), `groups`, `programs` (start/end + members), `users` directory & status/deactivation (`never deletes history`), pagination/sorting/filtering | `FR-ORG-02, 03, 06, 07, 08, 12`, `FR-GEN-01` |
| **M3. Projects** | `project_categories`, `projects` (key unique per org, visibility `PRIVATE|TEAM|DEPARTMENT|COMPANY`, `completion_rule`, archive instead of delete once tasks exist), `project_members` (role per project), `milestones`, computed progress view | `FR-PRJ-01` to `05, 10`, `AT-08`, SRS `9` |
| **M4. Tasks & Assignment** | `tasks` (`KEY-seq` via concurrency-safe counter, `parent_id` up to 5 levels, optimistic `version`), `task_assignees` (`ONE|SELECTED|TEAM|GROUP|PROGRAM|ROLE`, `includeLateJoiners`, `withdrawn_at`, 422 on empty), checklists, task history, bulk updates, `GET /me/tasks` (`Africa/Addis_Ababa` overdue), roll-up progress & status rule | `FR-TSK-01` to `06, 08, 10, 13, 14, 17, 18`, `BR-02` to `04`, `BR-11`, `AT-01` to `03` |
| **M5. Work Logs** | `work_logs` with composite FK `(task_id, user_id) -> task_assignees` (`422 NOT_ASSIGNED`), `UNIQUE(user_id, task_id, log_date)` (`409`), `0..24` in `0.25` steps, daily total `<= 24`, no future dates, edit/backfill windows, `work_periods` locking, missing-log query, `time_entries` | `FR-LOG-01` to `06`, `BR-05`, `AT-04`, `AT-09` to `11` |
| **M6. Audit, Comments & Dashboards** | Searchable `GET /audit` for admins/managers, task comments with `@mentions` & activity feed, personal dashboard (`my tasks`, `due soon`, `overdue`, `missing logs`), KPI SQL views (on-time delivery, cycle time, throughput, overdue/blocked ratio) | `FR-AUD-01..03`, `FR-COL-01, 02`, `FR-DSH-01, 04`, `AT-23`, SRS `9` |

---

## 3. Module List

- `internal/rbac`: `models.go`, `store.go`, `service.go` (`Can`, role/user-role assignment), `middleware.go` (`RequirePermission`), `handler.go` (`GET /me/permissions`, `/roles`, `/users/{id}/roles`), `seed.go`
- `internal/org`: `models.go`, `store.go`, `service.go`, `handler.go` (departments, teams, groups, programs, users directory & deactivate)
- `internal/projects`: `models.go`, `store.go`, `service.go`, `handler.go` (categories, projects, members, milestones, archive)
- `internal/tasks`: `models.go`, `store.go`, `service.go` (concurrent key generation, assignee resolver, late-joiner sync, roll-up progress/status, bulk, subtasks, checklists, history, `My Tasks`), `handler.go`
- `internal/worklogs`: `models.go`, `store.go`, `service.go` (assignee FK validation, 0.25h & 24h daily cap, backfill/period lock, missing-log detection, time entries), `handler.go`
- `internal/collaboration` & `internal/dashboards` (M6): comments with `@mentions`, activity feed, audit search endpoint, personal dashboard & KPI SQL views
- `internal/helpers`: shared `ListParams` (`page`, `pageSize`, `sort`, `filters`) + `PagedResult[T]` (`items`, `total`, `page`, `pageSize`)

---

## 4. Planned Migrations (All with `.up.sql` and `.down.sql`)

| Migration | Tables / Views / Constraints |
|---|---|
| `004_rbac` | `roles`, `permissions`, `role_permissions`, `user_roles` (`org_id`, `scope_type` `ORG\|DEPARTMENT\|TEAM\|PROJECT`, `scope_id`); seeds 7 SRS roles + SRS 3.3 matrix; backfills `OWNER` for earliest existing user if unassigned |
| `005_org_structure` | `departments` (`parent_id` tree), `teams` (`department_id` FK), `groups`, `group_members` (`org_id`), `programs` (`start_date`, `end_date`), `program_members` (`org_id`), `users` (`phone`, `job_title`, `locale`, `deactivated_at`), `org_settings` (`work_days`, `holidays`, `log_edit_window_days`, `log_backfill_days`) |
| `006_projects` | `project_categories`, `projects` (`description`, `category_id`, `visibility`, `completion_rule`, `start_date`, `end_date`, `archived_at`, `version`), `project_members` (`org_id`, `role_id`), `milestones`, `project_counters` (atomic task `seq`), `v_project_progress` |
| `007_tasks` | `tasks` (`org_id`, `project_id`, `seq`, `UNIQUE(project_id, seq)`, `parent_id`, `depth` `CHECK (depth BETWEEN 0 AND 5)`, `title`, `description`, `priority`, `status`, `start_date`, `due_date`, `estimate_hours`, `assign_mode`, `source_ref_id`, `include_late_joiners`, `milestone_id`, `version`, `archived_at`), `task_assignees` (`org_id`, `task_id`, `user_id`, `status`, `progress`, `source`, `withdrawn_at`, `PRIMARY KEY (task_id, user_id)`), `task_checklists`, `task_history`, `v_task_progress` |
| `008_worklogs` | `work_logs` (`org_id`, `task_id`, `user_id`, `log_date`, `activity`, `hours` `CHECK` 0..24 in 0.25 steps, `status`, `blockers`, `links`, `version`, `UNIQUE(user_id, task_id, log_date)`, `FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id)`), `time_entries` (also FK to `task_assignees`), `work_periods` (`OPEN\|IN_REVIEW\|FINALIZED`) |
| `009_comments_dashboards` | `task_comments` (`org_id`, `task_id`, `user_id`, `parent_id`, `body`, `mentions`), `v_personal_kpis`, `v_project_kpis` |

---

## 5. Planned Route List (all under `/api/v1`)

### M1 — RBAC
- `GET /me/permissions` — resolved roles, scopes, and permissions for caller
- `GET /roles`, `POST /roles`, `GET /roles/{id}`, `PATCH /roles/{id}` — role catalog & custom role management
- `GET /users/{id}/roles`, `PUT /users/{id}/roles`, `DELETE /users/{id}/roles/{assignmentId}` — scoped role assignments

### M2 — Organization & Users
- `GET /departments`, `POST /departments`, `GET /departments/{id}`, `PATCH /departments/{id}`, `GET /departments/{id}/members`
- `GET /teams`, `POST /teams`, `GET /teams/{id}`, `PATCH /teams/{id}`, `GET /teams/{id}/members`, `POST /teams/{id}/members`, `DELETE /teams/{id}/members/{userId}`
- `GET /groups`, `POST /groups`, `GET /groups/{id}`, `PATCH /groups/{id}`, `GET /groups/{id}/members`, `POST /groups/{id}/members`, `DELETE /groups/{id}/members/{userId}`
- `GET /programs`, `POST /programs`, `GET /programs/{id}`, `PATCH /programs/{id}`, `GET /programs/{id}/members`, `POST /programs/{id}/members`, `DELETE /programs/{id}/members/{userId}`
- `GET /users`, `GET /users/{id}`, `PATCH /users/{id}`, `POST /users/{id}/deactivate`

### M3 — Projects
- `GET /project-categories`, `POST /project-categories`, `PATCH /project-categories/{id}`
- `GET /projects`, `POST /projects`, `GET /projects/{id}`, `PATCH /projects/{id}`, `DELETE /projects/{id}` (archives if tasks exist)
- `GET /projects/{id}/members`, `POST /projects/{id}/members`, `PATCH /projects/{id}/members/{userId}`, `DELETE /projects/{id}/members/{userId}`
- `GET /projects/{id}/milestones`, `POST /projects/{id}/milestones`, `PATCH /projects/{id}/milestones/{milestoneId}`

### M4 — Tasks & Assignment
- `GET /tasks`, `POST /tasks`, `GET /tasks/{id}`, `PATCH /tasks/{id}`, `PATCH /tasks/bulk`, `DELETE /tasks/{id}` (soft archive)
- `PUT /tasks/{id}/assignees`, `PATCH /tasks/{id}/assignees/{userId}` (per-assignee status/progress), `DELETE /tasks/{id}/assignees/{userId}` (withdraw/remove)
- `GET /tasks/{id}/checklists`, `POST /tasks/{id}/checklists`, `PATCH /tasks/{id}/checklists/{itemId}`, `DELETE /tasks/{id}/checklists/{itemId}`
- `GET /tasks/{id}/history`
- `GET /me/tasks` (`view=today|week|overdue`)

### M5 — Work Logs & Time Tracking
- `GET /work-logs`, `POST /work-logs`, `PATCH /work-logs/{id}`
- `GET /me/work-logs`, `GET /me/missing-logs`
- `GET /time-entries`, `POST /time-entries`, `PATCH /time-entries/{id}`
- `GET /work-periods`, `POST /work-periods`, `PATCH /work-periods/{id}` (lock/reopen with reason)

### M6 — Audit, Comments & Dashboards
- `GET /audit` (admin/manager scoped audit query)
- `GET /tasks/{id}/comments`, `POST /tasks/{id}/comments`, `GET /tasks/{id}/activity`
- `GET /dashboards/me`, `GET /dashboards/projects/{id}`

---

## 6. Permission Matrix (SRS 3.3 Implementation)

Scope values on `role_permissions`: `ORG`, `DEPARTMENT`, `TEAM`, `PROJECT`, `OWN`. Deny by default if no grant matches.

| Resource | Permission Keys | OWNER / ADMIN | MANAGER | TEAM_LEAD | MEMBER | GUEST | VIEWER |
|---|---|---|---|---|---|---|---|
| **Organization settings** | `org:read`, `org:write` | `CRUD` (`ORG`) | `R` (`ORG`) | `R` (`ORG`) | `R` (`ORG`) | `–` | `R` (`ORG`) |
| **Users, teams, groups, programs** | `users:read`, `users:write`, `users:deactivate`, `org_units:read`, `org_units:write` | `CRUD` (`ORG`) | `CRU` (scope `DEPARTMENT`/`TEAM`) | `RU` (own `TEAM`) | `R` (`ORG`, non-guests) | `–` | `R` (`ORG`) |
| **Roles & permissions** | `roles:read`, `roles:write` | `CRUD` (`ORG`) | `R` (`ORG`) | `–` | `–` | `–` | `–` |
| **Projects** | `projects:read`, `projects:write`, `projects:archive` | `CRUD` (`ORG`) | `CRUD` (scope) | `RU` (scope) | `R` (`PROJECT` member / visible) | `R` (shared `PROJECT`) | `R` (`ORG` summary) |
| **Tasks** | `tasks:read`, `tasks:write`, `tasks:assign`, `tasks:delete` | `CRUD` (`ORG`) | `CRUD` (scope) | `CRUD` (scope) | `CRU` (assigned or created) | `RU` (shared `PROJECT`) | `R` (`ORG`) |
| **Work logs & time** | `work_logs:read`, `work_logs:write`, `work_periods:manage` | `CRUD` (`ORG`) | `R` (scope) + period lock | `R` (scope) | `CRU` (`OWN` only) | `CRU` (`OWN` if project member) | `R` (aggregated) |
| **Evaluations (reserved)** | `evaluations:read`, `evaluations:write` | `R` (`ORG`) | `CRU` (scope) | `CRU` (if granted) | `–` | `–` | `R` (aggregated) |
| **Reports & dashboards** | `dashboards:read` | `R` (`ORG`) | `R` (scope) | `R` (scope) | `R` (`OWN`) | `–` | `R` (`ORG`) |
| **Audit log** | `audit:read` | `R` (`ORG`) | `R` (scope) | `–` | `–` | `–` | `–` |

*(Note: `OWNER` and `ADMIN` additionally guard `audit:read` and role changes; `GUEST` is explicitly denied `users:read` per `FR-RBAC-07`.)*

---

## 7. SRS Conflicts & Ambiguities Found

1. **`work_logs.activity` minimum length (`SRS 7.2` vs `FR-LOG-01` / `AT-15`)**: SRS 7.2 SQL specifies `CHECK (char_length(activity) >= 20)`. Short real entries (e.g., `"Fixed bug"` or `"Built the RFQ screen"` which is 20 chars) would hit a 422 DB constraint if `< 20`.
2. **Task & Project Workflow (`FR-PRJ-01`, `FR-TSK-01`, `SRS 7.2` vs `SRS 14`)**: SRS 7.2 includes `workflow_id` and `status_id uuid`, while SRS 14 puts configurable workflows (`FR-WFL`) in Phase 4. In Part 2, we propose fixed SRS status enums (`TODO`, `IN_PROGRESS`, `BLOCKED`, `DONE` for tasks/assignees) and keeping `status_id`/`workflow_id` nullable for Phase 4.
3. **First-user `OWNER` vs existing Part 1 `auth.Service.Register`**: Part 1 `Register` did not touch `user_roles` because RBAC tables are introduced in M1. In M1, `VerifyOTP` (or `Register`) must assign `OWNER` to the first user in the org and `MEMBER` to subsequent users, plus backfill `OWNER` for the earliest existing user if any exist.
4. **Withdrawn assignees vs `work_logs` composite FK (`BR-05`, `FR-TSK-05`)**: Keeping the `task_assignees` row with `withdrawn_at` set preserves historical `work_logs` without violating the FK, while the service layer must reject *new* work logs when `withdrawn_at IS NOT NULL`.
5. **Private project access (`AT-08` vs cross-org `404`)**: Prompt states *"Return 404 (not 403) for objects in another organization"* and `AT-08` expects `403 or 404` for non-members of a Private project. Same-org unauthorized access to a `PRIVATE` project can return either `403` or `404`.
6. **Go `-race` on Windows**: This machine currently has `CGO_ENABLED=0` and no `gcc` compiler, so `go test ./... -race` exits with `go: -race requires cgo`.
