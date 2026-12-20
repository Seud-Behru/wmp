package evaluations

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func connectEvaluationPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://wmp:simba-tech@127.0.0.1:5433/wmp?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("skipping evaluation integration test: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("skipping evaluation integration test (unreachable): %v", err)
	}
	var migrated bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.evaluation_period_states') IS NOT NULL`).Scan(&migrated); err != nil || !migrated {
		pool.Close()
		t.Skip("skipping evaluation integration test: migration 021_evaluations is not applied")
	}
	return pool
}

type evaluationFixture struct {
	orgID, userID, actorID string
	taskID, secondTaskID   string
	modelID, otherOrgID    string
}

func createEvaluationFixture(t *testing.T, pool *pgxpool.Pool) evaluationFixture {
	t.Helper()
	ctx := context.Background()
	var f evaluationFixture
	var err error
	if err = pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("EvalOrg-%d", time.Now().UnixNano())).Scan(&f.orgID); err != nil {
		t.Fatalf("insert org: %v", err)
	}
	if err = pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("EvalOtherOrg-%d", time.Now().UnixNano())).Scan(&f.otherOrgID); err != nil {
		t.Fatalf("insert other org: %v", err)
	}
	createUser := func(orgID, email string) string {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO users (org_id, email, full_name, status) VALUES ($1::uuid, $2, $2, 'ACTIVE') RETURNING id::text`, orgID, email).Scan(&id); err != nil {
			t.Fatalf("insert user: %v", err)
		}
		return id
	}
	f.actorID = createUser(f.orgID, "evaluator@eval.test")
	f.userID = createUser(f.orgID, "member@eval.test")
	otherUser := createUser(f.otherOrgID, "other@eval.test")
	var projectID, otherProjectID string
	if err := pool.QueryRow(ctx, `INSERT INTO projects (org_id, key, name, owner_id) VALUES ($1::uuid, 'EVL', 'Evaluation project', $2::uuid) RETURNING id::text`, f.orgID, f.actorID).Scan(&projectID); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO projects (org_id, key, name, owner_id) VALUES ($1::uuid, 'OTH', 'Other project', $2::uuid) RETURNING id::text`, f.otherOrgID, otherUser).Scan(&otherProjectID); err != nil {
		t.Fatalf("insert other project: %v", err)
	}
	createTask := func(orgID, projectID, userID string, seq int) string {
		var taskID string
		if err := pool.QueryRow(ctx, `INSERT INTO tasks (org_id, project_id, seq, title, created_by) VALUES ($1::uuid, $2::uuid, $4, 'Evaluation task', $3::uuid) RETURNING id::text`, orgID, projectID, userID, seq).Scan(&taskID); err != nil {
			t.Fatalf("insert task: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO task_assignees (org_id, task_id, user_id, source) VALUES ($1::uuid, $2::uuid, $3::uuid, 'ONE')`, orgID, taskID, userID); err != nil {
			t.Fatalf("insert task assignee: %v", err)
		}
		return taskID
	}
	f.taskID = createTask(f.orgID, projectID, f.userID, 1)
	f.secondTaskID = createTask(f.orgID, projectID, f.userID, 2)
	if err := pool.QueryRow(ctx, `SELECT id::text FROM scoring_models WHERE id = '00000000-0000-0000-0000-000000000201'::uuid`).Scan(&f.modelID); err != nil {
		t.Fatalf("load system model: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id IN ($1::uuid, $2::uuid)`, f.orgID, f.otherOrgID)
	})
	return f
}

func TestPostgresScoreUpsertCapsAndTenantIsolation(t *testing.T) {
	pool := connectEvaluationPostgres(t)
	defer pool.Close()
	f := createEvaluationFixture(t, pool)
	store := NewPostgresStore(pool)
	now := time.Now().UTC()
	in := CreateScoreInput{ModelID: f.modelID, TaskID: f.taskID, UserID: f.userID, ScoreDate: "2026-12-20", Score: 14}
	before, first, err := store.UpsertScore(context.Background(), f.orgID, f.actorID, "ORGANIZATION", f.userID, in, f.actorID, now)
	if err != nil {
		t.Fatal(err)
	}
	if before != nil || first.ID == "" || first.Score != 14 {
		t.Fatalf("unexpected first upsert: before=%#v saved=%#v", before, first)
	}
	in.Score = 8
	before, updated, err := store.UpsertScore(context.Background(), f.orgID, f.actorID, "ORGANIZATION", f.userID, in, f.actorID, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if before == nil || updated.ID != first.ID || updated.Score != 8 || !updated.UpdatedAt.After(first.UpdatedAt) {
		t.Fatalf("expected same score entry to update: before=%#v saved=%#v", before, updated)
	}
	in.TaskID, in.Score = f.secondTaskID, 15
	_, capped, err := store.UpsertScore(context.Background(), f.orgID, f.actorID, "ORGANIZATION", f.userID, in, f.actorID, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if capped.Score != 12 {
		t.Fatalf("expected daily cap to clamp 15 to 12, got %v", capped.Score)
	}

	items, err := store.ListScores(context.Background(), f.orgID, f.actorID, "ORGANIZATION", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("expected two scores in tenant, got %d", len(items))
	}
	var otherTask string
	if err := pool.QueryRow(context.Background(), `
		SELECT t.id::text FROM tasks t JOIN task_assignees ta ON ta.task_id = t.id
		WHERE t.org_id = $1::uuid LIMIT 1
	`, f.otherOrgID).Scan(&otherTask); err != nil {
		t.Fatal(err)
	}
	_, _, err = store.UpsertScore(context.Background(), f.orgID, f.actorID, "ORGANIZATION", f.userID,
		CreateScoreInput{ModelID: f.modelID, TaskID: otherTask, UserID: f.userID, ScoreDate: "2026-12-20", Score: 1}, f.actorID, now)
	if err == nil {
		t.Fatal("expected cross-tenant task to be rejected")
	}
}

func TestPostgresScoreValidationAndFinalizedPeriod(t *testing.T) {
	pool := connectEvaluationPostgres(t)
	defer pool.Close()
	f := createEvaluationFixture(t, pool)
	store := NewPostgresStore(pool)
	now := time.Now().UTC()
	in := CreateScoreInput{ModelID: f.modelID, TaskID: f.taskID, UserID: f.userID, ScoreDate: "2026-12-20", Score: 21}
	state, err := store.GetPeriod(context.Background(), f.orgID, now)
	if err != nil || state.Status != "OPEN" {
		t.Fatalf("expected uninitialized period to be OPEN, state=%#v err=%v", state, err)
	}
	if _, _, err := store.UpsertScore(context.Background(), f.orgID, f.actorID, "ORGANIZATION", f.userID, in, f.actorID, now); err == nil {
		t.Fatal("expected score above model max to be rejected")
	}
	if _, _, err := store.UpdatePeriod(context.Background(), f.orgID, f.actorID, UpdatePeriodInput{Status: "IN_REVIEW"}, now); err != nil {
		t.Fatalf("transition OPEN to IN_REVIEW: %v", err)
	}
	if _, _, err := store.UpdatePeriod(context.Background(), f.orgID, f.actorID, UpdatePeriodInput{Status: "FINALIZED"}, now); err != nil {
		t.Fatalf("transition IN_REVIEW to FINALIZED: %v", err)
	}
	if _, _, err := store.UpdatePeriod(context.Background(), f.orgID, f.actorID, UpdatePeriodInput{Status: "OPEN"}, now); err == nil {
		t.Fatal("expected finalized period reopening without a reason to fail")
	}
	in.Score = 1
	if _, _, err := store.UpsertScore(context.Background(), f.orgID, f.actorID, "ORGANIZATION", f.userID, in, f.actorID, now); err == nil {
		t.Fatal("expected finalized-period score write to be rejected")
	}
	reason := "Correction approved"
	if _, _, err := store.UpdatePeriod(context.Background(), f.orgID, f.actorID, UpdatePeriodInput{Status: "OPEN", ReopenReason: &reason}, now); err != nil {
		t.Fatalf("reopen finalized period with a reason: %v", err)
	}
}
