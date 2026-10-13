package handlers

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"math"
	"net/http"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/middleware"
	"golang.org/x/crypto/bcrypt"
)

// dummyHash is a real bcrypt hash (same cost as user hashes) of a random
// password nobody knows. Comparing against it when the user doesn't exist (or
// has no local password) costs the same time as a real check, so response
// timing doesn't reveal which usernames exist.
var dummyHash = func() []byte {
	pw := make([]byte, 32)
	_, _ = rand.Read(pw)
	h, err := bcrypt.GenerateFromPassword(pw, bcrypt.DefaultCost)
	if err != nil {
		panic(err)
	}
	return h
}()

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

// LookupUser returns the user's current id, role and session token from the
// database. It implements middleware.UserLookup.
func (h *AuthHandlers) LookupUser(username string) (int64, string, string, error) {
	var id int64
	var role, token string
	err := h.db.QueryRow("SELECT id, role, session_token FROM users WHERE username = ?", username).Scan(&id, &role, &token)
	if err != nil || token != "" {
		return id, role, token, err
	}

	// Rows from before session_token existed, or INSERTs that don't set it,
	// get a random token on first use.
	if _, err := h.db.Exec("UPDATE users SET session_token = lower(hex(randomblob(16))) WHERE id = ? AND session_token = ''", id); err != nil {
		return 0, "", "", err
	}
	err = h.db.QueryRow("SELECT session_token FROM users WHERE id = ?", id).Scan(&token)
	return id, role, token, err
}

// Login handles user login
func (h *AuthHandlers) Login(c *gin.Context) {
	username := c.PostForm("username")
	password := c.PostForm("password")

	session := sessions.Default(c)

	// Lockout is keyed on username+client IP, not username alone: otherwise
	// anyone could lock the admin out with five bad guesses.
	// ponytail: per-(user, IP) only bounds guesses per address; a botnet spread
	// over many IPs is limited by bcrypt + password strength. Add MFA or an
	// account-wide CAPTCHA/backoff if that threat matters.
	lockKey := username + "\x00" + c.ClientIP()

	// Check account lockout before any database work
	if h.lockout != nil {
		if locked, remaining := h.lockout.IsLocked(lockKey); locked {
			minutes := int(math.Ceil(remaining.Minutes()))
			session.Set("error", fmt.Sprintf("Too many failed attempts. Try again in %d minute(s).", minutes))
			_ = session.Save()
			h.logger.Warn("Login attempt while locked out", "username", username, "ip", c.ClientIP(), "remaining", remaining)
			c.Redirect(http.StatusFound, "/login")
			return
		}
	}

	var hashedPassword string
	err := h.db.QueryRow("SELECT password_hash FROM users WHERE username = ?", username).Scan(&hashedPassword)
	if err != nil && err != sql.ErrNoRows {
		h.logger.Error("Database error during login", "error", err)
		session.Set("error", "Internal server error")
		_ = session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Unknown users and SSO-only users (empty hash) are checked against the
	// dummy hash so every failed login takes the same time.
	hash := []byte(hashedPassword)
	if len(hash) == 0 {
		hash = dummyHash
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil || hashedPassword == "" {
		if h.lockout != nil {
			h.lockout.RecordFailure(lockKey)
		}
		session.Set("error", "Invalid username or password")
		_ = session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Successful login — clear lockout state
	if h.lockout != nil {
		h.lockout.RecordSuccess(lockKey)
	}

	if err := middleware.StartSession(c, username, h.LookupUser); err != nil {
		h.logger.Error("Failed to start session", "username", username, "error", err)
		session.Set("error", "Internal server error")
		_ = session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Record last login time
	_, _ = h.db.Exec("UPDATE users SET last_login = CURRENT_TIMESTAMP WHERE username = ?", username)

	h.logger.Info("User logged in", "username", username)
	c.Redirect(http.StatusFound, "/")
}

// UpdateDatabase updates the database connection for this handler
func (h *AuthHandlers) UpdateDatabase(db *sql.DB) {
	h.db = db
}

// Logout handles user logout. It rotates the user's session token, which
// invalidates every cookie issued to that user (all devices, including any
// stolen copy) — the cookie store keeps no server-side session to delete.
func (h *AuthHandlers) Logout(c *gin.Context) {
	session := sessions.Default(c)
	if user, _ := session.Get("user").(string); user != "" {
		// Only a currently valid session may revoke, so a stale cookie can't be
		// replayed to keep logging the user out.
		if _, _, token, err := h.LookupUser(user); err == nil && token == session.Get(middleware.SessionTokenKey) {
			if _, err := h.db.Exec("UPDATE users SET session_token = lower(hex(randomblob(16))) WHERE username = ?", user); err != nil {
				h.logger.Error("Failed to revoke sessions on logout", "username", user, "error", err)
			}
		}
		h.logger.Info("User logged out", "username", user)
	}
	session.Clear()
	// Set MaxAge -1 to delete cookie immediately
	session.Options(sessions.Options{Path: "/", MaxAge: -1})
	_ = session.Save()
	c.Redirect(http.StatusFound, "/login")
}
