package imports

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
	"wmp/internal/audit"
)

type stubImportStore struct {
	dryRunCalls int
}

func (s *stubImportStore) CreateDryRunBatch(_ context.Context, orgID, actorID, filename, sha256Hex string, mapping map[string]string, _ *ParsedWorkbook, report ValidationReport, now time.Time) (*ImportBatch, error) {
	s.dryRunCalls++
	return &ImportBatch{
		ID:               "batch-1",
		OrgID:            orgID,
		UploadedBy:       actorID,
		SourceFilename:   filename,
		FileSHA256:       sha256Hex,
		Status:           StatusDryRun,
		MappingConfig:    mapping,
		ValidationReport: report,
		CreatedAt:        now,
	}, nil
}
func (s *stubImportStore) GetBatch(_ context.Context, _, _ string) (*ImportBatch, error) {
	return nil, ErrNotFound
}
func (s *stubImportStore) CommitBatch(_ context.Context, _, _, _ string, _ time.Time) (*ImportBatch, error) {
	return nil, nil
}
func (s *stubImportStore) RollbackBatch(_ context.Context, _, _, _ string, _ time.Time) (*ImportBatch, error) {
	return nil, nil
}

type recAudit struct {
	entries []audit.Entry
}

func (r *recAudit) Record(_ context.Context, e audit.Entry) error {
	r.entries = append(r.entries, e)
	return nil
}

func TestParseRealCohort1TrackerWorkbook(t *testing.T) {
	path := filepath.Join("..", "..", "Intern_Training_Tracker.xlsx")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	parsed, report, sha, err := ParseWorkbook("Intern_Training_Tracker.xlsx", raw, nil)
	if err != nil {
		t.Fatalf("ParseWorkbook failed: %v", err)
	}
	if !report.Valid || len(report.Errors) != 0 {
		t.Fatalf("expected valid workbook, got errors: %+v", report.Errors)
	}
	if sha == "" || len(parsed.Interns) != 4 || len(parsed.Projects) != 6 || len(parsed.Tasks) != 26 {
		t.Fatalf("unexpected counts: interns=%d projects=%d tasks=%d", len(parsed.Interns), len(parsed.Projects), len(parsed.Tasks))
	}
	if parsed.SourceWeek1Avg != 75 {
		t.Fatalf("AT-22 expected Week 1 source group average 75, got %.2f", parsed.SourceWeek1Avg)
	}
}

func TestParseWorkbookValidationCasesTableDriven(t *testing.T) {
	// Invalid extension
	if _, _, _, err := ParseWorkbook("bad.csv", []byte("a,b"), nil); err == nil {
		t.Fatal("expected rejection of non-.xlsx extension")
	}
	// Oversized (> 10 MiB)
	big := make([]byte, MaxImportFileBytes+10)
	if _, _, _, err := ParseWorkbook("big.xlsx", big, nil); err == nil {
		t.Fatal("expected rejection of >10 MiB file")
	}
	// Unassigned daily log & short activity caught in dry-run validation
	f := excelize.NewFile()
	_ = f.SetSheetName("Sheet1", "Interns")
	_ = f.SetSheetRow("Interns", "A1", &[]any{"full_name", "email", "track"})
	_ = f.SetSheetRow("Interns", "A2", &[]any{"Abebe Kebede", "abebe@test.local", "Backend"})
	_, _ = f.NewSheet("Projects")
	_ = f.SetSheetRow("Projects", "A1", &[]any{"project_key", "name", "category"})
	_ = f.SetSheetRow("Projects", "A2", &[]any{"P001", "Proj 1", "Backend"})
	_, _ = f.NewSheet("Task Board")
	_ = f.SetSheetRow("Task Board", "A1", &[]any{"task_code", "project_key", "title", "assign_mode", "assignees"})
	_ = f.SetSheetRow("Task Board", "A2", &[]any{"T001", "P001", "Task 1", "Selected", "abebe@test.local"})
	_, _ = f.NewSheet("Daily Logs")
	_ = f.SetSheetRow("Daily Logs", "A1", &[]any{"log_date", "intern_email", "task_code", "activity", "hours"})
	_ = f.SetSheetRow("Daily Logs", "A2", &[]any{"2026-12-01", "other@test.local", "T001", "short", 2.0})

	var buf bytes.Buffer
	_ = f.Write(&buf)
	_, rep, _, err := ParseWorkbook("invalid.xlsx", buf.Bytes(), nil)
	if err != nil {
		t.Fatalf("expected structured validation report rather than crash, got %v", err)
	}
	if rep.Valid || len(rep.Errors) == 0 {
		t.Fatalf("expected validation errors for unassigned intern, got %+v", rep)
	}

	// Service UploadAndDryRun records audit and persists dry run only
	st := &stubImportStore{}
	aud := &recAudit{}
	svc := NewService(st, aud)
	rawValid, err := os.ReadFile(filepath.Join("..", "..", "Intern_Training_Tracker.xlsx"))
	if err != nil {
		t.Fatalf("read sample workbook: %v", err)
	}
	batch, err := svc.UploadAndDryRun(context.Background(), "org-1", "admin-1", "Intern_Training_Tracker.xlsx", rawValid, nil, RequestMeta{})
	if err != nil || batch.Status != StatusDryRun || st.dryRunCalls != 1 || len(aud.entries) != 1 {
		t.Fatalf("unexpected UploadAndDryRun outcome: err=%v batch=%+v audit=%d", err, batch, len(aud.entries))
	}
}
