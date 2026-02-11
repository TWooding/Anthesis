package models

import "time"

// Permission represents a granular access control permission.
type Permission string

const (
	// User management
	PermUsersManage Permission = "users.manage"

	// System settings
	PermSettingsManage Permission = "settings.manage"
	PermDatabaseReset  Permission = "database.reset"

	// Playbook operations
	PermPlaybooksRead    Permission = "playbooks.read"
	PermPlaybooksWrite   Permission = "playbooks.write"
	PermPlaybooksExecute Permission = "playbooks.execute"

	// Inventory operations
	PermInventoryRead  Permission = "inventory.read"
	PermInventoryWrite Permission = "inventory.write"

	// Execution operations
	PermExecutionsRead   Permission = "executions.read"
	PermExecutionsManage Permission = "executions.manage"

	// Scheduled jobs
	PermScheduledJobsRead  Permission = "scheduled_jobs.read"
	PermScheduledJobsWrite Permission = "scheduled_jobs.write"

	// Dashboard
	PermDashboardRead Permission = "dashboard.read"
)

// Role represents a named set of permissions.
type Role string

const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

// ValidRoles returns all valid role names.
func ValidRoles() []Role {
	return []Role{RoleAdmin, RoleOperator, RoleViewer}
}

// IsValidRole checks whether a given string is a recognised role.
func IsValidRole(r string) bool {
	for _, valid := range ValidRoles() {
		if Role(r) == valid {
			return true
		}
	}
	return false
}

// rolePermissions maps each role to its granted permissions.
var rolePermissions = map[Role][]Permission{
	RoleAdmin: {
		PermUsersManage,
		PermSettingsManage,
		PermDatabaseReset,
		PermPlaybooksRead,
		PermPlaybooksWrite,
		PermPlaybooksExecute,
		PermInventoryRead,
		PermInventoryWrite,
		PermExecutionsRead,
		PermExecutionsManage,
		PermScheduledJobsRead,
		PermScheduledJobsWrite,
		PermDashboardRead,
	},
	RoleOperator: {
		PermPlaybooksRead,
		PermPlaybooksWrite,
		PermPlaybooksExecute,
		PermInventoryRead,
		PermInventoryWrite,
		PermExecutionsRead,
		PermExecutionsManage,
		PermScheduledJobsRead,
		PermScheduledJobsWrite,
		PermDashboardRead,
	},
	RoleViewer: {
		PermPlaybooksRead,
		PermInventoryRead,
		PermExecutionsRead,
		PermScheduledJobsRead,
		PermDashboardRead,
	},
}

// RoleHasPermission returns true if the given role has the specified permission.
func RoleHasPermission(role Role, perm Permission) bool {
	perms, ok := rolePermissions[role]
	if !ok {
		return false
	}
	for _, p := range perms {
		if p == perm {
			return true
		}
	}
	return false
}

// GetRolePermissions returns all permissions for a given role.
func GetRolePermissions(role Role) []Permission {
	perms, ok := rolePermissions[role]
	if !ok {
		return nil
	}
	result := make([]Permission, len(perms))
	copy(result, perms)
	return result
}

// RoleDescription provides a human-readable description for each role.
func RoleDescription(role Role) string {
	switch role {
	case RoleAdmin:
		return "Full system access including user management, settings, and database operations"
	case RoleOperator:
		return "Manage playbooks, inventory, executions, and scheduled jobs"
	case RoleViewer:
		return "Read-only access to dashboard, playbooks, inventory, and executions"
	default:
		return "Unknown role"
	}
}

// UserInfo represents a user record from the database with full metadata.
type UserInfo struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	LastLogin *time.Time `json:"last_login,omitempty"`
}
