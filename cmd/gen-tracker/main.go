package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/xuri/excelize/v2"
)

func main() {
	outPath := "Intern_Training_Tracker.xlsx"
	if len(os.Args) > 1 {
		outPath = os.Args[1]
	}

	f, err := BuildSampleWorkbook()
	if err != nil {
		log.Fatalf("build workbook: %v", err)
	}
	defer func() { _ = f.Close() }()

	if dir := filepath.Dir(outPath); dir != "." && dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	if err := f.SaveAs(outPath); err != nil {
		log.Fatalf("save workbook %s: %v", outPath, err)
	}
	fmt.Printf("Generated %s successfully.\n", outPath)
}

func BuildSampleWorkbook() (*excelize.File, error) {
	f := excelize.NewFile()
	writeSheet := func(name string, rows [][]any) error {
		idx, err := f.NewSheet(name)
		if err != nil {
			return err
		}
		if name == "Lists" {
			f.SetActiveSheet(idx)
		}
		for rIdx, row := range rows {
			cell, err := excelize.CoordinatesToCellName(1, rIdx+1)
			if err != nil {
				return err
			}
			if err := f.SetSheetRow(name, cell, &row); err != nil {
				return err
			}
		}
		return nil
	}

	if err := writeSheet("Lists", [][]any{
		{"category", "status", "priority"},
		{"Backend", "TODO", "CRITICAL"},
		{"Frontend", "IN_PROGRESS", "HIGH"},
		{"DevOps", "BLOCKED", "MEDIUM"},
		{"", "DONE", "LOW"},
	}); err != nil {
		return nil, err
	}
	_ = f.DeleteSheet("Sheet1")

	if err := writeSheet("Interns", [][]any{
		{"full_name", "email", "track", "skills", "notes"},
		{"Abebe Kebede", "abebe@simbatech.local", "Backend", "Go, PostgreSQL", "Strong backend architecture grasp"},
		{"Tigist Haile", "tigist@simbatech.local", "Frontend", "TypeScript, React", "Consistent UI delivery"},
		{"Teferi Bekele", "teferi@simbatech.local", "Backend", "Go, Docker", "Good debugging speed"},
		{"Sara Yohannes", "sara@simbatech.local", "DevOps", "Linux, CI/CD", "Strong automation habits"},
	}); err != nil {
		return nil, err
	}

	if err := writeSheet("Projects", [][]any{
		{"project_key", "name", "category", "visibility"},
		{"P001", "WMP Core Backend", "Backend", "TEAM"},
		{"P002", "WMP Web Client", "Frontend", "TEAM"},
		{"P003", "Deployment Pipeline", "DevOps", "DEPARTMENT"},
		{"P004", "Cohort Reporting", "Backend", "COMPANY"},
		{"P005", "Notification Service", "Backend", "TEAM"},
		{"P006", "Tracker Data Migration", "Backend", "DEPARTMENT"},
	}); err != nil {
		return nil, err
	}

	taskRows := [][]any{
		{"task_code", "project_key", "title", "priority", "status", "due_date", "assign_mode", "assignees"},
	}
	projKeys := []string{"P001", "P002", "P003", "P004", "P005", "P006"}
	internEmails := []string{"abebe@simbatech.local", "tigist@simbatech.local", "teferi@simbatech.local", "sara@simbatech.local"}
	for i := 1; i <= 26; i++ {
		code := fmt.Sprintf("T%03d", i)
		pkey := projKeys[(i-1)%len(projKeys)]
		mode := "Selected"
		assignees := internEmails[(i-1)%len(internEmails)]
		if i%5 == 1 {
			mode = "All"
			assignees = ""
		}
		taskRows = append(taskRows, []any{
			code, pkey, fmt.Sprintf("Cohort 1 Deliverable %s", code), "MEDIUM", "IN_PROGRESS", "2026-12-18", mode, assignees,
		})
	}
	if err := writeSheet("Task Board", taskRows); err != nil {
		return nil, err
	}

	if err := writeSheet("Daily Logs", [][]any{
		{"log_date", "intern_email", "task_code", "activity", "hours", "status", "blockers"},
		{"2026-12-01", "abebe@simbatech.local", "T001", "Designed database migrations and wrote unit tests for auth", 7.5, "IN_PROGRESS", ""},
		{"2026-12-01", "tigist@simbatech.local", "T001", "Built task list filters and responsive table layout", 7.0, "IN_PROGRESS", ""},
		{"2026-12-01", "teferi@simbatech.local", "T001", "Implemented assignment resolver integration test suite", 7.5, "IN_PROGRESS", ""},
		{"2026-12-01", "sara@simbatech.local", "T001", "Configured PostgreSQL Docker healthchecks and backups", 6.5, "IN_PROGRESS", ""},
	}); err != nil {
		return nil, err
	}

	if err := writeSheet("Daily Scoring", [][]any{
		{"score_date", "intern_email", "task_code", "score", "remark"},
		{"2026-12-01", "abebe@simbatech.local", "T001", 18, "Clean SQL and clear tests"},
		{"2026-12-01", "tigist@simbatech.local", "T001", 17, "Responsive layout well tested"},
		{"2026-12-01", "teferi@simbatech.local", "T001", 16, "Solid error handling"},
		{"2026-12-01", "sara@simbatech.local", "T001", 17, "Good pipeline discipline"},
	}); err != nil {
		return nil, err
	}

	// Week 1 group average = (80 + 75 + 70 + 75) / 4 = 75.00 (AT-22)
	if err := writeSheet("Week 1 Report", [][]any{
		{"intern_email", "task_code", "week_date", "weekly_total", "is_estimated", "notes"},
		{"abebe@simbatech.local", "T001", "2026-11-30", 80, true, "Week 1 estimated baseline"},
		{"tigist@simbatech.local", "T001", "2026-11-30", 75, true, "Week 1 estimated baseline"},
		{"teferi@simbatech.local", "T001", "2026-11-30", 70, true, "Week 1 estimated baseline"},
		{"sara@simbatech.local", "T001", "2026-11-30", 75, true, "Week 1 estimated baseline"},
	}); err != nil {
		return nil, err
	}

	if err := writeSheet("Presentation Assessment", [][]any{
		{"assessment_title", "assessment_date", "template_name", "intern_email", "topic", "criteria_scores", "total_score", "remark"},
		{"Cohort 1 Mid-Program Demo", "2026-12-05", "Presentation Rubric (100)", "abebe@simbatech.local", "Auth & RBAC Architecture", `{"clarity":26,"depth":27,"demo":29}`, 82, "Strong architectural clarity"},
		{"Cohort 1 Mid-Program Demo", "2026-12-05", "Presentation Rubric (100)", "tigist@simbatech.local", "Task Board UX", `{"clarity":25,"depth":24,"demo":29}`, 78, "Clean live demo"},
		{"Cohort 1 Mid-Program Demo", "2026-12-05", "Presentation Rubric (100)", "teferi@simbatech.local", "Assignment Engine", `{"clarity":24,"depth":24,"demo":26}`, 74, "Clear walkthrough"},
		{"Cohort 1 Mid-Program Demo", "2026-12-05", "Presentation Rubric (100)", "sara@simbatech.local", "CI/CD & Backups", `{"clarity":25,"depth":26,"demo":27}`, 78, "Good failover explanation"},
	}); err != nil {
		return nil, err
	}

	return f, nil
}
