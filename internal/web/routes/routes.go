package routes

import (
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/web/handlers"
	"github.com/twooding/anthesis/internal/web/middleware"
	"github.com/twooding/anthesis/internal/web/models"
	csrf "github.com/utrack/gin-csrf"
)

// ServerAPI is the subset of *Server methods the routes need
type ServerAPI interface {
	SetupRequiredMiddleware() gin.HandlerFunc
	SetupPage(*gin.Context)
	ProcessSetup(*gin.Context)
	LoginPage(*gin.Context)
	SSOLogin(*gin.Context)
	SSOCallback(*gin.Context)
	SSODiscover(*gin.Context)
	ManageUsers(*gin.Context)
	GetStatsHandler(*gin.Context)
	HealthCheck(*gin.Context)
	ListPlaybooks(*gin.Context)
	GetPlaybook(*gin.Context)
	CreatePlaybook(*gin.Context)
	UpdatePlaybook(*gin.Context)
	DeletePlaybook(*gin.Context)
	ImportPlaybook(*gin.Context)
	ValidatePlaybook(*gin.Context)
	ExecutePlaybook(*gin.Context)
	PlanPlaybook(*gin.Context)
	ManagePlaybooks(*gin.Context)
	ListTemplates(*gin.Context)
	GetTemplate(*gin.Context)
	CreateTemplate(*gin.Context)
	UpdateTemplate(*gin.Context)
	DeleteTemplate(*gin.Context)
	ManageTemplates(*gin.Context)
	GetInventory(*gin.Context)
	AddHost(*gin.Context)
	UpdateHost(*gin.Context)
	DeleteHost(*gin.Context)
	AddHostRange(*gin.Context)
	UpdateHostRange(*gin.Context)
	DeleteHostRange(*gin.Context)
	ImportInventory(*gin.Context)
	ExportInventory(*gin.Context)
	AddInventoryGroup(*gin.Context)
	UpdateInventoryGroup(*gin.Context)
	DeleteInventoryGroup(*gin.Context)
	ManageInventory(*gin.Context)
	GetExecutions(*gin.Context)
	ClearExecutions(*gin.Context)
	StopExecution(*gin.Context)
	ManageExecutions(*gin.Context)
	ListScheduledJobs(*gin.Context)
	GetScheduledJob(*gin.Context)
	CreateScheduledJob(*gin.Context)
	UpdateScheduledJob(*gin.Context)
	DeleteScheduledJob(*gin.Context)
	ManageScheduledJobs(*gin.Context)
	UpdateSettings(*gin.Context)
	ManageSettings(*gin.Context)
	ResetDatabase(*gin.Context)
	ListSSHKeys(*gin.Context)
}

// SetupRoutes configures the API routes
func SetupRoutes(router *gin.Engine, s ServerAPI, h *handlers.Handlers, staticFS fs.FS, loginRL *middleware.RateLimiter, inactivityTimeout, sessionTimeout int, sessionSecret string) {
	// Serve static files (CSS, JS) directly from the embedded binary
	router.StaticFS("/static", http.FS(staticFS))

	// Inject the setup-required middleware before auth routes
	router.Use(s.SetupRequiredMiddleware())

	// CSRF Middleware
	router.Use(csrf.Middleware(csrf.Options{
		Secret: sessionSecret,
		ErrorFunc: func(c *gin.Context) {
			c.String(400, "CSRF token mismatch")
			c.Abort()
		},
	}))

	router.Use(func(c *gin.Context) {
		c.Set("csrf", csrf.GetToken(c))
		c.Next()
	})

	// Setup routes
	router.GET("/setup", s.SetupPage)
	router.POST("/setup", s.ProcessSetup)

	// Public routes
	router.GET("/login", s.LoginPage)
	router.POST("/login", middleware.RateLimit(loginRL), h.Auth.Login)
	router.POST("/logout", h.Auth.Logout)

	// OAuth2 / SSO endpoints
	router.GET("/sso/login", s.SSOLogin)
	router.GET("/sso/callback", s.SSOCallback)

	// Protected routes (require authentication)
	protected := router.Group("/")
	protected.Use(middleware.AuthRequired(inactivityTimeout, sessionTimeout, h.Auth.LookupUser))
	protected.Use(middleware.InjectUserContext())
	{
		// Dashboard — handles its own permission checks and redirects
		protected.GET("/", h.Dashboard.Dashboard)

		// Playbook pages
		protected.GET("/manage/playbooks", middleware.RequirePermissionPage(models.PermPlaybookRead, "/"), s.ManagePlaybooks)

		// Template pages
		protected.GET("/manage/templates", middleware.RequirePermissionPage(models.PermPlaybookRead, "/"), s.ManageTemplates)

		// Inventory pages
		protected.GET("/manage/inventory", middleware.RequirePermissionPage(models.PermInventoryRead, "/"), s.ManageInventory)

		// Execution pages
		protected.GET("/manage/executions", middleware.RequirePermissionPage(models.PermExecutionsRead, "/"), s.ManageExecutions)

		// Scheduled jobs pages
		protected.GET("/manage/scheduled-jobs", middleware.RequirePermissionPage(models.PermScheduledJobsRead, "/"), s.ManageScheduledJobs)

		// Settings page (admin only)
		protected.GET("/manage/settings", middleware.RequirePermissionPage(models.PermSettingsManage, "/"), s.ManageSettings)

		// Users page (admin only)
		protected.GET("/manage/users", middleware.RequirePermissionPage(models.PermUsersManage, "/"), s.ManageUsers)
	}

	// API v1 routes (some protected)
	v1 := router.Group("/api/v1")
	{
		v1.GET("/health", s.HealthCheck)
	}

	// Protected API routes
	protectedAPI := router.Group("/api/v1")
	protectedAPI.Use(middleware.APIAuthRequired(inactivityTimeout, sessionTimeout, h.Auth.LookupUser))
	protectedAPI.Use(middleware.InjectUserContext())
	{
		// Playbook read operations
		protectedAPI.GET("/playbooks", middleware.RequirePermission(models.PermPlaybookRead), s.ListPlaybooks)
		protectedAPI.GET("/playbooks/:id", middleware.RequirePermission(models.PermPlaybookRead), s.GetPlaybook)

		// Inventory read operations
		protectedAPI.GET("/inventory", middleware.RequirePermission(models.PermInventoryRead), s.GetInventory)
		protectedAPI.GET("/inventory/export", middleware.RequirePermission(models.PermInventoryExport), s.ExportInventory)

		// Execution read operations
		protectedAPI.GET("/executions", middleware.RequirePermission(models.PermExecutionsRead), s.GetExecutions)

		// Stats endpoint (dashboard read)
		protectedAPI.GET("/stats", middleware.RequirePermission(models.PermDashboardRead), s.GetStatsHandler)

		// Scheduled jobs read operations
		protectedAPI.GET("/scheduled-jobs", middleware.RequirePermission(models.PermScheduledJobsRead), s.ListScheduledJobs)
		protectedAPI.GET("/scheduled-jobs/:id", middleware.RequirePermission(models.PermScheduledJobsRead), s.GetScheduledJob)

		// Operator-only read operations
		protectedAPI.GET("/ssh-keys", middleware.RequirePermission(models.PermInventoryWrite), s.ListSSHKeys) // Reusing write perm as "elevated read" for keys

		// Playbook write operations (admin + operator)
		protectedAPI.POST("/playbooks", middleware.RequirePermission(models.PermPlaybookWrite), s.CreatePlaybook)
		protectedAPI.POST("/playbooks/import", middleware.RequirePermission(models.PermPlaybookWrite), s.ImportPlaybook)
		protectedAPI.POST("/playbooks/validate", middleware.RequirePermission(models.PermPlaybookWrite), s.ValidatePlaybook)
		protectedAPI.PUT("/playbooks/:id", middleware.RequirePermission(models.PermPlaybookWrite), s.UpdatePlaybook)
		protectedAPI.DELETE("/playbooks/:id", middleware.RequirePermission(models.PermPlaybookWrite), s.DeletePlaybook)

		// Template operations (same permission set as playbook authoring)
		protectedAPI.GET("/templates", middleware.RequirePermission(models.PermPlaybookRead), s.ListTemplates)
		protectedAPI.GET("/templates/:id", middleware.RequirePermission(models.PermPlaybookRead), s.GetTemplate)
		protectedAPI.POST("/templates", middleware.RequirePermission(models.PermPlaybookWrite), s.CreateTemplate)
		protectedAPI.PUT("/templates/:id", middleware.RequirePermission(models.PermPlaybookWrite), s.UpdateTemplate)
		protectedAPI.DELETE("/templates/:id", middleware.RequirePermission(models.PermPlaybookWrite), s.DeleteTemplate)

		// Playbook execution (admin + operator)
		protectedAPI.POST("/playbooks/:id/execute", middleware.RequirePermission(models.PermPlaybookExecute), s.ExecutePlaybook)
		protectedAPI.POST("/playbooks/:id/plan", middleware.RequirePermission(models.PermPlaybookExecute), s.PlanPlaybook)

		// Inventory write operations (admin + operator)
		protectedAPI.POST("/inventory", middleware.RequirePermission(models.PermInventoryWrite), s.AddHost)
		protectedAPI.POST("/inventory/import", middleware.RequirePermission(models.PermInventoryWrite), s.ImportInventory)
		protectedAPI.POST("/inventory/range", middleware.RequirePermission(models.PermInventoryWrite), s.AddHostRange)
		protectedAPI.PUT("/inventory/range/:id", middleware.RequirePermission(models.PermInventoryWrite), s.UpdateHostRange)
		protectedAPI.DELETE("/inventory/range/:id", middleware.RequirePermission(models.PermInventoryWrite), s.DeleteHostRange)
		protectedAPI.POST("/inventory/groups", middleware.RequirePermission(models.PermInventoryWrite), s.AddInventoryGroup)
		protectedAPI.PUT("/inventory/groups/:id", middleware.RequirePermission(models.PermInventoryWrite), s.UpdateInventoryGroup)
		protectedAPI.DELETE("/inventory/groups/:id", middleware.RequirePermission(models.PermInventoryWrite), s.DeleteInventoryGroup)
		protectedAPI.PUT("/inventory/:id", middleware.RequirePermission(models.PermInventoryWrite), s.UpdateHost)
		protectedAPI.DELETE("/inventory/:id", middleware.RequirePermission(models.PermInventoryWrite), s.DeleteHost)

		// Execution management (admin + operator)
		protectedAPI.DELETE("/executions", middleware.RequirePermission(models.PermExecutionsManage), s.ClearExecutions)
		protectedAPI.POST("/executions/:id/stop", middleware.RequirePermission(models.PermExecutionsManage), s.StopExecution)

		// Scheduled jobs write (admin + operator)
		protectedAPI.POST("/scheduled-jobs", middleware.RequirePermission(models.PermScheduledJobsWrite), s.CreateScheduledJob)
		protectedAPI.PUT("/scheduled-jobs/:id", middleware.RequirePermission(models.PermScheduledJobsWrite), s.UpdateScheduledJob)
		protectedAPI.DELETE("/scheduled-jobs/:id", middleware.RequirePermission(models.PermScheduledJobsWrite), s.DeleteScheduledJob)

		// Settings (admin only)
		protectedAPI.POST("/settings", middleware.RequirePermission(models.PermSettingsManage), s.UpdateSettings)

		// SSO discovery for auto-filling OAuth2 endpoints (admin only)
		protectedAPI.POST("/sso/discover", middleware.RequirePermission(models.PermSettingsManage), s.SSODiscover)

		// Database reset (admin only)
		protectedAPI.POST("/database/reset", middleware.RequirePermission(models.PermDatabaseReset), s.ResetDatabase)

		// User management (admin only)
		protectedAPI.GET("/users", middleware.RequirePermission(models.PermUsersManage), h.Users.ListUsers)
		protectedAPI.POST("/users", middleware.RequirePermission(models.PermUsersManage), h.Users.CreateUser)
		protectedAPI.PUT("/users/:id", middleware.RequirePermission(models.PermUsersManage), h.Users.UpdateUser)
		protectedAPI.DELETE("/users/:id", middleware.RequirePermission(models.PermUsersManage), h.Users.DeleteUser)
		protectedAPI.GET("/roles", middleware.RequirePermission(models.PermUsersManage), h.Users.GetRoles)

		// Custom role management (admin only)
		protectedAPI.GET("/custom-roles", middleware.RequirePermission(models.PermRolesManage), h.Roles.ListRoles)
		protectedAPI.GET("/permissions", middleware.RequirePermission(models.PermRolesManage), h.Roles.ListPermissions)
		protectedAPI.POST("/custom-roles", middleware.RequirePermission(models.PermRolesManage), h.Roles.CreateRole)
		protectedAPI.PUT("/custom-roles/:id", middleware.RequirePermission(models.PermRolesManage), h.Roles.UpdateRole)
		protectedAPI.DELETE("/custom-roles/:id", middleware.RequirePermission(models.PermRolesManage), h.Roles.DeleteRole)
	}
}
