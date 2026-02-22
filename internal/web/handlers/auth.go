package handlers

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/logger"
	"golang.org/x/crypto/bcrypt"
)

// AuthHandlers handles authentication related requests
type AuthHandlers struct {
	db     *sql.DB
	logger logger.Logger
}

// NewAuthHandlers creates a new AuthHandlers instance
func NewAuthHandlers(db *sql.DB, logger logger.Logger) *AuthHandlers {
	return &AuthHandlers{
		db:     db,
		logger: logger,
	}
}

// LoginPage serves the login page
func (h *AuthHandlers) LoginPage(c *gin.Context) {
	session := sessions.Default(c)
	errorMsg := session.Get("error")
	timeoutParam := c.Query("timeout")

	var displayError interface{}
	if timeoutParam == "1" {
		displayError = "Your session has expired due to inactivity. Please log in again."
	} else if errorMsg != nil {
		displayError = errorMsg
		session.Delete("error")
		_ = session.Save()
	}

	if displayError != nil {
		c.HTML(http.StatusOK, "login.html", gin.H{"Error": displayError, "CSRFToken": c.GetString("csrf")})
	} else {
		c.HTML(http.StatusOK, "login.html", gin.H{"CSRFToken": c.GetString("csrf")})
	}
}

// Login handles user login
func (h *AuthHandlers) Login(c *gin.Context) {
	username := c.PostForm("username")
	password := c.PostForm("password")

	session := sessions.Default(c)

	var hashedPassword string
	var role string
	err := h.db.QueryRow("SELECT password_hash, role FROM users WHERE username = ?", username).Scan(&hashedPassword, &role)
	if err != nil {
		if err == sql.ErrNoRows {
			session.Set("error", "Invalid username or password")
		} else {
			h.logger.Error("Database error during login", "error", err)
			session.Set("error", "Internal server error")
		}
		_ = session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Verify password
	err = bcrypt.CompareHashAndPassword([]byte(hashedPassword), []byte(password))
	if err != nil {
		session.Set("error", "Invalid username or password")
		_ = session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Set session data
	session.Set("user", username)
	session.Set("role", role)
	session.Set("last_activity", time.Now().Unix()) // Set initial activity timestamp
	_ = session.Save()

	// Record last login time
	_, _ = h.db.Exec("UPDATE users SET last_login = CURRENT_TIMESTAMP WHERE username = ?", username)

	h.logger.Info("User logged in", "username", username)
	c.Redirect(http.StatusFound, "/")
}

// UpdateDatabase updates the database connection for this handler
func (h *AuthHandlers) UpdateDatabase(db *sql.DB) {
	h.db = db
}

// Logout handles user logout
func (h *AuthHandlers) Logout(c *gin.Context) {
	session := sessions.Default(c)
	user := session.Get("user")
	if user != nil {
		h.logger.Info("User logged out", "username", user.(string))
	}
	session.Clear()
	// Set MaxAge -1 to delete cookie immediately
	session.Options(sessions.Options{Path: "/", MaxAge: -1})
	_ = session.Save()
	c.Redirect(http.StatusFound, "/login")
}
