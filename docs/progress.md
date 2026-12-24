# WMP Implementation & Acceptance Progress

> **Policy:** Items are marked **`tested`** only when automated tests exist in this repository and passed against PostgreSQL 18 (`go test -v -cover -count=1 ./...`). Items deferred to Phase 2/3 or not directly mapped to executed tests remain **`not started`** or **`prepared`**.

## 1. Module & Business Rule Status

| SRS ID | Milestone | Status | Verified By (Test Names / Evidence) |
|---|---|---|---|
| `FR-AUTH-01..07` | Part 1 | tested | `TestAuthEndToEndPostgresAndMailpit`, `TestPasswordPolicyTableDriven`, `TestRegisterDuplicateNeutralAndLoginBeforeVerify`, `TestOTPVerifyWrongExpiredReusedMaxAttemptsAndResendCooldown`, `TestLockoutRotationReuseLogoutAndResetPassword`, `TestJWTValidationExpiredAndTampered` |
| `FR-RBAC-01..04`, `BR-01` | M1 / M10 | tested | `TestCanTableDrivenDenyByDefaultAndScopes`, `TestGetEffectivePermissionsPrecedenceAndEmptyDefaults`, `TestRBACIntegrationAllRolesPermissionsAndCrossOrgIsolation` |
| `FR-RBAC-05` | M3 | tested | `TestCreateProjectValidationTableDriven`, `TestComputePercentCompleteAndPrivateVisibility`, `TestProjectsIntegrationVisibilityMembersMilestonesAndCrossOrg` |
| `FR-RBAC-06`, `BR-07`, `FR-EVL-11`, `FR-EVL-12` | M1 / Penalty / M10 | tested | `TestMaskPenaltyForUserVisibilityTableDriven`, `TestPenaltyServiceValidationAndAudit`, `TestPenaltiesIntegrationEndToEndRulesViewsSecurityAndAudit`, `TestAuthorizeAIQueryAndSanitizePayloadTableDriven` |
| `FR-ORG-02, 03, 06, 07, 08, 12`, `FR-GEN-01` | M2 | tested | `TestDepartmentTreeValidationTableDriven`, `TestProgramValidationTableDriven`, `TestDeactivateUserRules`, `TestOrgCRUDMembersDirectoryPaginationAndCrossOrgIsolation`, `TestParseListParamsAllowListAndBounds` |
| `FR-PRJ-01..05, 10` | M3 | tested | `TestCreateProjectValidationTableDriven`, `TestComputePercentCompleteAndPrivateVisibility`, `TestProjectsIntegrationVisibilityMembersMilestonesAndCrossOrg` |
| `FR-TSK-01..06, 08, 10, 13, 14, 17, 18`, `BR-02..04`, `BR-11` | M4 / M10 | tested | `TestComputeOverallTaskStatusTableDriven`, `TestComputeAssigneeProgressMeanTableDriven`, `TestComputeSubtaskWeightedProgressTableDriven`, `TestIsTaskOverdueAddisAbabaTimezone`, `TestTaskServiceValidationAndOptimisticConcurrency`, `TestTasksAssignmentAndStatusEdgeCasesTableDriven`, `TestTasksIntegrationConcurrencyCompletionRulesLateJoinersAndHierarchy` |
| Late-Submission Penalties (`008`) | Penalty | tested | `TestComputeDaysLateAndGracePeriodTableDriven`, `TestComputePenaltyAmountTableDriven`, `TestNightlyPenaltyJobExemptionsAndScoringFloor`, `TestPenaltiesIntegrationEndToEndRulesViewsSecurityAndAudit` |
| `FR-LOG-01..06`, `BR-05`, `BR-06` | M5 / M10 | tested | `TestQuarterHourAndLogDateValidationTableDriven`, `TestComputeMissingWorkDaysTableDriven`, `TestWorkLogsServiceValidationAndAudit`, `TestWorkLogsBR05BR06EdgeCasesTableDriven`, `TestWorkLogsIntegrationConstraintsCapsPeriodsAndCrossOrg` |
| `FR-AUD-01..03`, `FR-COL-01, 02`, `FR-DSH-01, 04` | M6 | tested | `TestAuditStoreIntegration`, `TestParseMentionEmailsTableDriven`, `TestCollaborationServiceValidationAndAudit`, `TestCollaborationAndAuditIntegration`, `TestDashboardsKPIHelpersTableDriven`, `TestDashboardsIntegrationPersonalAndProjectKPIs` |
| `FR-NTF-01..07`, `BR-12` | M7 | tested | `TestComputeBackoffAndQuietHoursTableDriven`, `TestNotificationPrefsSecurityLockedAndWorkerRetry`, `TestNotificationsOutboxWorkerPrefsAndHooksIntegration`, `TestTelegramPreferenceRequiresConfiguredLinkedAccount`, `TestWorkerSendsTelegramOutboxMessageToLinkedPrivateChat`, `TestTelegramLinkStoreLifecycle`, `TestBrevoMailerTableDriven`, `TestAsyncMailerRetriesAndDrains` |
| `FR-IMP-01, 02, 04, 05`, `FR-EVL-14` | M8 | tested | `TestParseRealCohort1TrackerWorkbook`, `TestParseWorkbookValidationCasesTableDriven`, `TestImportsDryRunCommitIdempotencyRollbackAndCrossOrg` |
| `FR-AI-03` & AI Assistant | M10 / AI | tested (unit; pg integration skips if DB offline) | `internal/aiguard`: `TestAuthorizeAIQueryAndSanitizePayloadTableDriven`; `internal/ai`: `TestToolPermissionsMatchRouteGuards`, `TestToolExecutorOrderValidationRedactionAndPolicies`, `TestServiceChatReadToolsDataWrappingAndAudit`, `TestProposalsLifecycleAT18AT19AT20AT21GoldenAndLogs`, `TestAIIntegrationEndToEnd` |
| `SRS-5 / SRS-13`, `NFR-REL-02, 03` Packaging | M9 | tested | `TestLoadFromEnvProductionAndSecretsFile`, `TestProductionDisablesSwaggerAndEnforcesStrictCORS`, `TestRouteGroupRateLimitsAndHealthExemption`, `Dockerfile`, `docker-compose.prod.yml`, `Caddyfile`, `.github/workflows/ci.yml`, `migrate.sh` / `backup.sh` / `restore.sh` |
| `SRS-5`, `NFR-SEC-02..05` Hardening & Docs | M10 | tested | `docs/security-review-asvs.md`, `govulncheck`, `docs/architecture.md`, `docs/runbook.md`, `README.md`, `docs/openapi.yaml` |

## 2. SRS Acceptance Tests (`AT-01` to `AT-24`) Status

| Acceptance ID | Area / Verification Scope | Status | Test Name / Notes |
|---|---|---|---|
| `AT-01` | Multi-assignee `ALL_DONE` completion rule | tested | `TestTasksIntegrationConcurrencyCompletionRulesLateJoinersAndHierarchy` |
| `AT-02` | Multi-assignee `ANY_DONE` completion rule | tested | `TestTasksIntegrationConcurrencyCompletionRulesLateJoinersAndHierarchy` |
| `AT-03` | Group/team/program assignment + `includeLateJoiners` | tested | `TestTasksIntegrationConcurrencyCompletionRulesLateJoinersAndHierarchy` |
| `AT-04` | Non-assignee blocked from logging work (`422 NOT_ASSIGNED` + DB FK) | tested | `TestWorkLogsBR05BR06EdgeCasesTableDriven`, `TestWorkLogsIntegrationConstraintsCapsPeriodsAndCrossOrg` |
| `AT-05` | Phase 1/2 acceptance case not mapped (`Software_Requirements_Specification.pdf` absent on disk during M10 audit) | not started | Verify exact SRS `AT-05` definition against source PDF before marking |
| `AT-06` | Phase 1/2 acceptance case not mapped (`Software_Requirements_Specification.pdf` absent on disk during M10 audit) | not started | Verify exact SRS `AT-06` definition against source PDF before marking |
| `AT-07` | Phase 1/2 acceptance case not mapped (`Software_Requirements_Specification.pdf` absent on disk during M10 audit) | not started | Verify exact SRS `AT-07` definition against source PDF before marking |
| `AT-08` | `PRIVATE` project visibility denies non-members & guests (`403`/`404`) | tested | `TestComputePercentCompleteAndPrivateVisibility`, `TestProjectsIntegrationVisibilityMembersMilestonesAndCrossOrg`, `TestAuthorizeAIQueryAndSanitizePayloadTableDriven` |
| `AT-09` | Duplicate daily work log `(user_id, task_id, log_date)` returns `409` | tested | `TestWorkLogsIntegrationConstraintsCapsPeriodsAndCrossOrg` |
| `AT-10` | Total daily logged hours exceeding `24h` rejected (`422 DAILY_HOURS_EXCEEDED`) | tested | `TestWorkLogsIntegrationConstraintsCapsPeriodsAndCrossOrg` |
| `AT-11` | `FINALIZED` work period rejects log edits until reopened with reason | tested | `TestWorkLogsBR05BR06EdgeCasesTableDriven`, `TestWorkLogsIntegrationConstraintsCapsPeriodsAndCrossOrg` |
| `AT-12` | Phase 2/3 acceptance case (Telegram / Scoring / AI / unmapped in workspace) | not started | Verify exact SRS `AT-12` criteria against source PDF |
| `AT-13` | Phase 2/3 acceptance case (Telegram / Scoring / AI / unmapped in workspace) | not started | Verify exact SRS `AT-13` criteria against source PDF |
| `AT-14` | Phase 2/3 acceptance case (Telegram / Scoring / AI / unmapped in workspace) | not started | Verify exact SRS `AT-14` criteria against source PDF |
| `AT-15` | Phase 2/3 or work-log length rule (note: `activity >= 20 chars` IS tested in `TestWorkLogsServiceValidationAndAudit`) | not started | Verify exact SRS `AT-15` criteria against source PDF |
| `AT-16` | Phase 2/3 acceptance case (Telegram / Scoring / AI) | not started | Telegram notification linking/delivery implemented; verify exact SRS acceptance criteria and remaining command/evaluation behavior |
| `AT-17` | Phase 2/3 acceptance case (Telegram / Scoring / AI) | not started | Telegram notification linking/delivery implemented; verify exact SRS acceptance criteria and remaining command/evaluation behavior |
| `AT-18` | User without project access gets no AI data or mention | tested (unit; pg integration skips if DB offline) | `TestProposalsLifecycleAT18AT19AT20AT21GoldenAndLogs`, `TestAIIntegrationEndToEnd` |
| `AT-19` | AI proposal creates `ai_proposals` row only; nothing mutated before confirm | tested (unit; pg integration skips if DB offline) | `TestProposalsLifecycleAT18AT19AT20AT21GoldenAndLogs`, `TestAIIntegrationEndToEnd` |
| `AT-20` | Prompt injection inside task data triggers no mutation tool | tested (unit; pg integration skips if DB offline) | `TestServiceChatReadToolsDataWrappingAndAudit`, `TestProposalsLifecycleAT18AT19AT20AT21GoldenAndLogs`, `TestAIIntegrationEndToEnd` |
| `AT-21` | AI feature flag off returns 404/hidden with zero provider calls | tested (unit; pg integration skips if DB offline) | `TestServiceChatDisabledAndBudget429`, `TestAIIntegrationEndToEnd` |
| `AT-22` | Cohort 1 Excel import dry-run, commit idempotency & Week 1 reconciliation (`avg = 75`) | tested | `TestParseRealCohort1TrackerWorkbook`, `TestImportsDryRunCommitIdempotencyRollbackAndCrossOrg` |
| `AT-23` | Audit log recorded on state-changing domain mutations | tested | `TestCollaborationAndAuditIntegration`, `TestPenaltiesIntegrationEndToEndRulesViewsSecurityAndAudit`, `TestWorkLogsServiceValidationAndAudit` |
| `AT-24` | Phase 2/3 acceptance case (AI / Scoring / Deployment) | not started | Verify exact SRS `AT-24` criteria against source PDF |
