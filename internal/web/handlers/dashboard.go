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
	db                *sql.DB
	logger            logger.Logger
	inventoryManager  interface{ GetAllHosts() []*inventory.Host }
	getHostStatusFunc func(hostID string) string
	store             *models.RoleStore
}

// NewDashboardHandlers creates a new DashboardHandlers instance
func NewDashboardHandlers(db *sql.DB, logger logger.Logger, inventoryManager interface{ GetAllHosts() []*inventory.Host }, getHostStatusFunc func(string) string, store *models.RoleStore) *DashboardHandlers {
	return &DashboardHandlers{
		db:                db,
		logger:            logger,
		inventoryManager:  inventoryManager,
		getHostStatusFunc: getHostStatusFunc,
		store:             store,
	}
}

// Dashboard serves the main dashboard page
func (h *DashboardHandlers) Dashboard(c *gin.Context) {
	session := sessions.Default(c)
	username := session.Get("user")
	role, _ := session.Get("role").(string)

	// Check if user has dashboard read permission
	if !models.RoleHasPermission(models.Role(role), models.PermDashboardRead) {
		// Redirect to the first page they have access to
		if models.RoleHasPermission(models.Role(role), models.PermPlaybookRead) {
			c.Redirect(302, "/manage/playbooks")
			return
		}
		if models.RoleHasPermission(models.Role(role), models.PermInventoryRead) {
			c.Redirect(302, "/manage/inventory")
			return
		}
		if models.RoleHasPermission(models.Role(role), models.PermExecutionsRead) {
			c.Redirect(302, "/manage/executions")
			return
		}
		if models.RoleHasPermission(models.Role(role), models.PermScheduledJobsRead) {
			c.Redirect(302, "/manage/scheduled-jobs")
			return
		}
		if models.RoleHasPermission(models.Role(role), models.PermSettingsManage) {
			c.Redirect(302, "/manage/settings")
			return
		}
		if models.RoleHasPermission(models.Role(role), models.PermUsersManage) {
			c.Redirect(302, "/manage/users")
			return
		}
		
		// If they have no access to any page, send to login
		c.Redirect(302, "/login")
		return
	}

	// Get real stats from database
	stats := h.GetStats()

	ctx := gin.H{
		"Title":     "Anthesis Management Panel",
		"User":      username,
		"Role":      role,
		"IsAdmin":   role == "admin",
		"Stats":     stats,
		"CSRFToken": c.GetString("csrf"),
	}

	// Merge permission flags
	if h.store != nil {
		for k, v := range h.store.TemplateContext(role) {
			ctx[k] = v
		}
	}

	c.HTML(200, "dashboard.html", ctx)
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

	// Check health - first check if database is responsive
	err = h.db.Ping()
	if err != nil {
		health = "Critical"
		h.logger.Error("Database health check failed", "error", err)
	} else {
		// Calculate health based on host statuses
		health = h.calculateSystemHealth()
	}

	return models.DashboardStats{
		Playbooks:  playbooksCount,
		Hosts:      hostsCount,
		Executions: executionsCount,
		Jobs:       jobsCount,
		Health:     health,
	}
}

// calculateSystemHealth determines overall system health based on host reachability
func (h *DashboardHandlers) calculateSystemHealth() string {
	if h.getHostStatusFunc == nil {
		return "Unknown"
	}

	allHosts := h.inventoryManager.GetAllHosts()
	if len(allHosts) == 0 {
		return "No Hosts"
	}

	reachableCount := 0
	unreachableCount := 0
	unknownCount := 0

	for _, host := range allHosts {
		status := h.getHostStatusFunc(host.ID)
		switch status {
		case "reachable":
			reachableCount++
		case "unreachable":
			unreachableCount++
		default:
			unknownCount++
		}
	}

	totalHosts := len(allHosts)

	// All hosts reachable
	if reachableCount == totalHosts {
		return "Good"
	}

	// No hosts reachable
	if unreachableCount == totalHosts {
		return "Down"
	}

	// Some hosts unreachable or mostly unknown (health check hasn't run yet)
	if unknownCount > totalHosts/2 {
		return "Checking..."
	}

	// Mixed reachability
	return "Degraded"
}

// UpdateDatabase updates the database connection for this handler
func (h *DashboardHandlers) UpdateDatabase(db *sql.DB) {
	h.db = db
}
