package routes

import (
	"time"

	"github.com/gin-gonic/gin"
	csrf "github.com/utrack/gin-csrf"
	"github.com/twooding/anthesis/internal/web/middleware"
	"github.com/twooding/anthesis/internal/web/models"
)

// SetupRoutes configures the API routes
func SetupRoutes(router *gin.Engine, s interface{}, inactivityTimeout int, sessionSecret string) {
	// Serve static files (CSS, JS, etc.)
	router.Static("/static", "./internal/web/static")

	// Rate limiter: allow 10 login attempts per IP per 15 minutes
	loginRL := middleware.NewRateLimiter(10, 15*time.Minute)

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

	// Public routes
	router.GET("/login", s.(interface{ LoginPage(*gin.Context) }).LoginPage)
	router.POST("/login", middleware.RateLimit(loginRL), s.(interface{ Login(*gin.Context) }).Login)
	router.GET("/logout", s.(interface{ Logout(*gin.Context) }).Logout)
	router.POST("/logout", s.(interface{ Logout(*gin.Context) }).Logout)

	// Protected routes (require authentication)
	protected := router.Group("/")
	protected.Use(middleware.AuthRequired(inactivityTimeout))
	protected.Use(middleware.InjectUserContext())
	{
		protected.GET("/", s.(interface{ Dashboard(*gin.Context) }).Dashboard)
		protected.GET("/manage/playbooks", s.(interface{ ManagePlaybooks(*gin.Context) }).ManagePlaybooks)
		protected.GET("/manage/inventory", s.(interface{ ManageInventory(*gin.Context) }).ManageInventory)
		protected.GET("/manage/executions", s.(interface{ ManageExecutions(*gin.Context) }).ManageExecutions)
		protected.GET("/manage/scheduled-jobs", s.(interface{ ManageScheduledJobs(*gin.Context) }).ManageScheduledJobs)

		// Admin-only pages
		adminPages := protected.Group("/")
		adminPages.Use(middleware.RequirePermissionPage(models.PermSettingsManage))
		{
			adminPages.GET("/manage/settings", s.(interface{ ManageSettings(*gin.Context) }).ManageSettings)
		}

		userPages := protected.Group("/")
		userPages.Use(middleware.RequirePermissionPage(models.PermUsersManage))
		{
			userPages.GET("/manage/users", s.(interface{ ManageUsers(*gin.Context) }).ManageUsers)
		}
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
		// Read-only endpoints (all authenticated users)
		protectedAPI.GET("/playbooks", s.(interface{ ListPlaybooks(*gin.Context) }).ListPlaybooks)
		protectedAPI.GET("/playbooks/:id", s.(interface{ GetPlaybook(*gin.Context) }).GetPlaybook)
		protectedAPI.GET("/inventory", s.(interface{ GetInventory(*gin.Context) }).GetInventory)
		protectedAPI.GET("/executions", s.(interface{ GetExecutions(*gin.Context) }).GetExecutions)
		protectedAPI.GET("/stats", s.(interface{ GetStatsHandler(*gin.Context) }).GetStatsHandler)
		protectedAPI.GET("/scheduled-jobs", s.(interface{ ListScheduledJobs(*gin.Context) }).ListScheduledJobs)
		protectedAPI.GET("/scheduled-jobs/:id", s.(interface{ GetScheduledJob(*gin.Context) }).GetScheduledJob)

		// Operator-only read operations
		operatorRead := protectedAPI.Group("/")
		operatorRead.Use(middleware.RequirePermission(models.PermInventoryWrite)) // Reusing write perm as "elevated read" for keys
		{
			operatorRead.GET("/ssh-keys", s.(interface{ ListSSHKeys(*gin.Context) }).ListSSHKeys)
		}

		// Playbook write operations (admin + operator)
		playbookWrite := protectedAPI.Group("/")
		playbookWrite.Use(middleware.RequirePermission(models.PermPlaybookWrite))
		{
			playbookWrite.POST("/playbooks", s.(interface{ CreatePlaybook(*gin.Context) }).CreatePlaybook)
			playbookWrite.POST("/playbooks/import", s.(interface{ ImportPlaybook(*gin.Context) }).ImportPlaybook)
			playbookWrite.PUT("/playbooks/:id", s.(interface{ UpdatePlaybook(*gin.Context) }).UpdatePlaybook)
			playbookWrite.DELETE("/playbooks/:id", s.(interface{ DeletePlaybook(*gin.Context) }).DeletePlaybook)
		}

		// Playbook execution (admin + operator)
		playbookExec := protectedAPI.Group("/")
		playbookExec.Use(middleware.RequirePermission(models.PermPlaybookExecute))
		{
			playbookExec.POST("/playbooks/:id/execute", s.(interface{ ExecutePlaybook(*gin.Context) }).ExecutePlaybook)
			playbookExec.POST("/playbooks/:id/plan", s.(interface{ PlanPlaybook(*gin.Context) }).PlanPlaybook)
		}

		// Inventory write operations (admin + operator)
		inventoryWrite := protectedAPI.Group("/")
		inventoryWrite.Use(middleware.RequirePermission(models.PermInventoryWrite))
		{
			inventoryWrite.POST("/inventory", s.(interface{ AddHost(*gin.Context) }).AddHost)
			inventoryWrite.POST("/inventory/import", s.(interface{ ImportInventory(*gin.Context) }).ImportInventory)
			inventoryWrite.POST("/inventory/range", s.(interface{ AddHostRange(*gin.Context) }).AddHostRange)
			inventoryWrite.PUT("/inventory/range/:id", s.(interface{ UpdateHostRange(*gin.Context) }).UpdateHostRange)
			inventoryWrite.DELETE("/inventory/range/:id", s.(interface{ DeleteHostRange(*gin.Context) }).DeleteHostRange)
			inventoryWrite.PUT("/inventory/:id", s.(interface{ UpdateHost(*gin.Context) }).UpdateHost)
			inventoryWrite.DELETE("/inventory/:id", s.(interface{ DeleteHost(*gin.Context) }).DeleteHost)
		}

		// Execution management (admin + operator)
		execManage := protectedAPI.Group("/")
		execManage.Use(middleware.RequirePermission(models.PermExecutionsManage))
		{
			execManage.DELETE("/executions", s.(interface{ ClearExecutions(*gin.Context) }).ClearExecutions)
			execManage.POST("/executions/:id/stop", s.(interface{ StopExecution(*gin.Context) }).StopExecution)
		}

		// Scheduled jobs write (admin + operator)
		jobsWrite := protectedAPI.Group("/")
		jobsWrite.Use(middleware.RequirePermission(models.PermScheduledJobsWrite))
		{
			jobsWrite.POST("/scheduled-jobs", s.(interface{ CreateScheduledJob(*gin.Context) }).CreateScheduledJob)
			jobsWrite.PUT("/scheduled-jobs/:id", s.(interface{ UpdateScheduledJob(*gin.Context) }).UpdateScheduledJob)
			jobsWrite.DELETE("/scheduled-jobs/:id", s.(interface{ DeleteScheduledJob(*gin.Context) }).DeleteScheduledJob)
		}

		// Settings (admin only)
		settingsAPI := protectedAPI.Group("/")
		settingsAPI.Use(middleware.RequirePermission(models.PermSettingsManage))
		{
			settingsAPI.POST("/settings", s.(interface{ UpdateSettings(*gin.Context) }).UpdateSettings)
		}

		// Database reset (admin only)
		dbAPI := protectedAPI.Group("/")
		dbAPI.Use(middleware.RequirePermission(models.PermDatabaseReset))
		{
			dbAPI.POST("/database/reset", s.(interface{ ResetDatabase(*gin.Context) }).ResetDatabase)
		}

		// User management (admin only)
		usersAPI := protectedAPI.Group("/")
		usersAPI.Use(middleware.RequirePermission(models.PermUsersManage))
		{
			usersAPI.GET("/users", s.(interface{ ListUsers(*gin.Context) }).ListUsers)
			usersAPI.POST("/users", s.(interface{ CreateUser(*gin.Context) }).CreateUser)
			usersAPI.PUT("/users/:id", s.(interface{ UpdateUser(*gin.Context) }).UpdateUser)
			usersAPI.DELETE("/users/:id", s.(interface{ DeleteUser(*gin.Context) }).DeleteUser)
			usersAPI.GET("/roles", s.(interface{ GetRoles(*gin.Context) }).GetRoles)
		}

		// Custom role management (admin only)
		rolesAPI := protectedAPI.Group("/")
		rolesAPI.Use(middleware.RequirePermission(models.PermRolesManage))
		{
			rolesAPI.GET("/custom-roles", s.(interface{ ListAllRoles(*gin.Context) }).ListAllRoles)
			rolesAPI.GET("/permissions", s.(interface{ ListPermissions(*gin.Context) }).ListPermissions)
			rolesAPI.POST("/custom-roles", s.(interface{ CreateRole(*gin.Context) }).CreateRole)
			rolesAPI.PUT("/custom-roles/:id", s.(interface{ UpdateRole(*gin.Context) }).UpdateRole)
			rolesAPI.DELETE("/custom-roles/:id", s.(interface{ DeleteRole(*gin.Context) }).DeleteRole)
		}
	}
}
