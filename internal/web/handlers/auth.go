package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/middleware"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
)

// AuthHandlers handles authentication related requests
type AuthHandlers struct {
	db      *sql.DB
	logger  logger.Logger
	lockout *middleware.AccountLockout
}

// NewAuthHandlers creates a new AuthHandlers instance
func NewAuthHandlers(db *sql.DB, logger logger.Logger, lockout *middleware.AccountLockout) *AuthHandlers {
	return &AuthHandlers{
		db:      db,
		logger:  logger,
		lockout: lockout,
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

	// Check account lockout before any database work
	if h.lockout != nil {
		if locked, remaining := h.lockout.IsLocked(username); locked {
			minutes := int(math.Ceil(remaining.Minutes()))
			session.Set("error", fmt.Sprintf("Account temporarily locked due to too many failed attempts. Try again in %d minute(s).", minutes))
			_ = session.Save()
			h.logger.Warn("Login attempt on locked account", "username", username, "remaining", remaining)
			c.Redirect(http.StatusFound, "/login")
			return
		}
	}

	// Use a dummy hash for constant-time comparison when user is not found,
	// preventing timing side-channel user enumeration.
	dummyHash := "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ012"

	var hashedPassword string
	var role string
	err := h.db.QueryRow("SELECT password_hash, role FROM users WHERE username = ?", username).Scan(&hashedPassword, &role)
	if err != nil {
		if err == sql.ErrNoRows {
			// Still run bcrypt to prevent timing attacks
			_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(password))
			if h.lockout != nil {
				h.lockout.RecordFailure(username)
			}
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
		if h.lockout != nil {
			h.lockout.RecordFailure(username)
		}
		session.Set("error", "Invalid username or password")
		_ = session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Successful login — clear lockout state
	if h.lockout != nil {
		h.lockout.RecordSuccess(username)
	}

	// Ensure previous session state is clear to prevent session fixation
	session.Clear()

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

// SSO (OAuth2) integration
// Reads OAuth2 configuration from environment variables:
// OAUTH2_CLIENT_ID, OAUTH2_CLIENT_SECRET, OAUTH2_AUTH_URL, OAUTH2_TOKEN_URL,
// OAUTH2_USERINFO_URL, OAUTH2_REDIRECT_URL, OAUTH2_SCOPES (comma-separated)
func (h *AuthHandlers) oauthConfig() *oauth2.Config {
	clientID := os.Getenv("OAUTH2_CLIENT_ID")
	clientSecret := os.Getenv("OAUTH2_CLIENT_SECRET")
	authURL := os.Getenv("OAUTH2_AUTH_URL")
	tokenURL := os.Getenv("OAUTH2_TOKEN_URL")
	redirect := os.Getenv("OAUTH2_REDIRECT_URL")
	scopes := []string{}
	if s := os.Getenv("OAUTH2_SCOPES"); s != "" {
		for _, p := range strings.Split(s, ",") {
			scopes = append(scopes, strings.TrimSpace(p))
		}
	}

	if clientID == "" || clientSecret == "" || authURL == "" || tokenURL == "" || redirect == "" {
		return nil
	}

	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  authURL,
			TokenURL: tokenURL,
		},
		RedirectURL: redirect,
		Scopes:      scopes,
	}
}

func randomState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// SSOLogin initiates the OAuth2 authorization redirect
func (h *AuthHandlers) SSOLogin(c *gin.Context) {
	cfg := h.oauthConfig()
	if cfg == nil {
		c.String(http.StatusNotImplemented, "SSO is not configured on this server")
		return
	}

	state, err := randomState()
	if err != nil {
		h.logger.Error("Failed to generate oauth state", "error", err)
		c.String(http.StatusInternalServerError, "Internal error")
		return
	}

	session := sessions.Default(c)
	session.Set("oauth_state", state)
	_ = session.Save()

	url := cfg.AuthCodeURL(state, oauth2.AccessTypeOffline)
	c.Redirect(http.StatusFound, url)
}

// SSOCallback handles the OAuth2 callback, fetches userinfo and creates/logs in the user
func (h *AuthHandlers) SSOCallback(c *gin.Context) {
	cfg := h.oauthConfig()
	if cfg == nil {
		c.String(http.StatusNotImplemented, "SSO is not configured on this server")
		return
	}

	session := sessions.Default(c)
	expected := session.Get("oauth_state")
	session.Delete("oauth_state")
	_ = session.Save()

	state := c.Query("state")
	if expected == nil || state == "" || expected != state {
		h.logger.Warn("OAuth2 state mismatch")
		c.Redirect(http.StatusFound, "/login")
		return
	}

	code := c.Query("code")
	if code == "" {
		h.logger.Warn("OAuth2 callback missing code")
		c.Redirect(http.StatusFound, "/login")
		return
	}

	token, err := cfg.Exchange(context.Background(), code)
	if err != nil {
		h.logger.Error("Failed to exchange token", "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}

	userinfoURL := os.Getenv("OAUTH2_USERINFO_URL")
	if userinfoURL == "" {
		h.logger.Error("OAUTH2_USERINFO_URL not set")
		c.Redirect(http.StatusFound, "/login")
		return
	}

	req, _ := http.NewRequestWithContext(context.Background(), "GET", userinfoURL, nil)
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.logger.Error("Failed to fetch userinfo", "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	var info map[string]interface{}
	if err := json.Unmarshal(body, &info); err != nil {
		h.logger.Error("Failed to parse userinfo", "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Prefer email, then preferred_username, then sub
	var username string
	if v, ok := info["email"].(string); ok && v != "" {
		username = v
	} else if v, ok := info["preferred_username"].(string); ok && v != "" {
		username = v
	} else if v, ok := info["sub"].(string); ok && v != "" {
		username = v
	}

	if username == "" {
		h.logger.Error("Userinfo did not contain an identifiable username")
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Ensure user exists in local DB; if not, create with viewer role and empty password
	var role string
	err = h.db.QueryRow("SELECT role FROM users WHERE username = ?", username).Scan(&role)
	if err != nil {
		if err == sql.ErrNoRows {
			// Create user
			_, err := h.db.Exec("INSERT INTO users (username, password_hash, role) VALUES (?, ?, ?)", username, "", "viewer")
			if err != nil {
				h.logger.Error("Failed to create SSO user", "error", err)
				c.Redirect(http.StatusFound, "/login")
				return
			}
			role = "viewer"
		} else {
			h.logger.Error("Database error checking SSO user", "error", err)
			c.Redirect(http.StatusFound, "/login")
			return
		}
	}

	// Successful SSO login — set session
	session.Clear()
	session.Set("user", username)
	session.Set("role", role)
	session.Set("last_activity", time.Now().Unix())
	_ = session.Save()

	// Update last_login timestamp
	_, _ = h.db.Exec("UPDATE users SET last_login = CURRENT_TIMESTAMP WHERE username = ?", username)

	h.logger.Info("User logged in via SSO", "username", username)
	c.Redirect(http.StatusFound, "/")
}
