package routes

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/web/middleware"
	"github.com/twooding/anthesis/internal/web/models"
	csrf "github.com/utrack/gin-csrf"
)

// SetupRoutes configures the API routes
func SetupRoutes(router *gin.Engine, s interface{}, inactivityTimeout int, sessionSecret string) {
	// Serve static files (CSS, JS, etc.)
	router.Static("/static", "./internal/web/static")

	// Rate limiter: allow 10 login attempts per IP per 15 minutes
	loginRL := middleware.NewRateLimiter(10, 15*time.Minute)

	// Inject the setup-required middleware before auth routes
	router.Use(s.(interface{ SetupRequiredMiddleware() gin.HandlerFunc }).SetupRequiredMiddleware())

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
	router.GET("/setup", s.(interface{ SetupPage(*gin.Context) }).SetupPage)
	router.POST("/setup", s.(interface{ ProcessSetup(*gin.Context) }).ProcessSetup)

	// Public routes
	router.GET("/login", s.(interface{ LoginPage(*gin.Context) }).LoginPage)
	router.POST("/login", middleware.RateLimit(loginRL), s.(interface{ Login(*gin.Context) }).Login)
	router.POST("/logout", s.(interface{ Logout(*gin.Context) }).Logout)

	// OAuth2 / SSO endpoints
	router.GET("/sso/login", s.(interface{ SSOLogin(*gin.Context) }).SSOLogin)
	router.GET("/sso/callback", s.(interface{ SSOCallback(*gin.Context) }).SSOCallback)

	// Protected routes (require authentication)
	protected := router.Group("/")
	protected.Use(middleware.AuthRequired(inactivityTimeout))
	protected.Use(middleware.InjectUserContext())
	{
		// Dashboard — handles its own permission checks and redirects
		protected.GET("/", s.(interface{ Dashboard(*gin.Context) }).Dashboard)

		// Playbook pages
		protected.GET("/manage/playbooks", middleware.RequirePermissionPage(models.PermPlaybookRead, "/"), s.(interface{ ManagePlaybooks(*gin.Context) }).ManagePlaybooks)

		// Inventory pages
		protected.GET("/manage/inventory", middleware.RequirePermissionPage(models.PermInventoryRead, "/"), s.(interface{ ManageInventory(*gin.Context) }).ManageInventory)

		// Execution pages
		protected.GET("/manage/executions", middleware.RequirePermissionPage(models.PermExecutionsRead, "/"), s.(interface{ ManageExecutions(*gin.Context) }).ManageExecutions)

		// Scheduled jobs pages
		protected.GET("/manage/scheduled-jobs", middleware.RequirePermissionPage(models.PermScheduledJobsRead, "/"), s.(interface{ ManageScheduledJobs(*gin.Context) }).ManageScheduledJobs)

		// Settings page (admin only)
		protected.GET("/manage/settings", middleware.RequirePermissionPage(models.PermSettingsManage, "/"), s.(interface{ ManageSettings(*gin.Context) }).ManageSettings)

		// Users page (admin only)
		protected.GET("/manage/users", middleware.RequirePermissionPage(models.PermUsersManage, "/"), s.(interface{ ManageUsers(*gin.Context) }).ManageUsers)
	}

	// API v1 routes (some protected)
	v1 := router.Group("/api/v1")
	{
		v1.GET("/health", s.(interface{ HealthCheck(*gin.Context) }).HealthCheck)
	}

	// Protected API routes
	protectedAPI := router.Group("/api/v1")
	protectedAPI.Use(middleware.APIAuthRequired(inactivityTimeout))
	protectedAPI.Use(middleware.InjectUserContext())
	{
		// Playbook read operations
		protectedAPI.GET("/playbooks", middleware.RequirePermission(models.PermPlaybookRead), s.(interface{ ListPlaybooks(*gin.Context) }).ListPlaybooks)
		protectedAPI.GET("/playbooks/:id", middleware.RequirePermission(models.PermPlaybookRead), s.(interface{ GetPlaybook(*gin.Context) }).GetPlaybook)

		// Inventory read operations
		protectedAPI.GET("/inventory", middleware.RequirePermission(models.PermInventoryRead), s.(interface{ GetInventory(*gin.Context) }).GetInventory)

		// Execution read operations
		protectedAPI.GET("/executions", middleware.RequirePermission(models.PermExecutionsRead), s.(interface{ GetExecutions(*gin.Context) }).GetExecutions)

		// Stats endpoint (dashboard read)
		protectedAPI.GET("/stats", middleware.RequirePermission(models.PermDashboardRead), s.(interface{ GetStatsHandler(*gin.Context) }).GetStatsHandler)

		// Scheduled jobs read operations
		protectedAPI.GET("/scheduled-jobs", middleware.RequirePermission(models.PermScheduledJobsRead), s.(interface{ ListScheduledJobs(*gin.Context) }).ListScheduledJobs)
		protectedAPI.GET("/scheduled-jobs/:id", middleware.RequirePermission(models.PermScheduledJobsRead), s.(interface{ GetScheduledJob(*gin.Context) }).GetScheduledJob)

		// Operator-only read operations
		protectedAPI.GET("/ssh-keys", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ ListSSHKeys(*gin.Context) }).ListSSHKeys) // Reusing write perm as "elevated read" for keys

		// Playbook write operations (admin + operator)
		protectedAPI.POST("/playbooks", middleware.RequirePermission(models.PermPlaybookWrite), s.(interface{ CreatePlaybook(*gin.Context) }).CreatePlaybook)
		protectedAPI.POST("/playbooks/import", middleware.RequirePermission(models.PermPlaybookWrite), s.(interface{ ImportPlaybook(*gin.Context) }).ImportPlaybook)
		protectedAPI.PUT("/playbooks/:id", middleware.RequirePermission(models.PermPlaybookWrite), s.(interface{ UpdatePlaybook(*gin.Context) }).UpdatePlaybook)
		protectedAPI.DELETE("/playbooks/:id", middleware.RequirePermission(models.PermPlaybookWrite), s.(interface{ DeletePlaybook(*gin.Context) }).DeletePlaybook)

		// Playbook execution (admin + operator)
		protectedAPI.POST("/playbooks/:id/execute", middleware.RequirePermission(models.PermPlaybookExecute), s.(interface{ ExecutePlaybook(*gin.Context) }).ExecutePlaybook)
		protectedAPI.POST("/playbooks/:id/plan", middleware.RequirePermission(models.PermPlaybookExecute), s.(interface{ PlanPlaybook(*gin.Context) }).PlanPlaybook)

		// Inventory write operations (admin + operator)
		protectedAPI.POST("/inventory", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ AddHost(*gin.Context) }).AddHost)
		protectedAPI.POST("/inventory/import", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ ImportInventory(*gin.Context) }).ImportInventory)
		protectedAPI.POST("/inventory/range", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ AddHostRange(*gin.Context) }).AddHostRange)
		protectedAPI.PUT("/inventory/range/:id", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ UpdateHostRange(*gin.Context) }).UpdateHostRange)
		protectedAPI.DELETE("/inventory/range/:id", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ DeleteHostRange(*gin.Context) }).DeleteHostRange)
		protectedAPI.POST("/inventory/groups", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ AddInventoryGroup(*gin.Context) }).AddInventoryGroup)
		protectedAPI.PUT("/inventory/groups/:id", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ UpdateInventoryGroup(*gin.Context) }).UpdateInventoryGroup)
		protectedAPI.DELETE("/inventory/groups/:id", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ DeleteInventoryGroup(*gin.Context) }).DeleteInventoryGroup)
		protectedAPI.PUT("/inventory/:id", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ UpdateHost(*gin.Context) }).UpdateHost)
		protectedAPI.DELETE("/inventory/:id", middleware.RequirePermission(models.PermInventoryWrite), s.(interface{ DeleteHost(*gin.Context) }).DeleteHost)

		// Execution management (admin + operator)
		protectedAPI.DELETE("/executions", middleware.RequirePermission(models.PermExecutionsManage), s.(interface{ ClearExecutions(*gin.Context) }).ClearExecutions)
		protectedAPI.POST("/executions/:id/stop", middleware.RequirePermission(models.PermExecutionsManage), s.(interface{ StopExecution(*gin.Context) }).StopExecution)

		// Scheduled jobs write (admin + operator)
		protectedAPI.POST("/scheduled-jobs", middleware.RequirePermission(models.PermScheduledJobsWrite), s.(interface{ CreateScheduledJob(*gin.Context) }).CreateScheduledJob)
		protectedAPI.PUT("/scheduled-jobs/:id", middleware.RequirePermission(models.PermScheduledJobsWrite), s.(interface{ UpdateScheduledJob(*gin.Context) }).UpdateScheduledJob)
		protectedAPI.DELETE("/scheduled-jobs/:id", middleware.RequirePermission(models.PermScheduledJobsWrite), s.(interface{ DeleteScheduledJob(*gin.Context) }).DeleteScheduledJob)

		// Settings (admin only)
		protectedAPI.POST("/settings", middleware.RequirePermission(models.PermSettingsManage), s.(interface{ UpdateSettings(*gin.Context) }).UpdateSettings)

		// SSO discovery for auto-filling OAuth2 endpoints (admin only)
		protectedAPI.POST("/sso/discover", middleware.RequirePermission(models.PermSettingsManage), s.(interface{ SSODiscover(*gin.Context) }).SSODiscover)

		// Database reset (admin only)
		protectedAPI.POST("/database/reset", middleware.RequirePermission(models.PermDatabaseReset), s.(interface{ ResetDatabase(*gin.Context) }).ResetDatabase)

		// User management (admin only)
		protectedAPI.GET("/users", middleware.RequirePermission(models.PermUsersManage), s.(interface{ ListUsers(*gin.Context) }).ListUsers)
		protectedAPI.POST("/users", middleware.RequirePermission(models.PermUsersManage), s.(interface{ CreateUser(*gin.Context) }).CreateUser)
		protectedAPI.PUT("/users/:id", middleware.RequirePermission(models.PermUsersManage), s.(interface{ UpdateUser(*gin.Context) }).UpdateUser)
		protectedAPI.DELETE("/users/:id", middleware.RequirePermission(models.PermUsersManage), s.(interface{ DeleteUser(*gin.Context) }).DeleteUser)
		protectedAPI.GET("/roles", middleware.RequirePermission(models.PermUsersManage), s.(interface{ GetRoles(*gin.Context) }).GetRoles)

		// Custom role management (admin only)
		protectedAPI.GET("/custom-roles", middleware.RequirePermission(models.PermRolesManage), s.(interface{ ListAllRoles(*gin.Context) }).ListAllRoles)
		protectedAPI.GET("/permissions", middleware.RequirePermission(models.PermRolesManage), s.(interface{ ListPermissions(*gin.Context) }).ListPermissions)
		protectedAPI.POST("/custom-roles", middleware.RequirePermission(models.PermRolesManage), s.(interface{ CreateRole(*gin.Context) }).CreateRole)
		protectedAPI.PUT("/custom-roles/:id", middleware.RequirePermission(models.PermRolesManage), s.(interface{ UpdateRole(*gin.Context) }).UpdateRole)
		protectedAPI.DELETE("/custom-roles/:id", middleware.RequirePermission(models.PermRolesManage), s.(interface{ DeleteRole(*gin.Context) }).DeleteRole)
	}
}
