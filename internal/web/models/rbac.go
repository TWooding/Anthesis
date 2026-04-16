package models

import (
	"sync"
	"time"
)

// Permission represents a granular access control permission.
type Permission string

const (
	// User / role management
	PermUsersManage Permission = "users.manage"
	PermRolesManage Permission = "roles.manage"

	// System settings
	PermSettingsManage Permission = "settings.manage"
	PermDatabaseReset  Permission = "database.reset"

	// Playbook operations
	PermPlaybookRead          Permission = "playbook.read"
	PermPlaybookWrite         Permission = "playbook.write"
	PermPlaybookExecute       Permission = "playbook.execute"
	PermPlaybookUpdateAny     Permission = "playbook.update.any"
	PermPlaybookUpdateOwn     Permission = "playbook.update.own"
	PermPlaybookDeleteAny     Permission = "playbook.delete.any"
	PermPlaybookDeleteOwn     Permission = "playbook.delete.own"
	PermPlaybookSetVisibility Permission = "playbook.set_visibility"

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

	// System Execution
	PermPlaybookLocalExec Permission = "playbook.local.exec"
)

// AllPermissions returns every known permission constant.
func AllPermissions() []Permission {
	return []Permission{
		PermUsersManage,
		PermRolesManage,
		PermSettingsManage,
		PermDatabaseReset,
		PermPlaybookRead,
		PermPlaybookWrite,
		PermPlaybookExecute,
		PermPlaybookUpdateAny,
		PermPlaybookUpdateOwn,
		PermPlaybookDeleteAny,
		PermPlaybookDeleteOwn,
		PermPlaybookSetVisibility,
		PermPlaybookLocalExec,
		PermInventoryRead,
		PermInventoryWrite,
		PermExecutionsRead,
		PermExecutionsManage,
		PermScheduledJobsRead,
		PermScheduledJobsWrite,
		PermDashboardRead,
	}
}

// IsValidPermission checks whether a string is a recognised permission.
func IsValidPermission(p string) bool {
	for _, valid := range AllPermissions() {
		if Permission(p) == valid {
			return true
		}
	}
	return false
}

// PermissionDescription returns a human-readable label for a permission.
func PermissionDescription(p Permission) string {
	descriptions := map[Permission]string{
		PermUsersManage:           "Manage users",
		PermRolesManage:           "Manage custom roles",
		PermSettingsManage:        "Manage system settings",
		PermDatabaseReset:         "Reset database",
		PermPlaybookRead:          "View playbooks",
		PermPlaybookWrite:         "Create/edit/delete playbooks",
		PermPlaybookExecute:       "Execute playbooks",
		PermPlaybookUpdateAny:     "Update any playbook",
		PermPlaybookUpdateOwn:     "Update own playbooks",
		PermPlaybookDeleteAny:     "Delete any playbook",
		PermPlaybookDeleteOwn:     "Delete own playbooks",
		PermPlaybookSetVisibility: "Set playbook visibility",
		PermInventoryRead:         "View inventory",
		PermInventoryWrite:        "Create/edit/delete hosts",
		PermExecutionsRead:        "View executions",
		PermExecutionsManage:      "Stop/clear executions",
		PermScheduledJobsRead:     "View scheduled jobs",
		PermScheduledJobsWrite:    "Create/edit/delete scheduled jobs",
		PermDashboardRead:         "View dashboard",
		PermPlaybookLocalExec:     "Execute playbooks on the local machine",
	}
	if d, ok := descriptions[p]; ok {
		return d
	}
	return string(p)
}

// ---------- Role types ----------

// Role represents a named set of permissions.
type Role string

const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

// BuiltinRoles returns the immutable built-in role names.
func BuiltinRoles() []Role {
	return []Role{RoleAdmin, RoleOperator, RoleViewer}
}

// IsBuiltinRole returns true if the role name matches a built-in role.
func IsBuiltinRole(name string) bool {
	for _, r := range BuiltinRoles() {
		if Role(name) == r {
			return true
		}
	}
	return false
}

// builtinPermissions maps each built-in role to its granted permissions.
var builtinPermissions = map[Role][]Permission{
	RoleAdmin: {
		PermUsersManage,
		PermRolesManage,
		PermSettingsManage,
		PermDatabaseReset,
		PermPlaybookRead,
		PermPlaybookWrite,
		PermPlaybookExecute,
		PermPlaybookUpdateAny,
		PermPlaybookUpdateOwn,
		PermPlaybookDeleteAny,
		PermPlaybookDeleteOwn,
		PermPlaybookSetVisibility,
		PermInventoryRead,
		PermInventoryWrite,
		PermExecutionsRead,
		PermExecutionsManage,
		PermScheduledJobsRead,
		PermScheduledJobsWrite,
		PermDashboardRead,
		PermPlaybookLocalExec,
	},
	RoleOperator: {
		PermPlaybookRead,
		PermPlaybookWrite,
		PermPlaybookExecute,
		PermPlaybookUpdateOwn,
		PermPlaybookDeleteOwn,
		PermPlaybookSetVisibility,
		PermInventoryRead,
		PermInventoryWrite,
		PermExecutionsRead,
		PermExecutionsManage,
		PermScheduledJobsRead,
		PermScheduledJobsWrite,
		PermDashboardRead,
	},
	RoleViewer: {
		PermPlaybookRead,
		PermInventoryRead,
		PermExecutionsRead,
		PermScheduledJobsRead,
		PermDashboardRead,
	},
}

// ---------- RoleInfo ----------

// RoleInfo describes a role (built-in or custom) with its metadata.
type RoleInfo struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	IsBuiltin   bool       `json:"is_builtin"`
	Permissions []string   `json:"permissions"`
	CreatedAt   *time.Time `json:"created_at,omitempty"`
}

// ---------- RoleStore ----------

// RoleStore is a thread-safe, in-memory store of all roles (built-in + custom).
// It is the single point of truth for permission checks.
type RoleStore struct {
	mu    sync.RWMutex
	roles map[string]*RoleInfo // keyed by role name (lowercase)
}

// NewRoleStore creates a RoleStore pre-loaded with the built-in roles.
func NewRoleStore() *RoleStore {
	rs := &RoleStore{
		roles: make(map[string]*RoleInfo),
	}
	// Seed built-in roles
	for _, role := range BuiltinRoles() {
		perms := builtinPermissions[role]
		permStrings := make([]string, len(perms))
		for i, p := range perms {
			permStrings[i] = string(p)
		}
		rs.roles[string(role)] = &RoleInfo{
			Name:        string(role),
			Description: builtinDescription(role),
			IsBuiltin:   true,
			Permissions: permStrings,
		}
	}
	return rs
}

func builtinDescription(role Role) string {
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

// LoadCustomRole adds or replaces a custom role in the store.
func (rs *RoleStore) LoadCustomRole(info *RoleInfo) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.roles[info.Name] = info
}

// RemoveCustomRole removes a custom role from the store (no-op for built-ins).
func (rs *RoleStore) RemoveCustomRole(name string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if r, ok := rs.roles[name]; ok && !r.IsBuiltin {
		delete(rs.roles, name)
	}
}

// HasPermission returns true if the named role has the specified permission.
func (rs *RoleStore) HasPermission(roleName string, perm Permission) bool {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	info, ok := rs.roles[roleName]
	if !ok {
		return false
	}
	target := string(perm)
	for _, p := range info.Permissions {
		if p == target {
			return true
		}
	}
	return false
}

// IsValidRole returns true if the named role exists (built-in or custom).
func (rs *RoleStore) IsValidRole(name string) bool {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	_, ok := rs.roles[name]
	return ok
}

// GetRole returns a copy of the RoleInfo for the given name, or nil.
func (rs *RoleStore) GetRole(name string) *RoleInfo {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	info, ok := rs.roles[name]
	if !ok {
		return nil
	}
	// Return a copy
	cp := *info
	cp.Permissions = make([]string, len(info.Permissions))
	copy(cp.Permissions, info.Permissions)
	return &cp
}

// AllRoles returns a snapshot of every role in the store.
func (rs *RoleStore) AllRoles() []*RoleInfo {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	result := make([]*RoleInfo, 0, len(rs.roles))
	// Built-ins first in a stable order
	for _, br := range BuiltinRoles() {
		if info, ok := rs.roles[string(br)]; ok {
			cp := *info
			cp.Permissions = make([]string, len(info.Permissions))
			copy(cp.Permissions, info.Permissions)
			result = append(result, &cp)
		}
	}
	// Then custom roles in insertion order (map iteration is random, but that's fine)
	for name, info := range rs.roles {
		if IsBuiltinRole(name) {
			continue
		}
		cp := *info
		cp.Permissions = make([]string, len(info.Permissions))
		copy(cp.Permissions, info.Permissions)
		result = append(result, &cp)
	}
	return result
}

// TemplateContext returns a map of permission flags for the given role,
// suitable for passing directly into template rendering context.
// Keys are camelCase booleans like "CanWritePlaybooks", "CanManageUsers", etc.
func (rs *RoleStore) TemplateContext(roleName string) map[string]bool {
	return map[string]bool{
		"CanManageUsers":           rs.HasPermission(roleName, PermUsersManage),
		"CanManageRoles":           rs.HasPermission(roleName, PermRolesManage),
		"CanManageSettings":        rs.HasPermission(roleName, PermSettingsManage),
		"CanResetDatabase":         rs.HasPermission(roleName, PermDatabaseReset),
		"CanReadPlaybooks":         rs.HasPermission(roleName, PermPlaybookRead),
		"CanWritePlaybooks":        rs.HasPermission(roleName, PermPlaybookWrite),
		"CanExecutePlaybooks":      rs.HasPermission(roleName, PermPlaybookExecute),
		"CanUpdateAnyPlaybook":     rs.HasPermission(roleName, PermPlaybookUpdateAny),
		"CanUpdateOwnPlaybook":     rs.HasPermission(roleName, PermPlaybookUpdateOwn),
		"CanDeleteAnyPlaybook":     rs.HasPermission(roleName, PermPlaybookDeleteAny),
		"CanDeleteOwnPlaybook":     rs.HasPermission(roleName, PermPlaybookDeleteOwn),
		"CanSetPlaybookVisibility": rs.HasPermission(roleName, PermPlaybookSetVisibility),
		"CanReadInventory":         rs.HasPermission(roleName, PermInventoryRead),
		"CanWriteInventory":        rs.HasPermission(roleName, PermInventoryWrite),
		"CanReadExecutions":        rs.HasPermission(roleName, PermExecutionsRead),
		"CanManageExecutions":      rs.HasPermission(roleName, PermExecutionsManage),
		"CanReadScheduledJobs":     rs.HasPermission(roleName, PermScheduledJobsRead),
		"CanWriteScheduledJobs":    rs.HasPermission(roleName, PermScheduledJobsWrite),
		"CanReadDashboard":         rs.HasPermission(roleName, PermDashboardRead),
	}
}

// ---------- Backward-compat helpers ----------
// These are package-level functions that are still used by templates / other code.
// They delegate to a DefaultStore which must be set at startup.

// DefaultStore is the global RoleStore initialized during server startup.
var DefaultStore *RoleStore

// IsValidRole checks via the DefaultStore (falls back to built-in check).
func IsValidRole(r string) bool {
	if DefaultStore != nil {
		return DefaultStore.IsValidRole(r)
	}
	return IsBuiltinRole(r)
}

// RoleHasPermission checks via the DefaultStore.
func RoleHasPermission(role Role, perm Permission) bool {
	if DefaultStore != nil {
		return DefaultStore.HasPermission(string(role), perm)
	}
	// Fallback to static lookup (should not happen in practice)
	perms, ok := builtinPermissions[role]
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

// GetRolePermissions is kept for backward compatibility.
func GetRolePermissions(role Role) []Permission {
	if DefaultStore != nil {
		info := DefaultStore.GetRole(string(role))
		if info == nil {
			return nil
		}
		perms := make([]Permission, len(info.Permissions))
		for i, p := range info.Permissions {
			perms[i] = Permission(p)
		}
		return perms
	}
	perms, ok := builtinPermissions[role]
	if !ok {
		return nil
	}
	result := make([]Permission, len(perms))
	copy(result, perms)
	return result
}

// RoleDescription is kept for backward compatibility.
func RoleDescription(role Role) string {
	if DefaultStore != nil {
		info := DefaultStore.GetRole(string(role))
		if info != nil {
			return info.Description
		}
	}
	return builtinDescription(role)
}

// ValidRoles is kept for backward compatibility (returns all role names).
func ValidRoles() []Role {
	if DefaultStore != nil {
		all := DefaultStore.AllRoles()
		result := make([]Role, len(all))
		for i, r := range all {
			result[i] = Role(r.Name)
		}
		return result
	}
	return BuiltinRoles()
}

// ---------- User ----------

// UserInfo represents a user record from the database with full metadata.
type UserInfo struct {
	ID        int64      `json:"id"`
	Username  string     `json:"username"`
	Role      string     `json:"role"`
	CreatedAt time.Time  `json:"created_at"`
	LastLogin *time.Time `json:"last_login,omitempty"`
}

// User represents a system user used during authentication.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	Role         string
}
