package web

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/web/middleware"
	"golang.org/x/crypto/bcrypt"
)

// NeedsSetup checks if the initial admin user has been created yet.
func (s *Server) NeedsSetup() bool {
	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM users WHERE role = ?", "admin").Scan(&count)
	if err != nil {
		s.logger.Error("Failed to check if setup is needed", "error", err)
		return false
	}
	return count == 0
}

// SetupRequiredMiddleware enforces that users complete the initial setup.
// If the DB has no admin users, it redirects them to the setup page.
func (s *Server) SetupRequiredMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path

		// Exclude setup routes and static assets from checks to prevent redirect loops
		if path == "/setup" || strings.HasPrefix(path, "/static/") || path == "/favicon.ico" {
			c.Next()
			return
		}

		if s.NeedsSetup() {
			if strings.HasPrefix(path, "/api/") {
				c.JSON(http.StatusForbidden, gin.H{"error": "Initial setup required"})
				c.Abort()
				return
			}
			c.Redirect(http.StatusFound, "/setup")
			c.Abort()
			return
		}

		c.Next()
	}
}

// SetupPage renders the initial setup form.
func (s *Server) SetupPage(c *gin.Context) {
	if !s.NeedsSetup() {
		c.Redirect(http.StatusFound, "/login")
		return
	}

	c.HTML(http.StatusOK, "setup.html", gin.H{
		"CSRFToken": c.GetString("csrf"),
	})
}

// ProcessSetup handles the creation of the first admin account.
func (s *Server) ProcessSetup(c *gin.Context) {
	if !s.NeedsSetup() {
		c.Redirect(http.StatusFound, "/login")
		return
	}

	username := c.PostForm("username")
	password := c.PostForm("password")
	confirmPassword := c.PostForm("confirm_password")

	username = strings.TrimSpace(username)
	if username == "" {
		c.HTML(http.StatusBadRequest, "setup.html", gin.H{
			"Error":     "Username cannot be empty",
			"CSRFToken": c.GetString("csrf"),
		})
		return
	}
	if len(username) < 2 || len(username) > 64 {
		c.HTML(http.StatusBadRequest, "setup.html", gin.H{
			"Error":     "Username must be between 2 and 64 characters",
			"CSRFToken": c.GetString("csrf"),
		})
		return
	}

	if password != confirmPassword {
		c.HTML(http.StatusBadRequest, "setup.html", gin.H{
			"Error":     "Passwords do not match",
			"CSRFToken": c.GetString("csrf"),
		})
		return
	}

	policy := middleware.DefaultPasswordPolicy()
	if err := policy.Validate(password); err != nil {
		c.HTML(http.StatusBadRequest, "setup.html", gin.H{
			"Error":     err.Error(),
			"CSRFToken": c.GetString("csrf"),
		})
		return
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		s.logger.Error("Failed to hash password during setup", "error", err)
		c.HTML(http.StatusInternalServerError, "setup.html", gin.H{
			"Error":     "Internal server error processing password",
			"CSRFToken": c.GetString("csrf"),
		})
		return
	}

	// Atomically insert only if no admin exists yet so concurrent POST /setup
	// requests cannot create duplicate initial admin accounts.
	res, err := s.db.Exec(
		`INSERT INTO users (username, password_hash, role)
		 SELECT ?, ?, 'admin'
		 WHERE NOT EXISTS (SELECT 1 FROM users WHERE role = 'admin')`,
		username, string(hashedPassword),
	)
	if err != nil {
		s.logger.Error("Failed to create initial admin user", "error", err)
		c.HTML(http.StatusInternalServerError, "setup.html", gin.H{
			"Error":     "Internal server error creating user",
			"CSRFToken": c.GetString("csrf"),
		})
		return
	}
	affected, err := res.RowsAffected()
	if err != nil {
		s.logger.Error("Failed to verify initial admin creation", "error", err)
		c.HTML(http.StatusInternalServerError, "setup.html", gin.H{
			"Error":     "Internal server error creating user",
			"CSRFToken": c.GetString("csrf"),
		})
		return
	}
	if affected == 0 {
		c.Redirect(http.StatusFound, "/login")
		return
	}

	s.logger.Info("Initial admin user created successfully", "username", username)

	// Automatically log the user in
	if err := middleware.StartSession(c, username, s.handlers.Auth.LookupUser); err != nil {
		s.logger.Error("Failed to start session after setup", "username", username, "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}

	c.Redirect(http.StatusFound, "/")
}
