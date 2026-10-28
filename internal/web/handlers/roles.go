package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/models"
)

// RoleHandlers handles custom role management requests.
type RoleHandlers struct {
	db     *sql.DB
	logger logger.Logger
	store  *models.RoleStore
}

// NewRoleHandlers creates a new RoleHandlers instance.
func NewRoleHandlers(db *sql.DB, logger logger.Logger, store *models.RoleStore) *RoleHandlers {
	return &RoleHandlers{
		db:     db,
		logger: logger,
		store:  store,
	}
}

// UpdateDatabase updates the database connection for this handler.
func (h *RoleHandlers) UpdateDatabase(db *sql.DB) {
	h.db = db
}

// ---------- API handlers ----------

// ListRoles returns all roles (built-in + custom) with their permissions.
func (h *RoleHandlers) ListRoles(c *gin.Context) {
	allRoles := h.store.AllRoles()
	c.JSON(http.StatusOK, allRoles)
}

// ListPermissions returns every known permission with its description.
func (h *RoleHandlers) ListPermissions(c *gin.Context) {
	type permInfo struct {
		ID          string `json:"id"`
		Description string `json:"description"`
	}
	all := models.AllPermissions()
	result := make([]permInfo, len(all))
	for i, p := range all {
		result[i] = permInfo{
			ID:          string(p),
			Description: models.PermissionDescription(p),
		}
	}
	c.JSON(http.StatusOK, gin.H{"permissions": result})
}

// createRoleRequest is the expected JSON body for custom role creation.
type createRoleRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

// CreateRole creates a new custom role.
func (h *RoleHandlers) CreateRole(c *gin.Context) {
	var req createRoleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	req.Name = strings.TrimSpace(strings.ToLower(req.Name))
	req.Description = strings.TrimSpace(req.Description)

	if req.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Role name is required"})
		return
	}

	if len(req.Name) < 2 || len(req.Name) > 64 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Role name must be between 2 and 64 characters"})
		return
	}

	// Only allow alphanumeric, underscores, hyphens
	for _, ch := range req.Name {
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-') {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Role name may only contain lowercase letters, numbers, underscores, and hyphens"})
			return
		}
	}

	// Cannot shadow a built-in role
	if models.IsBuiltinRole(req.Name) {
		c.JSON(http.StatusConflict, gin.H{"error": "Cannot create a role with a built-in name (admin, operator, viewer)"})
		return
	}

	// Validate permissions
	if len(req.Permissions) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "At least one permission is required"})
		return
	}
	for _, p := range req.Permissions {
		if !models.IsValidPermission(p) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Unknown permission: " + p})
			return
		}
	}

	// Deduplicate permissions
	seen := make(map[string]bool)
	uniquePerms := make([]string, 0, len(req.Permissions))
	for _, p := range req.Permissions {
		if !seen[p] {
			seen[p] = true
			uniquePerms = append(uniquePerms, p)
		}
	}
	req.Permissions = uniquePerms

	// Insert into DB (transaction)
	tx, err := h.db.Begin()
	if err != nil {
		h.logger.Error("Failed to begin transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		return
	}
	defer tx.Rollback() //nolint:errcheck

	result, err := tx.Exec(
		"INSERT INTO custom_roles (name, description) VALUES (?, ?)",
		req.Name, req.Description,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint") {
			c.JSON(http.StatusConflict, gin.H{"error": "A custom role with that name already exists"})
		} else {
			h.logger.Error("Failed to insert custom role", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create role"})
		}
		return
	}

	roleID, _ := result.LastInsertId()

	for _, perm := range req.Permissions {
		if _, err := tx.Exec("INSERT INTO role_permissions (role_name, permission) VALUES (?, ?)", req.Name, perm); err != nil {
			h.logger.Error("Failed to insert role permission", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create role"})
			return
		}
	}

	if err := tx.Commit(); err != nil {
		h.logger.Error("Failed to commit transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create role"})
		return
	}

	// Update in-memory store
	info := &models.RoleInfo{
		ID:          roleID,
		Name:        req.Name,
		Description: req.Description,
		IsBuiltin:   false,
		Permissions: req.Permissions,
	}
	h.store.LoadCustomRole(info)

	h.logger.Info("Custom role created", "name", req.Name, "by", c.GetString("currentUser"))
	c.JSON(http.StatusCreated, gin.H{"message": "Role created successfully", "id": roleID})
}

// updateRoleRequest is the expected JSON body for custom role update.
type updateRoleRequest struct {
	Description *string  `json:"description,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
}

// UpdateRole modifies an existing custom role's description and/or permissions.
func (h *RoleHandlers) UpdateRole(c *gin.Context) {
	idStr := c.Param("id")
	roleID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid role ID"})
		return
	}

	var req updateRoleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	// Look up existing role
	var roleName, existingDesc string
	if err := h.db.QueryRow("SELECT name, description FROM custom_roles WHERE id = ?", roleID).Scan(&roleName, &existingDesc); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Custom role not found"})
		} else {
			h.logger.Error("Failed to look up role", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		}
		return
	}

	// Validate permissions if provided
	if req.Permissions != nil {
		if len(req.Permissions) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "At least one permission is required"})
			return
		}
		for _, p := range req.Permissions {
			if !models.IsValidPermission(p) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Unknown permission: " + p})
				return
			}
		}
		// Deduplicate
		seen := make(map[string]bool)
		uniquePerms := make([]string, 0, len(req.Permissions))
		for _, p := range req.Permissions {
			if !seen[p] {
				seen[p] = true
				uniquePerms = append(uniquePerms, p)
			}
		}
		req.Permissions = uniquePerms
	}

	tx, err := h.db.Begin()
	if err != nil {
		h.logger.Error("Failed to begin transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		return
	}
	defer tx.Rollback() //nolint:errcheck

	desc := existingDesc
	if req.Description != nil {
		desc = strings.TrimSpace(*req.Description)
		if _, err := tx.Exec("UPDATE custom_roles SET description = ? WHERE id = ?", desc, roleID); err != nil {
			h.logger.Error("Failed to update role description", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update role"})
			return
		}
	}

	perms := req.Permissions
	if perms != nil {
		// Replace all permissions
		if _, err := tx.Exec("DELETE FROM role_permissions WHERE role_name = ?", roleName); err != nil {
			h.logger.Error("Failed to delete old permissions", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update role"})
			return
		}
		for _, perm := range perms {
			if _, err := tx.Exec("INSERT INTO role_permissions (role_name, permission) VALUES (?, ?)", roleName, perm); err != nil {
				h.logger.Error("Failed to insert role permission", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update role"})
				return
			}
		}
	}

	if err := tx.Commit(); err != nil {
		h.logger.Error("Failed to commit transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update role"})
		return
	}

	// Refresh store: rebuild the role info
	if perms == nil {
		// Permissions unchanged, read them from DB
		permRows, err := h.db.Query("SELECT permission FROM role_permissions WHERE role_name = ?", roleName)
		if err == nil {
			perms = []string{}
			for permRows.Next() {
				var p string
				if permRows.Scan(&p) == nil {
					perms = append(perms, p)
				}
			}
			permRows.Close()
		}
	}

	h.store.LoadCustomRole(&models.RoleInfo{
		ID:          roleID,
		Name:        roleName,
		Description: desc,
		IsBuiltin:   false,
		Permissions: perms,
	})

	h.logger.Info("Custom role updated", "name", roleName, "by", c.GetString("currentUser"))
	c.JSON(http.StatusOK, gin.H{"message": "Role updated successfully"})
}

// DeleteRole removes a custom role by ID.
func (h *RoleHandlers) DeleteRole(c *gin.Context) {
	idStr := c.Param("id")
	roleID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid role ID"})
		return
	}

	var roleName string
	if err := h.db.QueryRow("SELECT name FROM custom_roles WHERE id = ?", roleID).Scan(&roleName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Custom role not found"})
		} else {
			h.logger.Error("Failed to look up role", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		}
		return
	}

	// Check if any users still have this role
	var userCount int
	if err := h.db.QueryRow("SELECT COUNT(*) FROM users WHERE role = ?", roleName).Scan(&userCount); err != nil {
		h.logger.Error("Failed to count users with role", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		return
	}
	if userCount > 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Cannot delete role: " + strconv.Itoa(userCount) + " user(s) still assigned to it. Reassign them first.",
		})
		return
	}

	tx, err := h.db.Begin()
	if err != nil {
		h.logger.Error("Failed to begin transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		return
	}
	defer tx.Rollback() //nolint:errcheck

	if _, err := tx.Exec("DELETE FROM role_permissions WHERE role_name = ?", roleName); err != nil {
		h.logger.Error("Failed to delete role permissions", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete role"})
		return
	}

	if _, err := tx.Exec("DELETE FROM custom_roles WHERE id = ?", roleID); err != nil {
		h.logger.Error("Failed to delete custom role", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete role"})
		return
	}

	if err := tx.Commit(); err != nil {
		h.logger.Error("Failed to commit transaction", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete role"})
		return
	}

	h.store.RemoveCustomRole(roleName)

	h.logger.Info("Custom role deleted", "name", roleName, "by", c.GetString("currentUser"))
	c.JSON(http.StatusOK, gin.H{"message": "Role deleted successfully"})
}
