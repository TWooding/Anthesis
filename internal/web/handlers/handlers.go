package handlers

import (
	"database/sql"

	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
)

// Handlers aggregates all handler instances
type Handlers struct {
	Auth      *AuthHandlers
	Dashboard *DashboardHandlers
	Users     *UserHandlers
	// Add other handlers here
}

// NewHandlers creates a new Handlers instance
func NewHandlers(db *sql.DB, logger logger.Logger, executor *executor.Executor, inventoryManager *inventory.MultiInventoryManager, getHostStatusFunc func(string) string) *Handlers {
	return &Handlers{
		Auth:      NewAuthHandlers(db, logger),
		Dashboard: NewDashboardHandlers(db, logger, inventoryManager, getHostStatusFunc),
		Users:     NewUserHandlers(db, logger),
		// Initialize other handlers
	}
}
