package imports

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/mail"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
)

// ParseWorkbook validates upload size, file extension/magic bytes, maps SRS 11.1 sheets,
// and executes dry-run validation without writing any domain rows (FR-IMP-01, FR-IMP-02, FR-EVL-14).
func ParseWorkbook(filename string, raw []byte, customMap map[string]string) (*ParsedWorkbook, ValidationReport, string, error) {
	if len(raw) == 0 {
		return nil, ValidationReport{}, "", NewValidationError("Uploaded file is empty.")
	}
	if len(raw) > MaxImportFileBytes {
		return nil, ValidationReport{}, "", NewValidationError("Uploaded file exceeds the 10 MiB limit.")
	}

	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	if ext != ".xlsx" {
		return nil, ValidationReport{}, "", NewValidationError("Only .xlsx tracker workbooks are supported.")
	}
	// XLSX is a ZIP archive starting with PK\x03\x04
	if len(raw) < 4 || raw[0] != 'P' || raw[1] != 'K' {
		return nil, ValidationReport{}, "", NewValidationError("Invalid .xlsx file format.")
	}

	sum := sha256.Sum256(raw)
	fileHash := hex.EncodeToString(sum[:])

	f, err := excelize.OpenReader(bytes.NewReader(raw))
	if err != nil {
		return nil, ValidationReport{}, "", NewValidationError(fmt.Sprintf("Failed to open .xlsx workbook: %v", err))
	}
	defer func() { _ = f.Close() }()

	sheetName := func(defaultName string) string {
		if customMap != nil {
			if mapped := strings.TrimSpace(customMap[defaultName]); mapped != "" {
				return mapped
			}
		}
		return defaultName
	}

	report := ValidationReport{
		Valid:     true,
		RowCounts: map[string]int{},
		Errors:    []ValidationIssue{},
		Warnings:  []ValidationIssue{},
	}
	parsed := &ParsedWorkbook{
		SourceCounts: map[string]int{},
	}

	addErr := func(sheet string, row int, field, msg string) {
		report.Valid = false
		report.Errors = append(report.Errors, ValidationIssue{Sheet: sheet, Row: row, Field: field, Message: msg})
	}
	addWarn := func(sheet string, row int, field, msg string) {
		report.Warnings = append(report.Warnings, ValidationIssue{Sheet: sheet, Row: row, Field: field, Message: msg})
	}

	// Helper to read sheet rows indexed by normalized lowercase column header
	readMappedRows := func(logicalSheet string, required bool) ([]map[string]string, error) {
		actual := sheetName(logicalSheet)
		idx, err := f.GetSheetIndex(actual)
		if err != nil || idx < 0 {
			if required {
				addErr(actual, 1, "sheet", fmt.Sprintf("Required sheet %q not found.", actual))
			}
			return nil, nil
		}
		rows, err := f.GetRows(actual)
		if err != nil {
			return nil, err
		}
		if len(rows) < 1 {
			if required {
				addErr(actual, 1, "header", "Sheet has no header row.")
			}
			return nil, nil
		}
		headers := make([]string, len(rows[0]))
		for i, h := range rows[0] {
			headers[i] = strings.ToLower(strings.TrimSpace(h))
		}
		var out []map[string]string
		for rIdx := 1; rIdx < len(rows); rIdx++ {
			row := rows[rIdx]
			m := map[string]string{}
			nonEmpty := false
			for cIdx, h := range headers {
				if h == "" {
					continue
				}
				var val string
				if cIdx < len(row) {
					val = strings.TrimSpace(row[cIdx])
				}
				if val != "" {
					nonEmpty = true
				}
				m[h] = val
			}
			if nonEmpty {
				m["_row"] = strconv.Itoa(rIdx + 1)
				out = append(out, m)
			}
		}
		return out, nil
	}

	// 1. Lists (categories)
	catSeen := map[string]bool{}
	if listRows, err := readMappedRows("Lists", false); err != nil {
		return nil, report, fileHash, err
	} else {
		for _, r := range listRows {
			cat := strings.TrimSpace(r["category"])
			if cat != "" && !catSeen[strings.ToLower(cat)] {
				catSeen[strings.ToLower(cat)] = true
				parsed.Categories = append(parsed.Categories, cat)
			}
		}
	}

	// 2. Interns
	internEmails := map[string]bool{}
	internRows, err := readMappedRows("Interns", true)
	if err != nil {
		return nil, report, fileHash, err
	}
	for _, r := range internRows {
		rowNum, _ := strconv.Atoi(r["_row"])
		name := r["full_name"]
		email := strings.ToLower(r["email"])
		if len(name) < 2 {
			addErr("Interns", rowNum, "full_name", "Intern full_name must be at least 2 characters.")
			continue
		}
		if _, err := mail.ParseAddress(email); err != nil || email == "" {
			addErr("Interns", rowNum, "email", "Valid intern email is required.")
			continue
		}
		if internEmails[email] {
			addErr("Interns", rowNum, "email", fmt.Sprintf("Duplicate intern email %q.", email))
			continue
		}
		internEmails[email] = true
		track := r["track"]
		if track != "" && !catSeen[strings.ToLower(track)] {
			catSeen[strings.ToLower(track)] = true
			parsed.Categories = append(parsed.Categories, track)
		}
		parsed.Interns = append(parsed.Interns, ParsedIntern{
			Row:      rowNum,
			FullName: name,
			Email:    email,
			Track:    track,
			Skills:   r["skills"],
			Notes:    r["notes"],
		})
	}
	report.RowCounts["interns"] = len(parsed.Interns)
	parsed.SourceCounts["interns"] = len(parsed.Interns)

	// 3. Projects
	projKeys := map[string]bool{}
	projRows, err := readMappedRows("Projects", true)
	if err != nil {
		return nil, report, fileHash, err
	}
	for _, r := range projRows {
		rowNum, _ := strconv.Atoi(r["_row"])
		key := strings.ToUpper(r["project_key"])
		name := r["name"]
		if len(key) < 2 || len(key) > 16 {
			addErr("Projects", rowNum, "project_key", "project_key must be 2 to 16 characters.")
			continue
		}
		if len(name) < 2 {
			addErr("Projects", rowNum, "name", "Project name must be at least 2 characters.")
			continue
		}
		if projKeys[key] {
			addErr("Projects", rowNum, "project_key", fmt.Sprintf("Duplicate project_key %q.", key))
			continue
		}
		projKeys[key] = true
		vis := strings.ToUpper(r["visibility"])
		if vis == "" {
			vis = "TEAM"
		}
		if vis != "PRIVATE" && vis != "TEAM" && vis != "DEPARTMENT" && vis != "COMPANY" {
			addErr("Projects", rowNum, "visibility", "visibility must be PRIVATE, TEAM, DEPARTMENT, or COMPANY.")
			continue
		}
		cat := r["category"]
		if cat != "" && !catSeen[strings.ToLower(cat)] {
			catSeen[strings.ToLower(cat)] = true
			parsed.Categories = append(parsed.Categories, cat)
		}
		parsed.Projects = append(parsed.Projects, ParsedProject{
			Row: rowNum, Key: key, Name: name, Category: cat, Visibility: vis,
		})
	}
	report.RowCounts["projects"] = len(parsed.Projects)
	parsed.SourceCounts["projects"] = len(parsed.Projects)

	// 4. Task Board
	taskCodes := map[string]bool{}
	taskAssignees := map[string]map[string]bool{}
	taskRows, err := readMappedRows("Task Board", true)
	if err != nil {
		return nil, report, fileHash, err
	}
	for _, r := range taskRows {
		rowNum, _ := strconv.Atoi(r["_row"])
		code := strings.ToUpper(r["task_code"])
		pkey := strings.ToUpper(r["project_key"])
		title := r["title"]
		if code == "" || taskCodes[code] {
			addErr("Task Board", rowNum, "task_code", fmt.Sprintf("Missing or duplicate task_code %q.", code))
			continue
		}
		if !projKeys[pkey] {
			addErr("Task Board", rowNum, "project_key", fmt.Sprintf("Unknown project_key %q.", pkey))
			continue
		}
		if len(title) < 2 {
			addErr("Task Board", rowNum, "title", "Task title must be at least 2 characters.")
			continue
		}
		prio := strings.ToUpper(r["priority"])
		if prio == "" {
			prio = "MEDIUM"
		}
		st := strings.ToUpper(r["status"])
		if st == "" {
			st = "TODO"
		}
		if due := r["due_date"]; due != "" {
			if _, err := time.Parse("2006-01-02", due); err != nil {
				addErr("Task Board", rowNum, "due_date", "due_date must be YYYY-MM-DD.")
				continue
			}
		}
		mode := strings.ToUpper(r["assign_mode"])
		var assignees []string
		assignedSet := map[string]bool{}
		if mode == "ALL" {
			mode = "ALL"
			for e := range internEmails {
				assignees = append(assignees, e)
				assignedSet[e] = true
			}
		} else {
			mode = "SELECTED"
			for _, part := range strings.Split(r["assignees"], ",") {
				e := strings.ToLower(strings.TrimSpace(part))
				if e == "" {
					continue
				}
				if !internEmails[e] {
					addErr("Task Board", rowNum, "assignees", fmt.Sprintf("Unknown intern email %q.", e))
					continue
				}
				if !assignedSet[e] {
					assignedSet[e] = true
					assignees = append(assignees, e)
				}
			}
			if len(assignees) == 0 {
				addErr("Task Board", rowNum, "assignees", "At least one assignee is required.")
				continue
			}
		}

		taskCodes[code] = true
		taskAssignees[code] = assignedSet
		parsed.Tasks = append(parsed.Tasks, ParsedTask{
			Row: rowNum, Code: code, ProjectKey: pkey, Title: title,
			Priority: prio, Status: st, DueDate: r["due_date"], AssignMode: mode, Assignees: assignees,
		})
	}
	report.RowCounts["tasks"] = len(parsed.Tasks)
	parsed.SourceCounts["tasks"] = len(parsed.Tasks)

	// 5. Daily Logs
	if logRows, err := readMappedRows("Daily Logs", false); err != nil {
		return nil, report, fileHash, err
	} else {
		seenLogs := map[string]bool{}
		for _, r := range logRows {
			rowNum, _ := strconv.Atoi(r["_row"])
			dt := r["log_date"]
			email := strings.ToLower(r["intern_email"])
			tcode := strings.ToUpper(r["task_code"])
			act := r["activity"]
			if _, err := time.Parse("2006-01-02", dt); err != nil {
				addErr("Daily Logs", rowNum, "log_date", "log_date must be YYYY-MM-DD.")
				continue
			}
			if !taskAssignees[tcode][email] {
				addErr("Daily Logs", rowNum, "intern_email", fmt.Sprintf("Intern %q is not assigned to task %q (BR-05).", email, tcode))
				continue
			}
			if len([]rune(act)) < 20 {
				addErr("Daily Logs", rowNum, "activity", "activity must be at least 20 characters (SRS 7.2).")
				continue
			}
			hrs, err := strconv.ParseFloat(r["hours"], 64)
			if err != nil || hrs < 0 || hrs > 24 || math.Abs(hrs*4-math.Round(hrs*4)) >= 1e-9 {
				addErr("Daily Logs", rowNum, "hours", "hours must be 0..24 in 0.25 increments.")
				continue
			}
			key := dt + "|" + email + "|" + tcode
			if seenLogs[key] {
				addWarn("Daily Logs", rowNum, "log_date", fmt.Sprintf("Duplicate daily log for %s on %s; idempotency will keep the first.", email, dt))
				continue
			}
			seenLogs[key] = true
			st := strings.ToUpper(r["status"])
			if st == "" {
				st = "IN_PROGRESS"
			}
			parsed.SourceHoursSum += hrs
			parsed.DailyLogs = append(parsed.DailyLogs, ParsedDailyLog{
				Row: rowNum, LogDate: dt, InternEmail: email, TaskCode: tcode,
				Activity: act, Hours: hrs, Status: st, Blockers: r["blockers"],
			})
		}
	}
	report.RowCounts["dailyLogs"] = len(parsed.DailyLogs)
	parsed.SourceCounts["dailyLogs"] = len(parsed.DailyLogs)

	// 6. Daily Scoring
	if scoreRows, err := readMappedRows("Daily Scoring", false); err != nil {
		return nil, report, fileHash, err
	} else {
		for _, r := range scoreRows {
			rowNum, _ := strconv.Atoi(r["_row"])
			dt := r["score_date"]
			email := strings.ToLower(r["intern_email"])
			tcode := strings.ToUpper(r["task_code"])
			if _, err := time.Parse("2006-01-02", dt); err != nil {
				addErr("Daily Scoring", rowNum, "score_date", "score_date must be YYYY-MM-DD.")
				continue
			}
			if !taskAssignees[tcode][email] {
				addErr("Daily Scoring", rowNum, "intern_email", fmt.Sprintf("Intern %q is not assigned to task %q (BR-05).", email, tcode))
				continue
			}
			sc, err := strconv.ParseFloat(r["score"], 64)
			if err != nil || sc < 0 || sc > 20 {
				addErr("Daily Scoring", rowNum, "score", "Daily score must be between 0 and 20.")
				continue
			}
			parsed.SourceDailySum += sc
			parsed.DailyScores = append(parsed.DailyScores, ParsedDailyScore{
				Row: rowNum, ScoreDate: dt, InternEmail: email, TaskCode: tcode, Score: sc, Remark: r["remark"],
			})
		}
	}
	report.RowCounts["dailyScores"] = len(parsed.DailyScores)
	parsed.SourceCounts["dailyScores"] = len(parsed.DailyScores)

	// 7. Week 1 Report (FR-EVL-14: is_estimated = true)
	if w1Rows, err := readMappedRows("Week 1 Report", false); err != nil {
		return nil, report, fileHash, err
	} else {
		w1Sum := 0.0
		for _, r := range w1Rows {
			rowNum, _ := strconv.Atoi(r["_row"])
			email := strings.ToLower(r["intern_email"])
			tcode := strings.ToUpper(r["task_code"])
			wdate := r["week_date"]
			if _, err := time.Parse("2006-01-02", wdate); err != nil {
				addErr("Week 1 Report", rowNum, "week_date", "week_date must be YYYY-MM-DD.")
				continue
			}
			if !taskAssignees[tcode][email] {
				addErr("Week 1 Report", rowNum, "intern_email", fmt.Sprintf("Intern %q is not assigned to task %q (BR-05).", email, tcode))
				continue
			}
			tot, err := strconv.ParseFloat(r["weekly_total"], 64)
			if err != nil || tot < 0 || tot > 100 {
				addErr("Week 1 Report", rowNum, "weekly_total", "weekly_total must be between 0 and 100.")
				continue
			}
			isEst := true
			if v := strings.ToLower(r["is_estimated"]); v == "false" || v == "0" || v == "no" {
				isEst = false
			}
			w1Sum += tot
			parsed.Week1Reports = append(parsed.Week1Reports, ParsedWeek1Score{
				Row: rowNum, InternEmail: email, TaskCode: tcode, WeekDate: wdate,
				WeeklyTotal: tot, IsEstimated: isEst, Notes: r["notes"],
			})
		}
		if len(parsed.Week1Reports) > 0 {
			parsed.SourceWeek1Avg = math.Round((w1Sum/float64(len(parsed.Week1Reports)))*100) / 100
		}
	}
	report.RowCounts["week1Reports"] = len(parsed.Week1Reports)
	parsed.SourceCounts["week1Reports"] = len(parsed.Week1Reports)

	// 8. Presentation Assessment
	if presRows, err := readMappedRows("Presentation Assessment", false); err != nil {
		return nil, report, fileHash, err
	} else {
		for _, r := range presRows {
			rowNum, _ := strconv.Atoi(r["_row"])
			email := strings.ToLower(r["intern_email"])
			if !internEmails[email] {
				addErr("Presentation Assessment", rowNum, "intern_email", fmt.Sprintf("Unknown intern %q.", email))
				continue
			}
			if _, err := time.Parse("2006-01-02", r["assessment_date"]); err != nil {
				addErr("Presentation Assessment", rowNum, "assessment_date", "assessment_date must be YYYY-MM-DD.")
				continue
			}
			tot, err := strconv.ParseFloat(r["total_score"], 64)
			if err != nil || tot < 0 || tot > 100 {
				addErr("Presentation Assessment", rowNum, "total_score", "total_score must be between 0 and 100.")
				continue
			}
			crit := map[string]float64{}
			if r["criteria_scores"] != "" {
				if err := json.Unmarshal([]byte(r["criteria_scores"]), &crit); err != nil {
					addErr("Presentation Assessment", rowNum, "criteria_scores", "criteria_scores must be valid JSON.")
					continue
				}
			}
			parsed.PresentationRows = append(parsed.PresentationRows, ParsedAssessmentRow{
				Row: rowNum, Title: r["assessment_title"], Date: r["assessment_date"],
				TemplateName: r["template_name"], InternEmail: email, Topic: r["topic"],
				CriteriaScores: crit, TotalScore: tot, Remark: r["remark"],
			})
		}
	}
	report.RowCounts["presentationScores"] = len(parsed.PresentationRows)
	parsed.SourceCounts["presentationScores"] = len(parsed.PresentationRows)

	return parsed, report, fileHash, nil
}
