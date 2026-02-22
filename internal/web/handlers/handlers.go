package handlers

import (
	"database/sql"

	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/middleware"
	"github.com/twooding/anthesis/internal/web/models"
)

// Handlers aggregates all handler instances
type Handlers struct {
	Auth      *AuthHandlers
	Dashboard *DashboardHandlers
	Users     *UserHandlers
	Roles     *RoleHandlers
	// Add other handlers here
}

// NewHandlers creates a new Handlers instance
func NewHandlers(db *sql.DB, logger logger.Logger, executor *executor.Executor, inventoryManager *inventory.MultiInventoryManager, getHostStatusFunc func(string) string, store *models.RoleStore, lockout *middleware.AccountLockout) *Handlers {
	return &Handlers{
		Auth:      NewAuthHandlers(db, logger, lockout),
		Dashboard: NewDashboardHandlers(db, logger, inventoryManager, getHostStatusFunc, store),
		Users:     NewUserHandlers(db, logger, store),
		Roles:     NewRoleHandlers(db, logger, store),
		// Initialize other handlers
	}
}
