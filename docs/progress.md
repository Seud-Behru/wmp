# WMP Part 2 / Part 3 Implementation Progress

| SRS ID | Milestone | Status | Test Name |
|---|---|---|---|
| `FR-RBAC-01` | M1 | tested | `TestRBACIntegrationAllRolesPermissionsAndCrossOrgIsolation` |
| `FR-RBAC-02` | M1 | tested | `TestCanTableDrivenDenyByDefaultAndScopes` |
| `FR-RBAC-03` | M1 | tested | `TestCanTableDrivenDenyByDefaultAndScopes` |
| `FR-RBAC-04` | M1 | tested | `TestCanTableDrivenDenyByDefaultAndScopes`, `TestRBACIntegrationAllRolesPermissionsAndCrossOrgIsolation` |
| `FR-RBAC-05` | M3 | tested | `TestCreateProjectValidationTableDriven`, `TestComputePercentCompleteAndPrivateVisibility`, `TestProjectsIntegrationVisibilityMembersMilestonesAndCrossOrg` |
| `FR-RBAC-06` | M1 | tested | `TestCanTableDrivenDenyByDefaultAndScopes` |
| `BR-01` | M1 | tested | `TestRBACIntegrationAllRolesPermissionsAndCrossOrgIsolation` |
| `FR-ORG-02` | M2 | tested | `TestDepartmentTreeValidationTableDriven`, `TestOrgCRUDMembersDirectoryPaginationAndCrossOrgIsolation` |
| `FR-ORG-03` | M2 | tested | `TestOrgCRUDMembersDirectoryPaginationAndCrossOrgIsolation` |
| `FR-ORG-06` | M2 | tested | `TestOrgCRUDMembersDirectoryPaginationAndCrossOrgIsolation` |
| `FR-ORG-07` | M2 | tested | `TestProgramValidationTableDriven`, `TestOrgCRUDMembersDirectoryPaginationAndCrossOrgIsolation` |
| `FR-ORG-08` | M2 | tested | `TestDeactivateUserRules`, `TestOrgCRUDMembersDirectoryPaginationAndCrossOrgIsolation` |
| `FR-ORG-12` | M2 | tested | `TestOrgCRUDMembersDirectoryPaginationAndCrossOrgIsolation` |
| `FR-GEN-01` | M2 | tested | `TestParseListParamsAllowListAndBounds` |
| `FR-PRJ-01..05, 10` | M3 | tested | `TestCreateProjectValidationTableDriven`, `TestComputePercentCompleteAndPrivateVisibility`, `TestProjectsIntegrationVisibilityMembersMilestonesAndCrossOrg` |
| `AT-08` | M3 | tested | `TestComputePercentCompleteAndPrivateVisibility`, `TestProjectsIntegrationVisibilityMembersMilestonesAndCrossOrg` |
| `FR-TSK-01..06, 08, 10, 13, 14, 17, 18` | M4 | tested | `TestTaskServiceValidationAndOptimisticConcurrency`, `TestTasksIntegrationConcurrencyCompletionRulesLateJoinersAndHierarchy` |
| `BR-02..04, BR-11` | M4 | tested | `TestComputeOverallTaskStatusTableDriven`, `TestComputeAssigneeProgressMeanTableDriven`, `TestComputeSubtaskWeightedProgressTableDriven`, `TestIsTaskOverdueAddisAbabaTimezone`, `TestTasksIntegrationConcurrencyCompletionRulesLateJoinersAndHierarchy` |
| `AT-01..03` | M4 | tested | `TestTasksIntegrationConcurrencyCompletionRulesLateJoinersAndHierarchy` |
| `PENALTY-01` (Migration `008` + `completed_at`) | Penalty Step 1 | tested | `TestPenaltiesIntegrationEndToEndRulesViewsSecurityAndAudit` |
| `PENALTY-02` (Models & PostgreSQL store) | Penalty Step 2 | tested | `TestPenaltiesIntegrationEndToEndRulesViewsSecurityAndAudit` |
| `PENALTY-03` (Service, scheduler & tasks hook) | Penalty Step 3 | tested | `TestComputeDaysLateAndGracePeriodTableDriven`, `TestComputePenaltyAmountTableDriven`, `TestMaskPenaltyForUserVisibilityTableDriven`, `TestPenaltyServiceValidationAndAudit` |
| `PENALTY-04` (Routes, Swagger & full test suite) | Penalty Step 4 | tested | `TestSystemAndSwaggerRoutes`, `TestPenaltyServiceValidationAndAudit`, `TestPenaltiesIntegrationEndToEndRulesViewsSecurityAndAudit` |
| `FR-LOG-01..06`, `BR-05` | M5 | tested | `TestQuarterHourAndLogDateValidationTableDriven`, `TestComputeMissingWorkDaysTableDriven`, `TestWorkLogsServiceValidationAndAudit`, `TestWorkLogsIntegrationConstraintsCapsPeriodsAndCrossOrg` |
| `AT-04`, `AT-09..11` | M5 | tested | `TestWorkLogsIntegrationConstraintsCapsPeriodsAndCrossOrg` |
| `FR-AUD-01..03`, `FR-COL-01, 02`, `FR-DSH-01, 04` | M6 | tested | `TestParseMentionEmailsTableDriven`, `TestCollaborationServiceValidationAndAudit`, `TestDashboardsKPIHelpersTableDriven`, `TestCollaborationAndAuditIntegration`, `TestDashboardsIntegrationPersonalAndProjectKPIs` |
| `AT-23` | M6 | tested | `TestCollaborationAndAuditIntegration` |
| `FR-NTF-01..07`, `BR-12` | M7 | tested | `TestComputeBackoffAndQuietHoursTableDriven`, `TestNotificationPrefsSecurityLockedAndWorkerRetry`, `TestNotificationsOutboxWorkerPrefsAndHooksIntegration` |
| `FR-IMP-01, 02, 04, 05`, `FR-EVL-14`, `AT-22` | M8 | tested | `TestParseRealCohort1TrackerWorkbook`, `TestParseWorkbookValidationCasesTableDriven`, `TestImportsDryRunCommitIdempotencyRollbackAndCrossOrg` |
| `SRS-5 / SRS-13`, `NFR-REL-02, 03` Packaging | M9 | tested | `TestLoadFromEnvProductionAndSecretsFile`, `TestProductionDisablesSwaggerAndEnforcesStrictCORS` + Dockerfile, `docker-compose.prod.yml`, `Caddyfile`, `.github/workflows/ci.yml`, `migrate.sh`/`backup.sh`/`restore.sh` |
| `SRS-5 / SRS-12` Hardening & docs | M10 | not started | Planned: coverage push, AT-01..AT-24 audit, OWASP ASVS review, runbook & architecture docs |
| `NFR` Email on SMTP-blocked hosts | Ops | delivered | `BrevoMailer` HTTPS provider (`MAIL_PROVIDER=brevo`); unit tests with httptest |
