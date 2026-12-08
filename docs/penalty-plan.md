# Late-Submission Penalty Plan (Phase 0)

**Status:** Pending user approval (`"approved"`)  
**References:** SRS v0.2 Sections `2.8` (`BR-04`, `BR-05`, `BR-07`, `BR-11`), `3.3` (`FR-RBAC-06`), `3.5`, `3.8` (`FR-EVL-01`, `05`, `11`, `12`, `14`), `7.2`, `8.1`, `9`, plus current codebase (`migrations/001..007`, `internal/rbac`, `internal/tasks`, `internal/audit`).

---

## 1. Compatibility & Conflicts with Current Code / SRS

1. **Evaluation tables do not exist yet in `migrations/001..007`:**
   `scoring_models`, `score_entries`, `evaluation_visibility_policies`, `task_dependencies`, `task_extensions`, `user_absences`, and `notifications` have not been built yet (only M1–M4 exist). To implement Rule 3 (`scoring_models`), Rule 4 (final score SQL view never below model minimum), Rule 6 (dependency/absence/extension exemptions), and Rule 10 (notifications) without breaking SRS v0.2 schemas, migration `008_late_penalties` will introduce the SRS-defined core evaluation & support tables cleanly alongside `penalty_policies` and `score_adjustments`.
2. **Due-date change tracking in `internal/tasks/store.go`:**
   `UpdateTask` currently records only `title`, `status`, and `priority` in `task_history`. To verify Exemption 6 (*"due date was extended before it passed"*), `UpdateTask` will also record `dueDate` before/after in `task_history` (and/or a dedicated `due_date_extended_before_expiry` check against `task_history`).
3. **RBAC permission gap (`004_rbac.up.sql`):**
   - `OWNER` and `ADMIN` have all permissions at `ORGANIZATION` scope; `MANAGER` has `evaluations:create/read/update` at `DEPARTMENT` scope; `TEAM_LEAD` and `MEMBER` have **none** on `evaluations`.
   - `GET/POST/PATCH /penalty-policies` needs an admin-only permission (`penalty_policies`, seeded for `OWNER`/`ADMIN` only so `MANAGER` cannot alter org-wide policy rules).
   - `GET /me/penalties` cannot require `evaluations:read` (since `MEMBER` lacks it), so it must use `RequireAuth` plus `evaluation_visibility_policies` (`FR-EVL-11`, defaulting to `HIDDEN`) while still returning `403` on `/penalties`, `/penalties/{id}/apply`, and `/penalties/{id}/waive`.
4. **`PROVISIONAL` vs `PROPOSED` status naming (Rules 2 & 4):**
   Rule 2 refers to a `PROVISIONAL` penalty for incomplete overdue tasks, whereas Rule 4 specifies `status IN ('PROPOSED', 'APPLIED', 'WAIVED')`. To satisfy both without breaking `GET /penalties?status=PROPOSED`, `score_adjustments` will keep `status IN ('PROPOSED', 'APPLIED', 'WAIVED')` and add `is_provisional boolean NOT NULL DEFAULT false` (`true` while `completed_at IS NULL`, flipped to `false` once completed).
5. **No deletions on recalculation / `-race` note on Windows:**
   To honor *"Never delete data without asking"* and `NFR-DAT-03`, when a `PROPOSED` penalty becomes exempt or drops to `0` late days on reopening/due-date edit, the `PROPOSED` row is updated in place (`days_late = 0`, `amount = 0`, `exemption_reason` set) and audited rather than hard-deleted. Note: `go test ./... -race` requires `gcc` (`CGO_ENABLED=1`) on Windows, which is currently absent on this host.

---

## 2. Architecture & Calculation Design

### 2.1 Completion Timestamp (`task_assignees.completed_at`)
- Add `completed_at timestamptz` to `task_assignees`.
- In `internal/tasks/store.go` (`UpdateAssigneeStatus`), set `completed_at = COALESCE(completed_at, $now)` strictly on the server (`now = s.nowFn()` UTC) when `status` transitions to `'DONE'`.
- Clear `completed_at = NULL` whenever status transitions away from `'DONE'` (task/assignee reopened). Client-supplied timestamps are never accepted.
- Trigger/recalculate hook: whenever an assignee completes/reopens or task `due_date` changes, recalculate any `PROPOSED` (`status = 'PROPOSED'`) penalty row (never modifying `APPLIED` or `WAIVED` rows automatically).

### 2.2 Lateness & Days Late (`Africa/Addis_Ababa`)
- Org timezone defaults to `Africa/Addis_Ababa` (`organizations.timezone`).
- End of `due_date` deadline: `cutoff = end_of_day(task.due_date, org_tz) + grace_hours` (specifically `(due_date + 1 day) at 00:00:00` in org timezone + `grace_hours * time.Hour`).
- Reference instant: `completed_at` if assignee is `DONE`, otherwise `now` (if `task.due_date` has already passed end-of-day + grace -> overdue / `is_provisional = true`).
- If `ref <= cutoff`, `days_late = 0` (on time or within grace period -> no penalty).
- Otherwise, `late_local_date = ref.In(org_tz)` calendar date and `cutoff_local_date = cutoff.In(org_tz)` calendar date (whole calendar days late, minimum `1` when strictly past `cutoff` on a later calendar day or `ceil/whole-day` rule as confirmed in Questions).

### 2.3 Policy Resolution (`penalty_policies`)
- `penalty_policies` columns:
  `id`, `org_id`, `name`, `mode` (`FIXED_PER_DAY` | `PERCENT_PER_DAY`), `amount` (`numeric(10,2) >= 0`), `grace_hours` (`int >= 0`), `max_penalty` (`numeric(10,2) >= 0`), `applies_to_type` (`ORGANIZATION` | `PROJECT` | `TEAM` | `PROGRAM`), `applies_to_id` (`uuid nullable`), `active` (`boolean NOT NULL DEFAULT false`), `version`, `created_at`, `updated_at`.
- Resolution precedence for a task/assignee:
  1. Policy referenced directly by the scoring model (`scoring_models.penalty_policy_id`) if `active = true`.
  2. Otherwise, most specific active policy matching `(PROJECT -> task.project_id)`, then `(PROGRAM)`, then `(TEAM -> project.team_id)`, then `(ORGANIZATION)`.
- Default safe policy seeded as `active = false` (`"Default Late Submission Policy (Disabled)"`, `FIXED_PER_DAY`, `amount = 1.00`, `grace_hours = 0`, `max_penalty = 5.00`, `applies_to_type = 'ORGANIZATION'`). If no active policy applies, no penalty is generated.

### 2.4 Exemptions (Rule 6)
Before creating/updating a `PROPOSED` penalty, check exemptions in order:
1. **Due date extended before expiry:** `task_history` shows `dueDate` was extended (`new_due > old_due`) at a timestamp `<= end_of_day(old_due, org_tz) + grace_hours`.
2. **Approved assignee extension:** approved record exists in `task_extensions (task_id, user_id, status = 'APPROVED', extended_until >= ref_date)`.
3. **Blocked by unfinished dependency:** an open blocking row exists in `task_dependencies` where `depends_on_task_id` has `status <> 'DONE'` and `archived_at IS NULL`.
4. **Planned absence:** an approved row exists in `user_absences (org_id, user_id, status = 'APPROVED')` overlapping the deadline / late window.
When exempt, record `exemption_reason` (e.g., `DUE_DATE_EXTENDED_BEFORE_EXPIRY`, `APPROVED_EXTENSION`, `BLOCKED_BY_DEPENDENCY`, `PLANNED_ABSENCE`) with `amount = 0`, `days_late = 0`.

### 2.5 Scheduled Nightly Job (Idempotent) & Manual Apply/Waive
- Background runner / `EvaluateOverdueAndLatePenalties(ctx, orgID, now)` callable by cron schedule (nightly) and HTTP/CLI tests:
  - Scans active tasks with non-null `due_date`, active assignees (`withdrawn_at IS NULL`), and an active applicable policy.
  - Uses `INSERT INTO score_adjustments (...) ON CONFLICT (task_id, user_id, kind) DO UPDATE ... WHERE score_adjustments.status = 'PROPOSED'` so repeated runs are strictly idempotent and never overwrite `APPLIED` or `WAIVED` rows.
- `POST /api/v1/penalties/{id}/apply`: evaluator transitions `PROPOSED -> APPLIED` (fails `422` if provisional / task not yet `DONE`? Or allowed once `DONE`; fails `409` if already `APPLIED`/`WAIVED`).
- `POST /api/v1/penalties/{id}/waive`: requires non-empty `reason` (`422` if blank), transitions `PROPOSED|APPLIED -> WAIVED`, records `waived_by`, `waive_reason`.

### 2.6 Confidentiality, Audit & Notifications (Rules 8, 9, 10)
- **Confidentiality:** `penalty` data is treated identically to `evaluations` (`BR-07`, `FR-RBAC-06`). Never expose in group activity feeds, Telegram group replies, or unprivileged AI queries. `GET /me/penalties` inspects the assignee's effective `evaluation_visibility_policies` (`HIDDEN` = default returns empty items + policy flag; `REMARKS_ONLY` hides numeric `amount`/`daysLate`; `TOTALS_ONLY` hides evaluator `waive_reason`/remarks; `FULL` returns full own adjustments).
- **Audit:** Every policy create/update and every penalty create/recalculate/apply/waive records an immutable `audit_log` row (`before`, `after`, `user_id`, `channel`, `ip`, `request_id`, `at`).
- **Notifications (Transactional Outbox / `notifications` table):**
  - **Pre-late reminder:** one reminder per `(task_id, user_id)` before due cutoff (using unique key / `reminder_sent_at`), containing only task key/title and due date (zero score/penalty figures).
  - **Evaluator notice:** created when nightly job proposes new `PROPOSED` penalties (summary count/task refs only, no confidential score totals in subject/body).

---

## 3. Planned Database Schema (`migrations/008_late_penalties.{up,down}.sql`)

1. **`ALTER TABLE task_assignees`**
   - `ADD COLUMN IF NOT EXISTS completed_at timestamptz`
2. **`penalty_policies`**
   - `id uuid PK`, `org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE`, `name text NOT NULL`, `mode text CHECK ('FIXED_PER_DAY', 'PERCENT_PER_DAY')`, `amount numeric(10,2) CHECK (amount >= 0)`, `grace_hours int NOT NULL DEFAULT 0 CHECK (grace_hours >= 0)`, `max_penalty numeric(10,2) NOT NULL DEFAULT 0 CHECK (max_penalty >= 0)`, `applies_to_type text NOT NULL CHECK ('ORGANIZATION','PROJECT','TEAM','PROGRAM')`, `applies_to_id uuid`, `active boolean NOT NULL DEFAULT false`, `version int NOT NULL DEFAULT 1`, `created_at`, `updated_at`.
3. **`scoring_models`** (SRS `7.2`, `FR-EVL-01`, `FR-EVL-02`)
   - `id uuid PK`, `org_id uuid REFERENCES organizations(id) ON DELETE CASCADE`, `name text NOT NULL`, `config jsonb NOT NULL` (`{"min":0,"max":20,"period":"week","cap_per_day":20,"days":[1,2,3,4,5]}`), `penalty_policy_id uuid REFERENCES penalty_policies(id) ON DELETE SET NULL`, `is_system boolean NOT NULL DEFAULT false`, `created_at`. Preload the 2 SRS models.
4. **`score_entries`** (SRS `7.2`, `BR-05`)
   - `id uuid PK`, `org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE`, `model_id uuid NOT NULL REFERENCES scoring_models(id)`, `task_id uuid NOT NULL`, `user_id uuid NOT NULL`, `score_date date NOT NULL`, `score numeric(6,2) NOT NULL`, `remark text`, `is_estimated boolean NOT NULL DEFAULT false`, `scored_by uuid NOT NULL REFERENCES users(id)`, `version int NOT NULL DEFAULT 1`, `created_at`, `updated_at`, `UNIQUE (model_id, task_id, user_id, score_date)`, `FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id)`.
5. **`score_adjustments`**
   - `id uuid PK`, `org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE`, `task_id uuid NOT NULL`, `user_id uuid NOT NULL`, `policy_id uuid REFERENCES penalty_policies(id) ON DELETE RESTRICT`, `model_id uuid REFERENCES scoring_models(id) ON DELETE SET NULL`, `kind text NOT NULL DEFAULT 'LATE_PENALTY' CHECK (kind IN ('LATE_PENALTY'))`, `days_late int NOT NULL DEFAULT 0 CHECK (days_late >= 0)`, `amount numeric(10,2) NOT NULL DEFAULT 0 CHECK (amount >= 0)`, `status text NOT NULL DEFAULT 'PROPOSED' CHECK (status IN ('PROPOSED','APPLIED','WAIVED'))`, `is_provisional boolean NOT NULL DEFAULT false`, `exemption_reason text`, `waived_by uuid REFERENCES users(id) ON DELETE SET NULL`, `waive_reason text`, `reminder_sent_at timestamptz`, `created_at`, `updated_at`,
   - `FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id) ON DELETE RESTRICT`,
   - `UNIQUE (task_id, user_id, kind)`.
6. **Support Tables (`evaluation_visibility_policies`, `task_dependencies`, `task_extensions`, `user_absences`, `notifications`)**
   - `evaluation_visibility_policies`: `(id, org_id, scope_type 'ORGANIZATION'|'TEAM'|'PROGRAM', scope_id, level 'HIDDEN'|'REMARKS_ONLY'|'TOTALS_ONLY'|'FULL', updated_at)`
   - `task_dependencies`: `(org_id, task_id, depends_on_task_id, PRIMARY KEY (task_id, depends_on_task_id), CHECK (task_id <> depends_on_task_id))`
   - `task_extensions`: `(id, org_id, task_id, user_id, extended_until date, status 'PENDING'|'APPROVED'|'REJECTED', approved_by, reason, FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id))`
   - `user_absences`: `(id, org_id, user_id, start_date date, end_date date, status 'PENDING'|'APPROVED'|'REJECTED', reason, CHECK (end_date >= start_date))`
   - `notifications`: `(id, org_id, user_id, kind, title, body, entity_type, entity_id, read_at, created_at)` + `UNIQUE (org_id, user_id, kind, entity_id)` for idempotent pre-late reminders.
7. **Computed Score Views (Never Stored)**
   - `v_daily_totals` (SRS 7.3)
   - `v_task_final_scores` & `v_daily_final_scores`: joins raw `score_entries` (`LEAST(cap_per_day, SUM(score))`) with `SUM(sa.amount) FILTER (WHERE sa.status = 'APPLIED')` and enforces floor `GREATEST(COALESCE((m.config->>'min')::numeric, 0), capped_raw - applied_penalties)`.

---

## 4. Planned Routes & Permission Matrix (all under `/api/v1`)

| Method & Path | Permission / Guard | Who Can Call (Default Matrix) |
|---|---|---|
| `GET /penalty-policies` | `penalty_policies:read` (`ORGANIZATION`) | `OWNER`, `ADMIN` |
| `POST /penalty-policies` | `penalty_policies:create` (`ORGANIZATION`) | `OWNER`, `ADMIN` |
| `PATCH /penalty-policies/{id}` | `penalty_policies:update` (`ORGANIZATION`) | `OWNER`, `ADMIN` |
| `GET /penalties?projectId=&userId=&status=` | `evaluations:read` (`DEPARTMENT`/`ORGANIZATION`) + scope check | `OWNER`, `ADMIN`, `MANAGER` (dept/project), `VIEWER` (`read` only, if allowed — see Question 4) |
| `POST /penalties/{id}/apply` | `evaluations:update` (`DEPARTMENT`/`ORGANIZATION`) + scope check | `OWNER`, `ADMIN`, `MANAGER` (within managed dept/project) |
| `POST /penalties/{id}/waive` | `evaluations:update` (`DEPARTMENT`/`ORGANIZATION`) + scope check | `OWNER`, `ADMIN`, `MANAGER` (within managed dept/project) |
| `GET /me/penalties` | `RequireAuth` + `evaluation_visibility_policies` (`FR-EVL-11`) | Any authenticated user for **their own** penalties only, masked by policy (`HIDDEN` returns empty) |

All routes enforce `org_id` & `user_id` strictly from JWT, cross-org lookups return `404 NOT_FOUND`, unauthorized roles/scopes return `403 FORBIDDEN`, and validation/state errors return SRS 8.1 `ProblemDetail` (`422` / `409`).

---

## 5. Planned Module & Implementation Steps

- **Step 1 — Migration & RBAC permissions:** `migrations/008_late_penalties.{up,down}.sql`, `internal/tasks/store.go` (`completed_at` set/clear + `dueDate` in `task_history`).
- **Step 2 — Domain models, calculation & PostgreSQL store:** `internal/penalties/models.go`, `store.go` (policies, penalty job upsert, exemptions, apply/waive, visibility query, notifications).
- **Step 3 — Service, scheduler job, notifications & audit:** `internal/penalties/service.go`, `scheduler.go`, wiring into `internal/tasks/service.go` hook on completion/reopen/due-date update.
- **Step 4 — HTTP handlers, routes, Swagger & comprehensive tests:** `internal/penalties/handler.go`, `service_test.go`, `integration_test.go`, `cmd/api/main.go`, `cmd/api/route.go`, `cmd/api/route_test.go`, `docs/openapi.yaml`, `docs/progress.md`.

---

## 6. Questions for Approval (All in One List)

1. **`PERCENT_PER_DAY` base value:** When `penalty_policies.mode = 'PERCENT_PER_DAY'`, what is the percentage calculated against — **(A)** the scoring model's `max` (e.g., `20` per day in the default daily model, so `10%/day = 2.0/day`), or **(B)** the assignee's raw `score_entries` total on that task (falling back to model `max` while provisional/unscored)?
2. **Whole calendar days late boundary:** If a task is due `2026-12-07` (`23:59:59 Africa/Addis_Ababa`), `grace_hours = 0`, and the assignee completes it on `2026-12-08 09:00 EAT`, does `days_late` equal **`1` calendar day** (`(completed_local_date - cutoff_local_date)`), and if completed at `2026-12-08 02:00 EAT` with `grace_hours = 4` (cutoff = `2026-12-08 04:00 EAT`), is that **on time (`0` days late)**?
3. **Applying a `PROVISIONAL` vs completed penalty:** Can an evaluator call `POST /penalties/{id}/apply` while a task is still incomplete (`is_provisional = true`), or should `apply` require `completed_at IS NOT NULL` (`422` until the assignee finishes)?
4. **`VIEWER` and `TEAM_LEAD` access on `/penalties`:** In `004_rbac.up.sql`, `VIEWER` has `evaluations:read` at `ORGANIZATION` scope (for executive reports) while `TEAM_LEAD` has no `evaluations` permission. Should `GET /penalties` allow `VIEWER` or restrict individual penalty rows strictly to `OWNER`, `ADMIN`, and scoped `MANAGER`?
5. **`GET /me/penalties` under `REMARKS_ONLY` vs `TOTALS_ONLY` (`FR-EVL-11`):** Confirm that `HIDDEN` (default) returns `items: []` with `visibility: "HIDDEN"`, `REMARKS_ONLY` shows `status`/`exemptionReason`/`waiveReason` while redacting `amount`/`daysLate`, `TOTALS_ONLY` shows `amount`/`daysLate`/`status` while redacting `waiveReason`, and `FULL` shows all own fields.
6. **Nightly job execution:** Should the scheduled nightly job run automatically inside `cmd/api` (`Africa/Addis_Ababa` `00:05` ticker/cron using an advisory lock or idempotent upsert) AND expose an internal/callable `RunPenaltyJob` method for deterministic tests?
7. **`-race` tests on Windows:** `gcc` is not currently installed in this Windows environment (`CGO_ENABLED=0`). Would you like me to verify all tests with `go test -count=1 ./...` on Windows now (and provide the `go test -race ./...` command for CI/Linux or once MinGW `gcc` is installed), or wait while you install `gcc` first?
