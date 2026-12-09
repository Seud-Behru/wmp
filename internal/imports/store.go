package imports

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store interface {
	CreateDryRunBatch(ctx context.Context, orgID, actorID, filename, sha256Hex string, mapping map[string]string, parsed *ParsedWorkbook, report ValidationReport, now time.Time) (*ImportBatch, error)
	GetBatch(ctx context.Context, orgID, id string) (*ImportBatch, error)
	CommitBatch(ctx context.Context, orgID, actorID, id string, now time.Time) (*ImportBatch, error)
	RollbackBatch(ctx context.Context, orgID, actorID, id string, now time.Time) (*ImportBatch, error)
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) CreateDryRunBatch(
	ctx context.Context,
	orgID, actorID, filename, sha256Hex string,
	mapping map[string]string,
	parsed *ParsedWorkbook,
	report ValidationReport,
	now time.Time,
) (*ImportBatch, error) {
	mapJSON, _ := json.Marshal(mapping)
	parsedJSON, _ := json.Marshal(parsed)
	valJSON, _ := json.Marshal(report)

	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO import_batches (
			org_id, uploaded_by, source_filename, file_sha256, status,
			mapping_config, parsed_payload, validation_report, created_at
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, 'DRY_RUN', $5::jsonb, $6::jsonb, $7::jsonb, $8)
		RETURNING id::text
	`, orgID, actorID, filename, sha256Hex, mapJSON, parsedJSON, valJSON, now).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create import dry run: %w", err)
	}
	return s.GetBatch(ctx, orgID, id)
}

func (s *PostgresStore) GetBatch(ctx context.Context, orgID, id string) (*ImportBatch, error) {
	var b ImportBatch
	var mapRaw, valRaw, recRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, uploaded_by::text, source_filename, file_sha256, status,
		       mapping_config, validation_report, reconciliation_report, created_at, committed_at, rolled_back_at
		FROM import_batches
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, id, orgID).Scan(
		&b.ID, &b.OrgID, &b.UploadedBy, &b.SourceFilename, &b.FileSHA256, &b.Status,
		&mapRaw, &valRaw, &recRaw, &b.CreatedAt, &b.CommittedAt, &b.RolledBackAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(mapRaw, &b.MappingConfig)
	_ = json.Unmarshal(valRaw, &b.ValidationReport)
	if len(recRaw) > 0 && string(recRaw) != "{}" && string(recRaw) != "null" {
		var rec ReconciliationReport
		if json.Unmarshal(recRaw, &rec) == nil {
			b.ReconciliationReport = &rec
		}
	}
	return &b, nil
}

// CommitBatch executes the validated import inside one PostgreSQL transaction using idempotency keys
// so re-running never creates duplicate users, projects, tasks, logs, or scores (FR-IMP-05, NFR-DAT-02).
func (s *PostgresStore) CommitBatch(ctx context.Context, orgID, actorID, id string, now time.Time) (*ImportBatch, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	var parsedRaw, valRaw []byte
	err = tx.QueryRow(ctx, `
		SELECT status, parsed_payload, validation_report
		FROM import_batches
		WHERE id = $1::uuid AND org_id = $2::uuid
		FOR UPDATE
	`, id, orgID).Scan(&status, &parsedRaw, &valRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if status != StatusDryRun {
		return nil, NewConflictError("INVALID_BATCH_STATE", fmt.Sprintf("Cannot commit batch in status %s.", status))
	}

	var valRep ValidationReport
	_ = json.Unmarshal(valRaw, &valRep)
	if !valRep.Valid {
		return nil, NewValidationError("Cannot commit import batch while dry-run validation has errors.")
	}

	var wb ParsedWorkbook
	if err := json.Unmarshal(parsedRaw, &wb); err != nil {
		return nil, fmt.Errorf("decode parsed workbook: %w", err)
	}

	created := CreatedIDs{}
	committedCounts := map[string]int{}
	reusedCounts := map[string]int{}

	lookupIdem := func(entityType, extKey string) (string, bool, error) {
		var tid string
		err := tx.QueryRow(ctx, `
			SELECT target_id::text FROM import_idempotency_keys
			WHERE org_id = $1::uuid AND entity_type = $2 AND external_key = $3
		`, orgID, entityType, extKey).Scan(&tid)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return tid, true, nil
	}
	saveIdem := func(entityType, extKey, targetID string) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO import_idempotency_keys (org_id, entity_type, external_key, target_id, batch_id, created_at)
			VALUES ($1::uuid, $2, $3, $4::uuid, $5::uuid, $6)
			ON CONFLICT DO NOTHING
		`, orgID, entityType, extKey, targetID, id, now)
		return err
	}

	// 1. Project categories
	catIDByName := map[string]string{}
	for _, cat := range wb.Categories {
		var cid string
		err := tx.QueryRow(ctx, `
			SELECT id::text FROM project_categories WHERE org_id = $1::uuid AND lower(name) = lower($2)
		`, orgID, cat).Scan(&cid)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, `
				INSERT INTO project_categories (org_id, name, description, created_at)
				VALUES ($1::uuid, $2, 'Imported from Cohort 1 tracker', $3)
				RETURNING id::text
			`, orgID, cat, now).Scan(&cid); err != nil {
				return nil, err
			}
			created.Categories = append(created.Categories, cid)
		} else if err != nil {
			return nil, err
		}
		catIDByName[cat] = cid
	}

	// 2. Group 'Interns' & Program 'Cohort 1' (SRS 11.1)
	var internsGroupID string
	err = tx.QueryRow(ctx, `SELECT id::text FROM groups WHERE org_id = $1::uuid AND lower(name) = 'interns' AND archived_at IS NULL`, orgID).Scan(&internsGroupID)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.QueryRow(ctx, `
			INSERT INTO groups (org_id, name, description, created_at, updated_at)
			VALUES ($1::uuid, 'Interns', 'Cohort 1 Interns group', $2, $2)
			RETURNING id::text
		`, orgID, now).Scan(&internsGroupID); err != nil {
			return nil, err
		}
		created.Groups = append(created.Groups, internsGroupID)
	} else if err != nil {
		return nil, err
	}

	var cohortProgramID string
	err = tx.QueryRow(ctx, `SELECT id::text FROM programs WHERE org_id = $1::uuid AND lower(name) = 'cohort 1' AND archived_at IS NULL`, orgID).Scan(&cohortProgramID)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.QueryRow(ctx, `
			INSERT INTO programs (org_id, name, description, start_date, end_date, status, created_at, updated_at)
			VALUES ($1::uuid, 'Cohort 1', 'Simbatech Intern Training Cohort 1', '2026-11-16', '2027-02-05', 'ACTIVE', $2, $2)
			RETURNING id::text
		`, orgID, now).Scan(&cohortProgramID); err != nil {
			return nil, err
		}
		created.Programs = append(created.Programs, cohortProgramID)
	} else if err != nil {
		return nil, err
	}

	// 3. Interns -> users (status INVITED, password_hash NULL) + MEMBER role + Interns group + Cohort 1 program
	userIDByEmail := map[string]string{}
	for _, in := range wb.Interns {
		var uid string
		err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE org_id = $1::uuid AND lower(email) = lower($2)`, orgID, in.Email).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, `
				INSERT INTO users (org_id, email, full_name, password_hash, status, job_title, created_at, updated_at)
				VALUES ($1::uuid, $2, $3, NULL, 'INVITED', $4, $5, $5)
				RETURNING id::text
			`, orgID, in.Email, in.FullName, "Intern - "+in.Track, now).Scan(&uid); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
				SELECT $1::uuid, $2::uuid, id, 'ORGANIZATION' FROM roles WHERE is_system = true AND name = 'MEMBER'
				ON CONFLICT DO NOTHING
			`, orgID, uid); err != nil {
				return nil, err
			}
			created.Users = append(created.Users, uid)
			committedCounts["interns"]++
		} else if err != nil {
			return nil, err
		} else {
			reusedCounts["interns"]++
		}
		userIDByEmail[in.Email] = uid
		_ = saveIdem("intern", in.Email, uid)

		_, _ = tx.Exec(ctx, `INSERT INTO group_members (org_id, group_id, user_id, added_at) VALUES ($1::uuid, $2::uuid, $3::uuid, $4) ON CONFLICT DO NOTHING`, orgID, internsGroupID, uid, now)
		_, _ = tx.Exec(ctx, `INSERT INTO program_members (org_id, program_id, user_id, added_at) VALUES ($1::uuid, $2::uuid, $3::uuid, $4) ON CONFLICT DO NOTHING`, orgID, cohortProgramID, uid, now)
	}

	// 4. Projects (P001..P006)
	projIDByKey := map[string]string{}
	for _, p := range wb.Projects {
		var pid string
		err := tx.QueryRow(ctx, `SELECT id::text FROM projects WHERE org_id = $1::uuid AND upper(key) = upper($2)`, orgID, p.Key).Scan(&pid)
		if errors.Is(err, pgx.ErrNoRows) {
			var catPtr *string
			if cid, ok := catIDByName[p.Category]; ok {
				catPtr = &cid
			}
			if err := tx.QueryRow(ctx, `
				INSERT INTO projects (org_id, key, name, category_id, owner_id, visibility, status, created_at, updated_at)
				VALUES ($1::uuid, $2, $3, $4::uuid, $5::uuid, $6, 'ACTIVE', $7, $7)
				RETURNING id::text
			`, orgID, p.Key, p.Name, catPtr, actorID, p.Visibility, now).Scan(&pid); err != nil {
				return nil, err
			}
			created.Projects = append(created.Projects, pid)
			committedCounts["projects"]++
		} else if err != nil {
			return nil, err
		} else {
			reusedCounts["projects"]++
		}
		projIDByKey[p.Key] = pid
		_ = saveIdem("project", p.Key, pid)
	}

	// 5. Tasks + task_assignees
	taskIDByCode := map[string]string{}
	for _, t := range wb.Tasks {
		if existingTID, found, err := lookupIdem("task", t.Code); err != nil {
			return nil, err
		} else if found {
			taskIDByCode[t.Code] = existingTID
			reusedCounts["tasks"]++
			continue
		}

		pid := projIDByKey[t.ProjectKey]
		var seq int
		if err := tx.QueryRow(ctx, `
			INSERT INTO project_counters (org_id, project_id, last_seq)
			VALUES ($1::uuid, $2::uuid, 1)
			ON CONFLICT (project_id) DO UPDATE SET last_seq = project_counters.last_seq + 1
			RETURNING last_seq
		`, orgID, pid).Scan(&seq); err != nil {
			return nil, err
		}
		var dueArg *string
		if t.DueDate != "" {
			d := t.DueDate
			dueArg = &d
		}
		assignMode := "SELECTED"
		var srcRef *string
		if t.AssignMode == "ALL" {
			assignMode = "GROUP"
			srcRef = &internsGroupID
		}

		var tid string
		if err := tx.QueryRow(ctx, `
			INSERT INTO tasks (org_id, project_id, seq, title, priority, status, due_date, assign_mode, source_ref_id, created_by, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::date, $8, $9::uuid, $10::uuid, $11, $11)
			RETURNING id::text
		`, orgID, pid, seq, t.Title, t.Priority, t.Status, dueArg, assignMode, srcRef, actorID, now).Scan(&tid); err != nil {
			return nil, err
		}

		srcLabel := "SELECTED"
		if t.AssignMode == "ALL" {
			srcLabel = "GROUP"
		}
		for _, email := range t.Assignees {
			uid := userIDByEmail[email]
			if uid == "" {
				continue
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO task_assignees (org_id, task_id, user_id, source, created_at, updated_at)
				VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $5)
				ON CONFLICT (task_id, user_id) DO NOTHING
			`, orgID, tid, uid, srcLabel, now); err != nil {
				return nil, err
			}
		}

		created.Tasks = append(created.Tasks, tid)
		committedCounts["tasks"]++
		taskIDByCode[t.Code] = tid
		_ = saveIdem("task", t.Code, tid)
	}

	// 6. Daily Logs (work_logs, BR-05 enforced by DB FK)
	hoursSum := 0.0
	for _, l := range wb.DailyLogs {
		uid := userIDByEmail[l.InternEmail]
		tid := taskIDByCode[l.TaskCode]
		var wlID string
		err := tx.QueryRow(ctx, `
			SELECT id::text FROM work_logs WHERE org_id = $1::uuid AND user_id = $2::uuid AND task_id = $3::uuid AND log_date = $4::date
		`, orgID, uid, tid, l.LogDate).Scan(&wlID)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, `
				INSERT INTO work_logs (org_id, task_id, user_id, log_date, activity, hours, status, blockers, created_at, updated_at)
				VALUES ($1::uuid, $2::uuid, $3::uuid, $4::date, $5, $6, $7, $8, $9, $9)
				RETURNING id::text
			`, orgID, tid, uid, l.LogDate, l.Activity, l.Hours, l.Status, l.Blockers, now).Scan(&wlID); err != nil {
				return nil, err
			}
			created.WorkLogs = append(created.WorkLogs, wlID)
			committedCounts["dailyLogs"]++
		} else if err != nil {
			return nil, err
		} else {
			reusedCounts["dailyLogs"]++
		}
		hoursSum += l.Hours
	}

	// 7. Daily Scoring (is_estimated = false)
	const dailyModelID = "00000000-0000-0000-0000-000000000201"
	dailyScoreSum := 0.0
	for _, sc := range wb.DailyScores {
		uid := userIDByEmail[sc.InternEmail]
		tid := taskIDByCode[sc.TaskCode]
		var seID string
		err := tx.QueryRow(ctx, `
			SELECT id::text FROM score_entries
			WHERE model_id = $1::uuid AND task_id = $2::uuid AND user_id = $3::uuid AND score_date = $4::date
		`, dailyModelID, tid, uid, sc.ScoreDate).Scan(&seID)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, `
				INSERT INTO score_entries (org_id, model_id, task_id, user_id, score_date, score, remark, is_estimated, scored_by, created_at, updated_at)
				VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::date, $6, $7, false, $8::uuid, $9, $9)
				RETURNING id::text
			`, orgID, dailyModelID, tid, uid, sc.ScoreDate, sc.Score, sc.Remark, actorID, now).Scan(&seID); err != nil {
				return nil, err
			}
			created.ScoreEntries = append(created.ScoreEntries, seID)
			committedCounts["dailyScores"]++
		} else if err != nil {
			return nil, err
		} else {
			reusedCounts["dailyScores"]++
		}
		dailyScoreSum += sc.Score
	}

	// 8. Week 1 Report (is_estimated = true per FR-EVL-14; AT-22 reconciliation avg 75)
	const rubricModelID = "00000000-0000-0000-0000-000000000202"
	w1Sum := 0.0
	w1Count := 0
	for _, w1 := range wb.Week1Reports {
		uid := userIDByEmail[w1.InternEmail]
		tid := taskIDByCode[w1.TaskCode]
		var seID string
		err := tx.QueryRow(ctx, `
			SELECT id::text FROM score_entries
			WHERE model_id = $1::uuid AND task_id = $2::uuid AND user_id = $3::uuid AND score_date = $4::date
		`, rubricModelID, tid, uid, w1.WeekDate).Scan(&seID)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, `
				INSERT INTO score_entries (org_id, model_id, task_id, user_id, score_date, score, remark, is_estimated, scored_by, created_at, updated_at)
				VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::date, $6, $7, $8, $9::uuid, $10, $10)
				RETURNING id::text
			`, orgID, rubricModelID, tid, uid, w1.WeekDate, w1.WeeklyTotal, w1.Notes, w1.IsEstimated, actorID, now).Scan(&seID); err != nil {
				return nil, err
			}
			created.ScoreEntries = append(created.ScoreEntries, seID)
			committedCounts["week1Reports"]++
		} else if err != nil {
			return nil, err
		} else {
			reusedCounts["week1Reports"]++
		}
		w1Sum += w1.WeeklyTotal
		w1Count++
	}

	// 9. Presentation Assessment
	if len(wb.PresentationRows) > 0 {
		first := wb.PresentationRows[0]
		var tplID string
		err := tx.QueryRow(ctx, `SELECT id::text FROM assessment_templates WHERE org_id = $1::uuid AND lower(name) = lower($2)`, orgID, first.TemplateName).Scan(&tplID)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, `
				INSERT INTO assessment_templates (org_id, name, max_total, created_at)
				VALUES ($1::uuid, $2, 100, $3) RETURNING id::text
			`, orgID, first.TemplateName, now).Scan(&tplID); err != nil {
				return nil, err
			}
			created.AssessmentTemplates = append(created.AssessmentTemplates, tplID)
		} else if err != nil {
			return nil, err
		}

		assessKey := first.Title + "|" + first.Date
		assessID, foundAssess, err := lookupIdem("assessment", assessKey)
		if err != nil {
			return nil, err
		}
		if !foundAssess {
			if err := tx.QueryRow(ctx, `
				INSERT INTO assessments (org_id, template_id, title, assessment_date, status, created_by, created_at)
				VALUES ($1::uuid, $2::uuid, $3, $4::date, 'COMPLETED', $5::uuid, $6) RETURNING id::text
			`, orgID, tplID, first.Title, first.Date, actorID, now).Scan(&assessID); err != nil {
				return nil, err
			}
			created.Assessments = append(created.Assessments, assessID)
			_ = saveIdem("assessment", assessKey, assessID)
		}

		for _, pr := range wb.PresentationRows {
			uid := userIDByEmail[pr.InternEmail]
			_, _ = tx.Exec(ctx, `
				INSERT INTO assessment_participants (org_id, assessment_id, user_id, topic)
				VALUES ($1::uuid, $2::uuid, $3::uuid, $4) ON CONFLICT DO NOTHING
			`, orgID, assessID, uid, pr.Topic)

			var asID string
			err := tx.QueryRow(ctx, `SELECT id::text FROM assessment_scores WHERE assessment_id = $1::uuid AND user_id = $2::uuid`, assessID, uid).Scan(&asID)
			if errors.Is(err, pgx.ErrNoRows) {
				critJSON, _ := json.Marshal(pr.CriteriaScores)
				if err := tx.QueryRow(ctx, `
					INSERT INTO assessment_scores (org_id, assessment_id, user_id, evaluator_id, criteria_scores, total_score, remark, is_estimated, created_at)
					VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::jsonb, $6, $7, false, $8)
					RETURNING id::text
				`, orgID, assessID, uid, actorID, critJSON, pr.TotalScore, pr.Remark, now).Scan(&asID); err != nil {
					return nil, err
				}
				created.AssessmentScores = append(created.AssessmentScores, asID)
				committedCounts["presentationScores"]++
			} else if err != nil {
				return nil, err
			} else {
				reusedCounts["presentationScores"]++
			}
		}
	}

	w1Avg := 0.0
	if w1Count > 0 {
		w1Avg = math.Round((w1Sum/float64(w1Count))*100) / 100
	}

	rec := ReconciliationReport{
		SourceCounts:               wb.SourceCounts,
		CommittedCounts:            committedCounts,
		ReusedCounts:               reusedCounts,
		SourceHoursSum:             math.Round(wb.SourceHoursSum*100) / 100,
		CommittedHoursSum:          math.Round(hoursSum*100) / 100,
		SourceDailyScoreSum:        math.Round(wb.SourceDailySum*100) / 100,
		CommittedDailyScoreSum:     math.Round(dailyScoreSum*100) / 100,
		SourceWeek1GroupAverage:    wb.SourceWeek1Avg,
		CommittedWeek1GroupAverage: w1Avg,
		Matched:                    math.Abs(wb.SourceWeek1Avg-w1Avg) < 1e-6 && math.Abs(wb.SourceHoursSum-hoursSum) < 1e-6 && math.Abs(wb.SourceDailySum-dailyScoreSum) < 1e-6,
	}

	createdJSON, _ := json.Marshal(created)
	recJSON, _ := json.Marshal(rec)
	if _, err := tx.Exec(ctx, `
		UPDATE import_batches
		SET status = 'COMMITTED', created_ids = $3::jsonb, reconciliation_report = $4::jsonb, committed_at = $5
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, id, orgID, createdJSON, recJSON, now); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetBatch(ctx, orgID, id)
}

// RollbackBatch reverts strictly untouched entities created by batch_id, refusing if post-import logs or scores exist (NFR-DAT-03).
func (s *PostgresStore) RollbackBatch(ctx context.Context, orgID, actorID, id string, now time.Time) (*ImportBatch, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	var createdRaw []byte
	err = tx.QueryRow(ctx, `
		SELECT status, created_ids FROM import_batches
		WHERE id = $1::uuid AND org_id = $2::uuid
		FOR UPDATE
	`, id, orgID).Scan(&status, &createdRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if status != StatusCommitted {
		return nil, NewConflictError("INVALID_BATCH_STATE", fmt.Sprintf("Cannot roll back batch in status %s.", status))
	}

	var c CreatedIDs
	_ = json.Unmarshal(createdRaw, &c)

	// Guard against erasing post-import logs or scores created after commit (NFR-DAT-03)
	if len(c.Tasks) > 0 {
		var extraLogs, extraScores int
		_ = tx.QueryRow(ctx, `
			SELECT count(*) FROM work_logs
			WHERE org_id = $1::uuid AND task_id = ANY($2::uuid[]) AND NOT (id = ANY($3::uuid[]))
		`, orgID, c.Tasks, nonNilUUIDs(c.WorkLogs)).Scan(&extraLogs)
		_ = tx.QueryRow(ctx, `
			SELECT count(*) FROM score_entries
			WHERE org_id = $1::uuid AND task_id = ANY($2::uuid[]) AND NOT (id = ANY($3::uuid[]))
		`, orgID, c.Tasks, nonNilUUIDs(c.ScoreEntries)).Scan(&extraScores)
		if extraLogs > 0 || extraScores > 0 {
			return nil, NewConflictError("POST_IMPORT_HISTORY_EXISTS", "Cannot roll back import batch because post-import work logs or scores exist on imported tasks.")
		}
	}

	if len(c.AssessmentScores) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM assessment_scores WHERE id = ANY($1::uuid[])`, c.AssessmentScores)
	}
	if len(c.Assessments) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM assessment_participants WHERE assessment_id = ANY($1::uuid[])`, c.Assessments)
		_, _ = tx.Exec(ctx, `DELETE FROM assessments WHERE id = ANY($1::uuid[])`, c.Assessments)
	}
	if len(c.AssessmentTemplates) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM assessment_templates WHERE id = ANY($1::uuid[])`, c.AssessmentTemplates)
	}
	if len(c.ScoreEntries) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM score_entries WHERE id = ANY($1::uuid[])`, c.ScoreEntries)
	}
	if len(c.WorkLogs) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM work_logs WHERE id = ANY($1::uuid[])`, c.WorkLogs)
	}
	if len(c.Tasks) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM task_assignees WHERE task_id = ANY($1::uuid[])`, c.Tasks)
		_, _ = tx.Exec(ctx, `DELETE FROM tasks WHERE id = ANY($1::uuid[])`, c.Tasks)
	}
	if len(c.Projects) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM project_counters WHERE project_id = ANY($1::uuid[])`, c.Projects)
		_, _ = tx.Exec(ctx, `DELETE FROM projects WHERE id = ANY($1::uuid[])`, c.Projects)
	}
	if len(c.Categories) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM project_categories WHERE id = ANY($1::uuid[])`, c.Categories)
	}
	if len(c.Programs) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM program_members WHERE program_id = ANY($1::uuid[])`, c.Programs)
		_, _ = tx.Exec(ctx, `DELETE FROM programs WHERE id = ANY($1::uuid[])`, c.Programs)
	}
	if len(c.Groups) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM group_members WHERE group_id = ANY($1::uuid[])`, c.Groups)
		_, _ = tx.Exec(ctx, `DELETE FROM groups WHERE id = ANY($1::uuid[])`, c.Groups)
	}
	if len(c.Users) > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM user_roles WHERE user_id = ANY($1::uuid[])`, c.Users)
		_, _ = tx.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::uuid[])`, c.Users)
	}

	_, _ = tx.Exec(ctx, `DELETE FROM import_idempotency_keys WHERE batch_id = $1::uuid`, id)
	if _, err := tx.Exec(ctx, `
		UPDATE import_batches SET status = 'ROLLED_BACK', rolled_back_at = $3
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, id, orgID, now); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetBatch(ctx, orgID, id)
}

func nonNilUUIDs(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}
