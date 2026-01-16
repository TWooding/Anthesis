package handlers

import (
	"database/sql"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/models"
)

// DashboardHandlers handles dashboard related requests
type DashboardHandlers struct {
	db               *sql.DB
	logger           logger.Logger
	inventoryManager interface{ GetAllHosts() []*inventory.Host }
}

// NewDashboardHandlers creates a new DashboardHandlers instance
func NewDashboardHandlers(db *sql.DB, logger logger.Logger, inventoryManager interface{ GetAllHosts() []*inventory.Host }) *DashboardHandlers {
	return &DashboardHandlers{
		db:               db,
		logger:           logger,
		inventoryManager: inventoryManager,
	}
}

// Dashboard serves the main dashboard page
func (h *DashboardHandlers) Dashboard(c *gin.Context) {
	session := sessions.Default(c)
	username := session.Get("user")

	// Get real stats from database
	stats := h.GetStats()

	c.HTML(200, "dashboard.html", gin.H{
		"Title": "Anthesis Management Panel",
		"User":  username,
		"Stats": stats,
	})
}

// GetStats retrieves actual statistics from the database
func (h *DashboardHandlers) GetStats() models.DashboardStats {
	var playbooksCount, hostsCount, executionsCount, jobsCount int
	var health string = "Good"

	// Count playbooks
	err := h.db.QueryRow("SELECT COUNT(*) FROM playbooks").Scan(&playbooksCount)
	if err != nil {
		h.logger.Error("Failed to count playbooks", "error", err)
		playbooksCount = 0
	}

	// Count unique hosts from all sources
	// Database hosts are now loaded into inventory manager, so GetHostCount() includes them
	// Use type assertion to check if the manager has GetHostCount method
	if manager, ok := h.inventoryManager.(interface{ GetHostCount() int }); ok {
		hostsCount = manager.GetHostCount()
	} else {
		// Fallback for interface that might not have the method yet (though we just added it)
		allHosts := h.inventoryManager.GetAllHosts()
		hostsCount = len(allHosts)
	}

	// Count executions
	err = h.db.QueryRow("SELECT COUNT(*) FROM executions").Scan(&executionsCount)
	if err != nil {
		h.logger.Error("Failed to count executions", "error", err)
		executionsCount = 0
	}

	// Count scheduled jobs
	err = h.db.QueryRow("SELECT COUNT(*) FROM scheduled_jobs").Scan(&jobsCount)
	if err != nil {
		h.logger.Error("Failed to count scheduled jobs", "error", err)
		jobsCount = 0
	}

	// Check health - simple check if database is responsive
	err = h.db.Ping()
	if err != nil {
		health = "Degraded"
		h.logger.Error("Database health check failed", "error", err)
	}

	return models.DashboardStats{
		Playbooks:  playbooksCount,
		Hosts:      hostsCount,
		Executions: executionsCount,
		Jobs:       jobsCount,
		Health:     health,
	}
}
