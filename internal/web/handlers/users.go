package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/middleware"
	"github.com/twooding/anthesis/internal/web/models"
	"golang.org/x/crypto/bcrypt"
)

// UserHandlers handles user management requests.
type UserHandlers struct {
	db     *sql.DB
	logger logger.Logger
	store  *models.RoleStore
}

// NewUserHandlers creates a new UserHandlers instance.
func NewUserHandlers(db *sql.DB, logger logger.Logger, store *models.RoleStore) *UserHandlers {
	return &UserHandlers{
		db:     db,
		logger: logger,
		store:  store,
	}
}

// UpdateDatabase updates the database connection for this handler.
func (h *UserHandlers) UpdateDatabase(db *sql.DB) {
	h.db = db
}

// ---------- API handlers ----------

// ListUsers returns all users as JSON.
func (h *UserHandlers) ListUsers(c *gin.Context) {
	rows, err := h.db.Query("SELECT id, username, role, created_at, last_login FROM users ORDER BY id ASC")
	if err != nil {
		h.logger.Error("Failed to list users", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to list users"})
		return
	}
	defer rows.Close()

	var users []models.UserInfo
	for rows.Next() {
		var u models.UserInfo
		var createdAt string
		var lastLogin sql.NullString
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &createdAt, &lastLogin); err != nil {
			h.logger.Error("Failed to scan user row", "error", err)
			continue
		}
		if t, err := time.Parse("2006-01-02 15:04:05", createdAt); err == nil {
			u.CreatedAt = t
		} else if t, err := time.Parse(time.RFC3339, createdAt); err == nil {
			u.CreatedAt = t
		}
		if lastLogin.Valid {
			if t, err := time.Parse("2006-01-02 15:04:05", lastLogin.String); err == nil {
				u.LastLogin = &t
			} else if t, err := time.Parse(time.RFC3339, lastLogin.String); err == nil {
				u.LastLogin = &t
			}
		}
		users = append(users, u)
	}

	if err = rows.Err(); err != nil {
		h.logger.Error("Error iterating user rows", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to list users"})
		return
	}

	c.JSON(http.StatusOK, users)
}

// createUserRequest is the expected JSON body for user creation.
type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

// CreateUser creates a new user.
func (h *UserHandlers) CreateUser(c *gin.Context) {
	var req createUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	// Validate fields
	req.Username = strings.TrimSpace(req.Username)
	req.Role = strings.TrimSpace(strings.ToLower(req.Role))

	if req.Username == "" || req.Password == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Username and password are required"})
		return
	}

	if len(req.Username) < 2 || len(req.Username) > 64 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Username must be between 2 and 64 characters"})
		return
	}

	if err := middleware.DefaultPasswordPolicy().Validate(req.Password); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if !h.store.IsValidRole(req.Role) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid role. Must be a built-in role (admin, operator, viewer) or an existing custom role"})
		return
	}

	// Check for duplicate username
	var count int
	if err := h.db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", req.Username).Scan(&count); err != nil {
		h.logger.Error("Failed to check duplicate user", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		return
	}
	if count > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "A user with that username already exists"})
		return
	}

	// Hash password
	hashed, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		h.logger.Error("Failed to hash password", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		return
	}

	result, err := h.db.Exec(
		"INSERT INTO users (username, password_hash, role) VALUES (?, ?, ?)",
		req.Username, string(hashed), req.Role,
	)
	if err != nil {
		h.logger.Error("Failed to create user", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create user"})
		return
	}

	id, _ := result.LastInsertId()
	h.logger.Info("User created", "username", req.Username, "role", req.Role, "by", c.GetString("currentUser"))

	c.JSON(http.StatusCreated, gin.H{
		"message": "User created successfully",
		"id":      id,
	})
}

// updateUserRequest is the expected JSON body for user update.
type updateUserRequest struct {
	Password string `json:"password,omitempty"`
	Role     string `json:"role,omitempty"`
}

// UpdateUser modifies an existing user's role and/or password.
func (h *UserHandlers) UpdateUser(c *gin.Context) {
	idStr := c.Param("id")
	userID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}

	var req updateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	req.Role = strings.TrimSpace(strings.ToLower(req.Role))

	// Verify user exists
	var existingUsername, existingRole string
	if err := h.db.QueryRow("SELECT username, role FROM users WHERE id = ?", userID).Scan(&existingUsername, &existingRole); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		} else {
			h.logger.Error("Failed to look up user", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		}
		return
	}

	// Prevent demoting the last admin
	if req.Role != "" && req.Role != "admin" && existingRole == "admin" {
		var adminCount int
		if err := h.db.QueryRow("SELECT COUNT(*) FROM users WHERE role = 'admin'").Scan(&adminCount); err == nil && adminCount <= 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Cannot change role: this is the last admin user"})
			return
		}
	}

	// Build update query dynamically
	setClauses := []string{}
	args := []any{}

	if req.Role != "" {
		if !h.store.IsValidRole(req.Role) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid role. Must be a built-in role (admin, operator, viewer) or an existing custom role"})
			return
		}
		setClauses = append(setClauses, "role = ?")
		args = append(args, req.Role)
	}

	if req.Password != "" {
		if err := middleware.DefaultPasswordPolicy().Validate(req.Password); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		hashed, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if err != nil {
			h.logger.Error("Failed to hash password", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
			return
		}
		// Rotating the session token logs the user out everywhere.
		setClauses = append(setClauses, "password_hash = ?", "session_token = lower(hex(randomblob(16)))")
		args = append(args, string(hashed))
	}

	if len(setClauses) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No fields to update"})
		return
	}

	args = append(args, userID)
	query := "UPDATE users SET " + strings.Join(setClauses, ", ") + " WHERE id = ?"
	if _, err := h.db.Exec(query, args...); err != nil {
		h.logger.Error("Failed to update user", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update user"})
		return
	}

	h.logger.Info("User updated", "username", existingUsername, "by", c.GetString("currentUser"))
	c.JSON(http.StatusOK, gin.H{"message": "User updated successfully"})
}

// DeleteUser removes a user by ID.
func (h *UserHandlers) DeleteUser(c *gin.Context) {
	idStr := c.Param("id")
	userID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}

	// Verify user exists and check constraints
	var username, role string
	if err := h.db.QueryRow("SELECT username, role FROM users WHERE id = ?", userID).Scan(&username, &role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		} else {
			h.logger.Error("Failed to look up user", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		}
		return
	}

	// Prevent deleting yourself
	currentUser := c.GetString("currentUser")
	if username == currentUser {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Cannot delete your own account"})
		return
	}

	// Prevent deleting the last admin
	if role == "admin" {
		var adminCount int
		if err := h.db.QueryRow("SELECT COUNT(*) FROM users WHERE role = 'admin'").Scan(&adminCount); err == nil && adminCount <= 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Cannot delete the last admin user"})
			return
		}
	}

	if _, err := h.db.Exec("DELETE FROM users WHERE id = ?", userID); err != nil {
		h.logger.Error("Failed to delete user", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete user"})
		return
	}

	h.logger.Info("User deleted", "username", username, "by", currentUser)
	c.JSON(http.StatusOK, gin.H{"message": "User deleted successfully"})
}

// GetRoles returns available roles and their permissions (built-in + custom).
func (h *UserHandlers) GetRoles(c *gin.Context) {
	allRoles := h.store.AllRoles()
	c.JSON(http.StatusOK, allRoles)
}
