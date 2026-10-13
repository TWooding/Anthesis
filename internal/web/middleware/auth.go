package middleware

import (
	"net/http"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// SessionTokenKey is the session key holding the user's session token. It must
// match users.session_token; rotating that column revokes all of the user's
// sessions (logout, password change, database reset).
const SessionTokenKey = "session_token"

// UserLookup returns the current id, role and session token for a username.
// Returning an error (including sql.ErrNoRows) rejects the session.
type UserLookup func(username string) (id int64, role, token string, err error)

// StartSession replaces the current session with a fresh one for username.
// All logins (password, SSO, initial setup) must go through here.
func StartSession(c *gin.Context, username string, lookup UserLookup) error {
	_, role, token, err := lookup(username)
	if err != nil {
		return err
	}
	session := sessions.Default(c)
	session.Clear()
	now := time.Now().Unix()
	session.Set("user", username)
	session.Set("role", role)
	session.Set(SessionTokenKey, token)
	session.Set("login_at", now)
	session.Set("last_activity", now)
	return session.Save()
}

// checkSession validates the session cookie against the database and the
// configured timeouts. On success it refreshes the role from the database and
// sets "currentUserID" in the gin context. On rejection it clears the session,
// calls onReject with the reason, and returns false.
func checkSession(c *gin.Context, inactivityTimeout, sessionTimeout int, lookup UserLookup, onReject func(c *gin.Context, reason string)) bool {
	session := sessions.Default(c)
	reject := func(reason string) bool {
		session.Clear()
		_ = session.Save()
		onReject(c, reason)
		return false
	}

	user, _ := session.Get("user").(string)
	if user == "" {
		return reject("unauthenticated")
	}

	now := time.Now()

	// Absolute lifetime, enforced server-side: the cookie's own MaxAge is only
	// a hint to the browser and the signed cookie stays verifiable for 30 days.
	if sessionTimeout > 0 {
		loginAt, ok := session.Get("login_at").(int64)
		if !ok || now.Sub(time.Unix(loginAt, 0)) > time.Duration(sessionTimeout)*time.Minute {
			return reject("timeout")
		}
	}

	if inactivityTimeout > 0 {
		lastActivity, ok := session.Get("last_activity").(int64)
		if !ok {
			return reject("invalid")
		}
		if now.Sub(time.Unix(lastActivity, 0)) > time.Duration(inactivityTimeout)*time.Minute {
			return reject("timeout")
		}
	}

	// The cookie is only a pointer: deleted users, revoked tokens and lookup
	// errors all fail closed.
	id, role, token, err := lookup(user)
	if err != nil || token == "" || token != session.Get(SessionTokenKey) {
		return reject("invalid")
	}

	session.Set("role", role) // role changes take effect on the next request
	session.Set("last_activity", now.Unix())
	_ = session.Save()

	c.Set("currentUserID", id)
	return true
}

// AuthRequired is a middleware that requires authentication and checks for inactivity timeout
func AuthRequired(inactivityTimeout, sessionTimeout int, lookup UserLookup) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !checkSession(c, inactivityTimeout, sessionTimeout, lookup, func(c *gin.Context, reason string) {
			target := "/login"
			if reason == "timeout" {
				target = "/login?timeout=1"
			}
			c.Redirect(http.StatusFound, target)
			c.Abort()
		}) {
			return
		}
		c.Next()
	}
}

// APIAuthRequired is a middleware that requires authentication for API endpoints and returns JSON errors
func APIAuthRequired(inactivityTimeout, sessionTimeout int, lookup UserLookup) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !checkSession(c, inactivityTimeout, sessionTimeout, lookup, func(c *gin.Context, reason string) {
			message := "Authentication required"
			if reason == "timeout" {
				message = "Session expired"
			} else if reason == "invalid" {
				message = "Invalid session"
			}
			c.JSON(http.StatusUnauthorized, gin.H{"error": message})
			c.Abort()
		}) {
			return
		}
		c.Next()
	}
}
