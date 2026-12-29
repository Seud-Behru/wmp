package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	httpSwagger "github.com/swaggo/http-swagger/v2"
	"wmp/cmd/api/docs"
	"wmp/internal/ai"
	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/collaboration"
	"wmp/internal/config"
	"wmp/internal/dashboards"
	"wmp/internal/evaluations"
	"wmp/internal/helpers"
	"wmp/internal/imports"
	"wmp/internal/invitations"
	"wmp/internal/notifications"
	"wmp/internal/org"
	"wmp/internal/penalties"
	"wmp/internal/projects"
	"wmp/internal/rbac"
	"wmp/internal/tasks"
	"wmp/internal/telegram"
	"wmp/internal/worklogs"
)

// RouterDeps bundles dependencies needed by HTTP routes and middleware.
type RouterDeps struct {
	Config               *config.Config
	Logger               *slog.Logger
	Pool                 *pgxpool.Pool
	AuthHandler          *auth.Handler
	RBACService          *rbac.Service
	RBACHandler          *rbac.Handler
	OrgHandler           *org.Handler
	ProjectsHandler      *projects.Handler
	TasksHandler         *tasks.Handler
	PenaltiesHandler     *penalties.Handler
	EvaluationsHandler   *evaluations.Handler
	WorkLogsHandler      *worklogs.Handler
	AuditHandler         *audit.Handler
	CollaborationHandler *collaboration.Handler
	DashboardsHandler    *dashboards.Handler
	NotificationsHandler *notifications.Handler
	TelegramHandler      *telegram.Handler
	ImportsHandler       *imports.Handler
	InvitationsHandler   *invitations.Handler
	AIHandler            *ai.Handler
}

// newRouter wires all routes, Swagger UI, and the middleware chain in one organized location.
func newRouter(deps RouterDeps) http.Handler {
	mux := http.NewServeMux()

	registerSystemRoutes(mux, deps)
	if deps.Config == nil || deps.Config.SwaggerEnabled {
		registerSwaggerRoutes(mux)
	}
	registerAuthRoutes(mux, deps.AuthHandler)
	registerRBACRoutes(mux, deps.AuthHandler, deps.RBACService, deps.RBACHandler)
	registerOrgRoutes(mux, deps.AuthHandler, deps.RBACService, deps.OrgHandler)
	registerProjectRoutes(mux, deps.AuthHandler, deps.RBACService, deps.ProjectsHandler)
	registerTaskRoutes(mux, deps.AuthHandler, deps.RBACService, deps.TasksHandler)
	registerPenaltyRoutes(mux, deps.AuthHandler, deps.RBACService, deps.PenaltiesHandler)
	registerEvaluationRoutes(mux, deps.AuthHandler, deps.EvaluationsHandler)
	registerWorkLogRoutes(mux, deps.AuthHandler, deps.RBACService, deps.WorkLogsHandler)
	registerAuditCollabDashboardRoutes(mux, deps.AuthHandler, deps.RBACService, deps.AuditHandler, deps.CollaborationHandler, deps.DashboardsHandler)
	registerNotificationRoutes(mux, deps.AuthHandler, deps.NotificationsHandler)
	registerTelegramRoutes(mux, deps.AuthHandler, deps.RBACService, deps.TelegramHandler)
	registerImportRoutes(mux, deps.AuthHandler, deps.RBACService, deps.ImportsHandler)
	registerInvitationRoutes(mux, deps.AuthHandler, deps.RBACService, deps.InvitationsHandler)
	registerAIRoutes(mux, deps.AuthHandler, deps.RBACService, deps.AIHandler)

	// Per-IP baseline rate limit across all /api/v1 endpoints (health/ready remain unthrottled for probes).
	apiLimiter := helpers.NewRateLimiter(120, time.Minute)
	rootMux := http.NewServeMux()
	rootMux.Handle("/api/v1/", apiLimiter.Middleware("api_ip")(mux))
	rootMux.Handle("/", mux)

	var handler http.Handler = rootMux
	handler = helpers.CORS(deps.Config.CORSOrigins)(handler)
	handler = helpers.SecurityHeaders(!deps.Config.IsDevelopment())(handler)
	handler = helpers.BodyLimit(1 << 20)(handler)
	handler = helpers.StructuredLogger(deps.Logger)(handler)
	handler = helpers.Recover(deps.Logger)(handler)
	handler = helpers.RequestID(handler)
	return handler
}

func registerSystemRoutes(mux *http.ServeMux, deps RouterDeps) {
	mux.HandleFunc("GET /health", healthHandler())
	mux.HandleFunc("GET /ready", readyHandler(deps.Pool, deps.Logger))
}

func registerSwaggerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /swagger", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/swagger/index.html", http.StatusMovedPermanently)
	})
	mux.Handle("GET /swagger/{path...}", httpSwagger.Handler(
		httpSwagger.URL("/swagger/doc.json"),
	))
	mux.HandleFunc("GET /api/v1/openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(docs.SwaggerInfo.ReadDoc()))
	})
	mux.HandleFunc("GET /api/v1/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(generatedSwaggerYAML)
	})
}

func registerAuthRoutes(mux *http.ServeMux, h *auth.Handler) {
	if h == nil {
		return
	}
	authRL := h.AuthIPRateLimit()
	otpRL := h.OTPIPRateLimit()

	mux.Handle("POST /api/v1/auth/register", authRL(http.HandlerFunc(h.Register)))
	mux.Handle("POST /api/v1/auth/verify-otp", otpRL(http.HandlerFunc(h.VerifyOTP)))
	mux.Handle("POST /api/v1/auth/resend-otp", otpRL(http.HandlerFunc(h.ResendOTP)))
	mux.Handle("POST /api/v1/auth/login", authRL(http.HandlerFunc(h.Login)))
	mux.Handle("POST /api/v1/auth/refresh", authRL(http.HandlerFunc(h.Refresh)))
	mux.Handle("POST /api/v1/auth/logout", http.HandlerFunc(h.Logout))
	mux.Handle("POST /api/v1/auth/forgot-password", otpRL(http.HandlerFunc(h.ForgotPassword)))
	mux.Handle("POST /api/v1/auth/reset-password", otpRL(http.HandlerFunc(h.ResetPassword)))
	mux.Handle("POST /api/v1/auth/change-password", authRL(h.RequireAuth(http.HandlerFunc(h.ChangePassword))))

	mux.Handle("GET /api/v1/me", h.RequireAuth(http.HandlerFunc(h.Me)))
}

func registerRBACRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, rbacH *rbac.Handler) {
	if authH == nil || rbacSvc == nil || rbacH == nil {
		return
	}
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}

	mux.Handle("GET /api/v1/me/permissions", authH.RequireAuth(http.HandlerFunc(rbacH.MePermissions)))
	mux.Handle("GET /api/v1/roles", guard("read", "roles", rbac.ScopeOrganization, rbacH.ListRoles))
	mux.Handle("POST /api/v1/roles", guard("create", "roles", rbac.ScopeOrganization, rbacH.CreateRole))
	mux.Handle("GET /api/v1/roles/{id}", guard("read", "roles", rbac.ScopeOrganization, rbacH.GetRole))
	mux.Handle("PATCH /api/v1/roles/{id}", guard("update", "roles", rbac.ScopeOrganization, rbacH.UpdateRole))
	mux.Handle("GET /api/v1/users/{id}/roles", guard("read", "roles", rbac.ScopeOrganization, rbacH.ListUserRoles))
	mux.Handle("PUT /api/v1/users/{id}/roles", guard("update", "roles", rbac.ScopeOrganization, rbacH.AssignUserRole))
	mux.Handle("DELETE /api/v1/users/{id}/roles/{assignmentId}", guard("update", "roles", rbac.ScopeOrganization, rbacH.RemoveUserRole))
}

func registerOrgRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, orgH *org.Handler) {
	if authH == nil || rbacSvc == nil || orgH == nil {
		return
	}
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	ownerAdmin := func(fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequireOrganizationOwnerOrAdmin(rbacSvc)(fn))
	}

	// Departments (tree)
	mux.Handle("GET /api/v1/departments", guard("read", "teams", rbac.ScopeTeam, orgH.ListDepartments))
	mux.Handle("POST /api/v1/departments", ownerAdmin(orgH.CreateDepartment))
	mux.Handle("GET /api/v1/departments/{id}", guard("read", "teams", rbac.ScopeTeam, orgH.GetDepartment))
	mux.Handle("PATCH /api/v1/departments/{id}", guard("update", "teams", rbac.ScopeDepartment, orgH.UpdateDepartment))
	mux.Handle("GET /api/v1/departments/{id}/members", guard("read", "teams", rbac.ScopeTeam, orgH.ListDepartmentMembers))
	mux.Handle("POST /api/v1/departments/{id}/members", guard("update", "teams", rbac.ScopeDepartment, orgH.AddDepartmentMember))
	mux.Handle("DELETE /api/v1/departments/{id}/members/{userId}", guard("update", "teams", rbac.ScopeDepartment, orgH.RemoveDepartmentMember))
	mux.Handle("PUT /api/v1/departments/{id}/head", guard("update", "users", rbac.ScopeOrganization, orgH.SetDepartmentHead))

	// Teams
	mux.Handle("GET /api/v1/teams", guard("read", "teams", rbac.ScopeTeam, orgH.ListTeams))
	mux.Handle("POST /api/v1/teams", guard("create", "teams", rbac.ScopeDepartment, orgH.CreateTeam))
	mux.Handle("GET /api/v1/teams/{id}", guard("read", "teams", rbac.ScopeTeam, orgH.GetTeam))
	mux.Handle("PATCH /api/v1/teams/{id}", guard("update", "teams", rbac.ScopeTeam, orgH.UpdateTeam))
	mux.Handle("GET /api/v1/teams/{id}/members", guard("read", "teams", rbac.ScopeTeam, orgH.ListTeamMembers))
	mux.Handle("POST /api/v1/teams/{id}/members", guard("update", "teams", rbac.ScopeTeam, orgH.AddTeamMember))
	mux.Handle("DELETE /api/v1/teams/{id}/members/{userId}", guard("update", "teams", rbac.ScopeTeam, orgH.RemoveTeamMember))
	mux.Handle("PUT /api/v1/teams/{id}/lead", authH.RequireAuth(http.HandlerFunc(orgH.SetTeamLead)))

	// Groups
	mux.Handle("GET /api/v1/groups", guard("read", "teams", rbac.ScopeTeam, orgH.ListGroups))
	mux.Handle("POST /api/v1/groups", guard("create", "teams", rbac.ScopeDepartment, orgH.CreateGroup))
	mux.Handle("GET /api/v1/groups/{id}", guard("read", "teams", rbac.ScopeTeam, orgH.GetGroup))
	mux.Handle("PATCH /api/v1/groups/{id}", guard("update", "teams", rbac.ScopeTeam, orgH.UpdateGroup))
	mux.Handle("GET /api/v1/groups/{id}/members", guard("read", "teams", rbac.ScopeTeam, orgH.ListGroupMembers))
	mux.Handle("POST /api/v1/groups/{id}/members", guard("update", "teams", rbac.ScopeTeam, orgH.AddGroupMember))
	mux.Handle("DELETE /api/v1/groups/{id}/members/{userId}", guard("update", "teams", rbac.ScopeTeam, orgH.RemoveGroupMember))

	// Programs
	mux.Handle("GET /api/v1/programs", guard("read", "teams", rbac.ScopeTeam, orgH.ListPrograms))
	mux.Handle("POST /api/v1/programs", guard("create", "teams", rbac.ScopeDepartment, orgH.CreateProgram))
	mux.Handle("GET /api/v1/programs/{id}", guard("read", "teams", rbac.ScopeTeam, orgH.GetProgram))
	mux.Handle("PATCH /api/v1/programs/{id}", guard("update", "teams", rbac.ScopeTeam, orgH.UpdateProgram))
	mux.Handle("GET /api/v1/programs/{id}/members", guard("read", "teams", rbac.ScopeTeam, orgH.ListProgramMembers))
	mux.Handle("POST /api/v1/programs/{id}/members", guard("update", "teams", rbac.ScopeTeam, orgH.AddProgramMember))
	mux.Handle("DELETE /api/v1/programs/{id}/members/{userId}", guard("update", "teams", rbac.ScopeTeam, orgH.RemoveProgramMember))

	// People directory & user lifecycle
	mux.Handle("GET /api/v1/users", guard("read", "users", rbac.ScopeTeam, orgH.ListUsers))
	mux.Handle("GET /api/v1/users/{id}", guard("read", "users", rbac.ScopeTeam, orgH.GetUser))
	mux.Handle("PATCH /api/v1/users/{id}", guard("update", "users", rbac.ScopeDepartment, orgH.UpdateUser))
	mux.Handle("POST /api/v1/users/{id}/deactivate", guard("update", "users", rbac.ScopeDepartment, orgH.DeactivateUser))
}

func registerProjectRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, projH *projects.Handler) {
	if authH == nil || rbacSvc == nil || projH == nil {
		return
	}
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	ownerAdmin := func(fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequireOrganizationOwnerOrAdmin(rbacSvc)(fn))
	}

	mux.Handle("GET /api/v1/project-categories", guard("read", "projects", rbac.ScopeProject, projH.ListCategories))
	mux.Handle("POST /api/v1/project-categories", guard("create", "projects", rbac.ScopeDepartment, projH.CreateCategory))
	mux.Handle("PATCH /api/v1/project-categories/{id}", guard("update", "projects", rbac.ScopeDepartment, projH.UpdateCategory))

	mux.Handle("GET /api/v1/projects", guard("read", "projects", rbac.ScopeProject, projH.ListProjects))
	mux.Handle("POST /api/v1/projects", ownerAdmin(projH.CreateProject))
	mux.Handle("GET /api/v1/projects/{id}", guard("read", "projects", rbac.ScopeProject, projH.GetProject))
	// Update, members, and milestones enforce project-level role or department RBAC inside the service (FR-RBAC-03).
	mux.Handle("PATCH /api/v1/projects/{id}", authH.RequireAuth(http.HandlerFunc(projH.UpdateProject)))
	mux.Handle("DELETE /api/v1/projects/{id}", guard("delete", "projects", rbac.ScopeDepartment, projH.DeleteProject))

	mux.Handle("GET /api/v1/projects/{id}/members", guard("read", "projects", rbac.ScopeProject, projH.ListMembers))
	mux.Handle("POST /api/v1/projects/{id}/members", authH.RequireAuth(http.HandlerFunc(projH.AddMember)))
	mux.Handle("PATCH /api/v1/projects/{id}/members/{userId}", authH.RequireAuth(http.HandlerFunc(projH.UpdateMemberRole)))
	mux.Handle("DELETE /api/v1/projects/{id}/members/{userId}", authH.RequireAuth(http.HandlerFunc(projH.RemoveMember)))

	mux.Handle("GET /api/v1/projects/{id}/milestones", guard("read", "projects", rbac.ScopeProject, projH.ListMilestones))
	mux.Handle("POST /api/v1/projects/{id}/milestones", authH.RequireAuth(http.HandlerFunc(projH.CreateMilestone)))
	mux.Handle("PATCH /api/v1/projects/{id}/milestones/{milestoneId}", authH.RequireAuth(http.HandlerFunc(projH.UpdateMilestone)))
}

func registerTaskRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, taskH *tasks.Handler) {
	if authH == nil || rbacSvc == nil || taskH == nil {
		return
	}
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}

	mux.Handle("GET /api/v1/tasks", guard("read", "tasks", rbac.ScopeProject, taskH.ListTasks))
	mux.Handle("POST /api/v1/tasks", guard("create", "tasks", rbac.ScopeProject, taskH.CreateTask))
	mux.Handle("PATCH /api/v1/tasks/bulk", guard("update", "tasks", rbac.ScopeTeam, taskH.BulkUpdate))
	mux.Handle("GET /api/v1/tasks/{id}", guard("read", "tasks", rbac.ScopeProject, taskH.GetTask))
	mux.Handle("PATCH /api/v1/tasks/{id}", guard("update", "tasks", rbac.ScopeOwn, taskH.UpdateTask))
	mux.Handle("DELETE /api/v1/tasks/{id}", guard("delete", "tasks", rbac.ScopeTeam, taskH.ArchiveTask))

	mux.Handle("PUT /api/v1/tasks/{id}/assignees", guard("update", "tasks", rbac.ScopeOwn, taskH.AssignTask))
	mux.Handle("PATCH /api/v1/tasks/{id}/assignees/{userId}", guard("update", "tasks", rbac.ScopeOwn, taskH.UpdateAssigneeProgress))
	mux.Handle("DELETE /api/v1/tasks/{id}/assignees/{userId}", guard("update", "tasks", rbac.ScopeOwn, taskH.RemoveAssignee))

	mux.Handle("GET /api/v1/tasks/{id}/checklists", guard("read", "tasks", rbac.ScopeProject, taskH.ListChecklists))
	mux.Handle("POST /api/v1/tasks/{id}/checklists", guard("update", "tasks", rbac.ScopeOwn, taskH.CreateChecklist))
	mux.Handle("PATCH /api/v1/tasks/{id}/checklists/{itemId}", guard("update", "tasks", rbac.ScopeOwn, taskH.UpdateChecklist))
	mux.Handle("DELETE /api/v1/tasks/{id}/checklists/{itemId}", guard("update", "tasks", rbac.ScopeOwn, taskH.DeleteChecklist))

	mux.Handle("GET /api/v1/tasks/{id}/history", guard("read", "tasks", rbac.ScopeProject, taskH.ListHistory))
	mux.Handle("GET /api/v1/me/tasks", guard("read", "tasks", rbac.ScopeProject, taskH.ListMyTasks))
}

func registerPenaltyRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, penH *penalties.Handler) {
	if authH == nil || rbacSvc == nil || penH == nil {
		return
	}
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}

	mux.Handle("GET /api/v1/penalty-policies", guard("read", "penalty_policies", rbac.ScopeDepartment, penH.ListPolicies))
	mux.Handle("POST /api/v1/penalty-policies", guard("create", "penalty_policies", rbac.ScopeDepartment, penH.CreatePolicy))
	mux.Handle("PATCH /api/v1/penalty-policies/{id}", guard("update", "penalty_policies", rbac.ScopeDepartment, penH.UpdatePolicy))

	mux.Handle("GET /api/v1/penalties", guard("update", "evaluations", rbac.ScopeDepartment, penH.ListPenalties))
	mux.Handle("POST /api/v1/penalties/{id}/apply", guard("update", "evaluations", rbac.ScopeDepartment, penH.ApplyPenalty))
	mux.Handle("POST /api/v1/penalties/{id}/waive", guard("update", "evaluations", rbac.ScopeDepartment, penH.WaivePenalty))

	// /me/penalties enforces FR-EVL-11 visibility policy (HIDDEN by default) inside the service.
	mux.Handle("GET /api/v1/me/penalties", authH.RequireAuth(http.HandlerFunc(penH.ListMyPenalties)))
}

func registerEvaluationRoutes(mux *http.ServeMux, authH *auth.Handler, evalH *evaluations.Handler) {
	if authH == nil || evalH == nil {
		return
	}
	authOnly := func(fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(http.HandlerFunc(fn))
	}
	mux.Handle("GET /api/v1/evaluations/scores", authOnly(evalH.ListScores))
	mux.Handle("POST /api/v1/evaluations/scores", authOnly(evalH.UpsertScore))
	mux.Handle("GET /api/v1/evaluations/period", authOnly(evalH.GetPeriod))
	mux.Handle("PATCH /api/v1/evaluations/period", authOnly(evalH.UpdatePeriod))
	mux.Handle("GET /api/v1/evaluations/models", authOnly(evalH.ListModels))
	mux.Handle("PATCH /api/v1/evaluations/models/{id}", authOnly(evalH.UpdateModel))
	mux.Handle("GET /api/v1/evaluations/reports", authOnly(evalH.Reports))
}

func registerWorkLogRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, wlH *worklogs.Handler) {
	if authH == nil || rbacSvc == nil || wlH == nil {
		return
	}
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}

	mux.Handle("GET /api/v1/work-logs", guard("read", "work_logs", rbac.ScopeOwn, wlH.ListWorkLogs))
	mux.Handle("GET /api/v1/work-logs/review-queue", guard("update", "work_logs", rbac.ScopeTeam, wlH.ListReviewQueue))
	mux.Handle("POST /api/v1/work-logs", guard("create", "work_logs", rbac.ScopeOwn, wlH.CreateWorkLog))
	mux.Handle("PATCH /api/v1/work-logs/{id}", guard("update", "work_logs", rbac.ScopeOwn, wlH.UpdateWorkLog))
	mux.Handle("DELETE /api/v1/work-logs/{id}", guard("update", "work_logs", rbac.ScopeOwn, wlH.DeleteWorkLog))
	mux.Handle("POST /api/v1/work-logs/{id}/approve", guard("update", "work_logs", rbac.ScopeTeam, wlH.ApproveWorkLog))
	mux.Handle("POST /api/v1/work-logs/{id}/reject", guard("update", "work_logs", rbac.ScopeTeam, wlH.RejectWorkLog))
	mux.Handle("GET /api/v1/me/work-logs", guard("read", "work_logs", rbac.ScopeOwn, wlH.ListMyWorkLogs))
	mux.Handle("GET /api/v1/me/missing-logs", guard("read", "work_logs", rbac.ScopeOwn, wlH.ListMyMissingLogs))

	mux.Handle("GET /api/v1/time-entries", guard("read", "work_logs", rbac.ScopeOwn, wlH.ListTimeEntries))
	mux.Handle("POST /api/v1/time-entries", guard("create", "work_logs", rbac.ScopeOwn, wlH.CreateTimeEntry))
	mux.Handle("PATCH /api/v1/time-entries/{id}", guard("update", "work_logs", rbac.ScopeOwn, wlH.UpdateTimeEntry))

	mux.Handle("GET /api/v1/work-periods", guard("read", "work_logs", rbac.ScopeOwn, wlH.ListWorkPeriods))
	mux.Handle("POST /api/v1/work-periods", guard("update", "work_logs", rbac.ScopeDepartment, wlH.CreateWorkPeriod))
	mux.Handle("PATCH /api/v1/work-periods/{id}", guard("update", "work_logs", rbac.ScopeDepartment, wlH.UpdateWorkPeriod))
}

func registerAuditCollabDashboardRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, auditH *audit.Handler, collabH *collaboration.Handler, dashH *dashboards.Handler) {
	if authH == nil || rbacSvc == nil {
		return
	}
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}

	if auditH != nil {
		mux.Handle("GET /api/v1/audit", guard("read", "audit_log", rbac.ScopeDepartment, auditH.SearchAudit))
	}
	if collabH != nil {
		mux.Handle("GET /api/v1/tasks/{id}/comments", guard("read", "tasks", rbac.ScopeProject, collabH.ListComments))
		mux.Handle("POST /api/v1/tasks/{id}/comments", guard("update", "tasks", rbac.ScopeOwn, collabH.CreateComment))
		mux.Handle("GET /api/v1/tasks/{id}/activity", guard("read", "tasks", rbac.ScopeProject, collabH.ListActivity))
	}
	if dashH != nil {
		mux.Handle("GET /api/v1/dashboards/me", guard("read", "reports", rbac.ScopeOwn, dashH.GetMyDashboard))
		mux.Handle("GET /api/v1/dashboards/projects/{id}", guard("read", "reports", rbac.ScopeOwn, dashH.GetProjectDashboard))
	}
}

func registerNotificationRoutes(mux *http.ServeMux, authH *auth.Handler, notifH *notifications.Handler) {
	if authH == nil || notifH == nil {
		return
	}
	mux.Handle("GET /api/v1/me/notifications", authH.RequireAuth(http.HandlerFunc(notifH.ListMyNotifications)))
	mux.Handle("PATCH /api/v1/me/notifications/{id}/read", authH.RequireAuth(http.HandlerFunc(notifH.MarkRead)))
	mux.Handle("POST /api/v1/me/notifications/read-all", authH.RequireAuth(http.HandlerFunc(notifH.MarkAllRead)))
	mux.Handle("GET /api/v1/me/notification-prefs", authH.RequireAuth(http.HandlerFunc(notifH.ListPrefs)))
	mux.Handle("PUT /api/v1/me/notification-prefs", authH.RequireAuth(http.HandlerFunc(notifH.UpsertPref)))
}

func registerTelegramRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, telegramH *telegram.Handler) {
	if telegramH == nil {
		return
	}
	mux.Handle("POST /api/v1/telegram/webhook", http.HandlerFunc(telegramH.Webhook))
	if authH == nil {
		return
	}
	limiter := helpers.NewRateLimiter(10, time.Minute).Middleware("telegram_link")
	mux.Handle("GET /api/v1/me/telegram", authH.RequireAuth(http.HandlerFunc(telegramH.LinkStatus)))
	mux.Handle("POST /api/v1/me/telegram/link", limiter(authH.RequireAuth(http.HandlerFunc(telegramH.StartLink))))
	mux.Handle("DELETE /api/v1/me/telegram", limiter(authH.RequireAuth(http.HandlerFunc(telegramH.Unlink))))

	if rbacSvc != nil {
		guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
			return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
		}
		mux.Handle("GET /api/v1/admin/integrations/telegram", guard("read", "integrations", rbac.ScopeOrganization, telegramH.GetAdminConfig))
		mux.Handle("GET /api/v1/admin/integrations/telegram/links", guard("read", "integrations", rbac.ScopeOrganization, telegramH.ListLinks))
		mux.Handle("PUT /api/v1/admin/integrations/telegram", guard("update", "integrations", rbac.ScopeOrganization, telegramH.UpdateAdminConfig))
		mux.Handle("PATCH /api/v1/admin/integrations/telegram", guard("update", "integrations", rbac.ScopeOrganization, telegramH.UpdateAdminConfig))
		mux.Handle("POST /api/v1/admin/integrations/telegram/verify", guard("update", "integrations", rbac.ScopeOrganization, telegramH.VerifyAdminConfig))
	}
}

func registerAIRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, aiH *ai.Handler) {
	if authH == nil || aiH == nil {
		return
	}
	mux.Handle("GET /api/v1/ai/status", authH.RequireAuth(http.HandlerFunc(aiH.Status)))
	mux.Handle("POST /api/v1/ai/chat", authH.RequireAuth(http.HandlerFunc(aiH.Chat)))
	mux.Handle("POST /api/v1/ai/feedback", authH.RequireAuth(http.HandlerFunc(aiH.SubmitFeedback)))
	mux.Handle("POST /api/v1/ai/proposals/{id}/confirm", authH.RequireAuth(http.HandlerFunc(aiH.ConfirmProposal)))
	mux.Handle("POST /api/v1/ai/proposals/{id}/reject", authH.RequireAuth(http.HandlerFunc(aiH.RejectProposal)))
	if rbacSvc != nil {
		guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
			return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
		}
		mux.Handle("GET /api/v1/ai/settings", guard("read", "integrations", rbac.ScopeOrganization, aiH.GetSettings))
		mux.Handle("PUT /api/v1/ai/settings", guard("update", "integrations", rbac.ScopeOrganization, aiH.UpdateSettings))
		mux.Handle("PATCH /api/v1/ai/settings", guard("update", "integrations", rbac.ScopeOrganization, aiH.UpdateSettings))
		mux.Handle("GET /api/v1/ai/usage", guard("read", "integrations", rbac.ScopeOrganization, aiH.GetUsage))
	}
}

func registerImportRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, impH *imports.Handler) {
	if authH == nil || rbacSvc == nil || impH == nil {
		return
	}
	uploadRL := helpers.NewRateLimiter(10, time.Minute).Middleware("import_ip")
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	ownerAdmin := func(fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequireOrganizationOwnerOrAdmin(rbacSvc)(fn))
	}

	mux.Handle("POST /api/v1/imports", uploadRL(ownerAdmin(impH.Upload)))
	mux.Handle("GET /api/v1/imports/{id}", guard("read", "imports", rbac.ScopeOrganization, impH.GetBatch))
	mux.Handle("POST /api/v1/imports/{id}/commit", ownerAdmin(impH.Commit))
	mux.Handle("POST /api/v1/imports/{id}/rollback", ownerAdmin(impH.Rollback))
}

func registerInvitationRoutes(mux *http.ServeMux, authH *auth.Handler, rbacSvc *rbac.Service, invH *invitations.Handler) {
	if authH == nil || rbacSvc == nil || invH == nil {
		return
	}
	pubRL := invH.PublicIPRateLimit()
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	ownerAdmin := func(fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequireOrganizationOwnerOrAdmin(rbacSvc)(fn))
	}

	mux.Handle("GET /api/v1/invitations/validate", pubRL(http.HandlerFunc(invH.Validate)))
	mux.Handle("POST /api/v1/auth/accept-invite", pubRL(http.HandlerFunc(invH.AcceptInvite)))

	mux.Handle("POST /api/v1/invitations", ownerAdmin(invH.Create))
	mux.Handle("GET /api/v1/invitations", guard("read", "invitations", rbac.ScopeDepartment, invH.List))
	mux.Handle("POST /api/v1/invitations/{id}/resend", guard("update", "invitations", rbac.ScopeDepartment, invH.Resend))
	mux.Handle("DELETE /api/v1/invitations/{id}", guard("delete", "invitations", rbac.ScopeDepartment, invH.Revoke))
}

func healthHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func readyHandler(pool *pgxpool.Pool, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			helpers.WriteProblem(w, http.StatusServiceUnavailable, "NOT_READY", "Database pool is not initialized")
			return
		}
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(pingCtx); err != nil {
			if logger != nil {
				logger.Warn("readiness_db_unavailable", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
			}
			helpers.WriteProblem(w, http.StatusServiceUnavailable, "NOT_READY", "Database connection unavailable")
			return
		}
		_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}
