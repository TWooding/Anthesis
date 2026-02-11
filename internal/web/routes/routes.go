package routes

import (
	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/web/middleware"
)

// SetupRoutes configures the API routes
func SetupRoutes(router *gin.Engine, s interface{}, inactivityTimeout int) {
	// Serve static files (CSS, JS, etc.)
	router.Static("/static", "./internal/web/static")

	// Public routes
	router.GET("/login", s.(interface{ LoginPage(*gin.Context) }).LoginPage)
	router.POST("/login", s.(interface{ Login(*gin.Context) }).Login)
	router.POST("/logout", s.(interface{ Logout(*gin.Context) }).Logout)

	// Protected routes (require authentication)
	protected := router.Group("/")
	protected.Use(middleware.AuthRequired(inactivityTimeout))
	{
		protected.GET("/", s.(interface{ Dashboard(*gin.Context) }).Dashboard)
		protected.GET("/manage/playbooks", s.(interface{ ManagePlaybooks(*gin.Context) }).ManagePlaybooks)
		protected.GET("/manage/inventory", s.(interface{ ManageInventory(*gin.Context) }).ManageInventory)
		protected.GET("/manage/executions", s.(interface{ ManageExecutions(*gin.Context) }).ManageExecutions)
		protected.GET("/manage/scheduled-jobs", s.(interface{ ManageScheduledJobs(*gin.Context) }).ManageScheduledJobs)
		protected.GET("/manage/settings", s.(interface{ ManageSettings(*gin.Context) }).ManageSettings)
	}

	// API v1 routes (some protected)
	v1 := router.Group("/api/v1")
	{
		v1.GET("/health", s.(interface{ HealthCheck(*gin.Context) }).HealthCheck)
	}

	// Protected API routes
	protectedAPI := router.Group("/api/v1")
	protectedAPI.Use(middleware.APIAuthRequired(inactivityTimeout))
	{
		protectedAPI.GET("/playbooks", s.(interface{ ListPlaybooks(*gin.Context) }).ListPlaybooks)
		protectedAPI.POST("/playbooks", s.(interface{ CreatePlaybook(*gin.Context) }).CreatePlaybook)
		protectedAPI.POST("/playbooks/import", s.(interface{ ImportPlaybook(*gin.Context) }).ImportPlaybook)
		protectedAPI.GET("/playbooks/:id", s.(interface{ GetPlaybook(*gin.Context) }).GetPlaybook)
		protectedAPI.PUT("/playbooks/:id", s.(interface{ UpdatePlaybook(*gin.Context) }).UpdatePlaybook)
		protectedAPI.DELETE("/playbooks/:id", s.(interface{ DeletePlaybook(*gin.Context) }).DeletePlaybook)
		protectedAPI.GET("/inventory", s.(interface{ GetInventory(*gin.Context) }).GetInventory)
		protectedAPI.POST("/inventory", s.(interface{ AddHost(*gin.Context) }).AddHost)
		protectedAPI.POST("/inventory/import", s.(interface{ ImportInventory(*gin.Context) }).ImportInventory)
		protectedAPI.POST("/inventory/range", s.(interface{ AddHostRange(*gin.Context) }).AddHostRange)
		protectedAPI.PUT("/inventory/range/:id", s.(interface{ UpdateHostRange(*gin.Context) }).UpdateHostRange)
		protectedAPI.DELETE("/inventory/range/:id", s.(interface{ DeleteHostRange(*gin.Context) }).DeleteHostRange)
		protectedAPI.PUT("/inventory/:id", s.(interface{ UpdateHost(*gin.Context) }).UpdateHost)
		protectedAPI.DELETE("/inventory/:id", s.(interface{ DeleteHost(*gin.Context) }).DeleteHost)
		protectedAPI.GET("/executions", s.(interface{ GetExecutions(*gin.Context) }).GetExecutions)
		protectedAPI.DELETE("/executions", s.(interface{ ClearExecutions(*gin.Context) }).ClearExecutions)
		protectedAPI.POST("/executions/:id/stop", s.(interface{ StopExecution(*gin.Context) }).StopExecution)
		protectedAPI.POST("/playbooks/:id/execute", s.(interface{ ExecutePlaybook(*gin.Context) }).ExecutePlaybook)
		protectedAPI.POST("/playbooks/:id/plan", s.(interface{ PlanPlaybook(*gin.Context) }).PlanPlaybook)
		protectedAPI.GET("/ssh-keys", s.(interface{ ListSSHKeys(*gin.Context) }).ListSSHKeys)
		protectedAPI.GET("/stats", s.(interface{ GetStatsHandler(*gin.Context) }).GetStatsHandler)
		protectedAPI.GET("/scheduled-jobs", s.(interface{ ListScheduledJobs(*gin.Context) }).ListScheduledJobs)
		protectedAPI.POST("/scheduled-jobs", s.(interface{ CreateScheduledJob(*gin.Context) }).CreateScheduledJob)
		protectedAPI.GET("/scheduled-jobs/:id", s.(interface{ GetScheduledJob(*gin.Context) }).GetScheduledJob)
		protectedAPI.PUT("/scheduled-jobs/:id", s.(interface{ UpdateScheduledJob(*gin.Context) }).UpdateScheduledJob)
		protectedAPI.DELETE("/scheduled-jobs/:id", s.(interface{ DeleteScheduledJob(*gin.Context) }).DeleteScheduledJob)
		protectedAPI.POST("/settings", s.(interface{ UpdateSettings(*gin.Context) }).UpdateSettings)
		protectedAPI.POST("/database/reset", s.(interface{ ResetDatabase(*gin.Context) }).ResetDatabase)
	}
}
