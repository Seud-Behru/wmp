package dashboards

import (
	"errors"
	"net/http"
	"time"
)

type AppError struct {
	HTTPStatus int
	Code       string
	Title      string
}

func (e *AppError) Error() string {
	return e.Code + ": " + e.Title
}

var (
	ErrNotFound  = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
	ErrForbidden = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to access this dashboard."}
)

func AsAppError(err error) (*AppError, bool) {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

type DashboardTaskSummary struct {
	ID       string     `json:"id"`
	Key      string     `json:"key"`
	Title    string     `json:"title"`
	Status   string     `json:"status"`
	Priority string     `json:"priority"`
	StartAt  *time.Time `json:"startAt,omitempty"`
	DueAt    *time.Time `json:"dueAt,omitempty"`
	DueDate  *string    `json:"dueDate,omitempty"`
}

type NotificationItem struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	EntityType string     `json:"entityType,omitempty"`
	EntityID   string     `json:"entityId,omitempty"`
	ReadAt     *time.Time `json:"readAt,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
}

type PersonalKPIs struct {
	AssignedTasks       int     `json:"assignedTasks"`
	CompletedTasks      int     `json:"completedTasks"`
	BlockedTasks        int     `json:"blockedTasks"`
	OverdueTasks        int     `json:"overdueTasks"`
	ApprovedHours       float64 `json:"approvedHours"`
	AwaitingReviewHours float64 `json:"awaitingReviewHours"`
}

type PersonalDashboard struct {
	MyTasks                  []DashboardTaskSummary `json:"myTasks"`
	DueSoonTasks             []DashboardTaskSummary `json:"dueSoonTasks"`
	OverdueTasks             []DashboardTaskSummary `json:"overdueTasks"`
	MissingLogDaysCount      int                    `json:"missingLogDaysCount"`
	UnreadNotificationsCount int                    `json:"unreadNotificationsCount"`
	RecentNotifications      []NotificationItem     `json:"recentNotifications"`
	ApprovedHours            float64                `json:"approvedHours"`
	AwaitingReviewHours      float64                `json:"awaitingReviewHours"`
	KPIs                     PersonalKPIs           `json:"kpis"`
}

type ProjectKPIs struct {
	ProjectID           string  `json:"projectId"`
	ProjectKey          string  `json:"projectKey"`
	ProjectName         string  `json:"projectName"`
	TotalTasks          int     `json:"totalTasks"`
	CompletedTasks      int     `json:"completedTasks"`
	BlockedTasks        int     `json:"blockedTasks"`
	OverdueTasks        int     `json:"overdueTasks"`
	ApprovedHours       float64 `json:"approvedHours"`
	AwaitingReviewHours float64 `json:"awaitingReviewHours"`
	OnTimeDeliveryRate  float64 `json:"onTimeDeliveryRate"`
	MedianCycleDays     float64 `json:"medianCycleDays"`
	WeeklyThroughput    int     `json:"weeklyThroughput"`
	OverdueRatio        float64 `json:"overdueRatio"`
	BlockedRatio        float64 `json:"blockedRatio"`
}
