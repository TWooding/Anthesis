package middleware

import (
	"net/http"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// checkSession validates the session user and inactivity timeout.
// On rejection it clears the session, calls onReject with the reason, and returns false.
func checkSession(c *gin.Context, inactivityTimeout int, onReject func(c *gin.Context, reason string)) bool {
	session := sessions.Default(c)

	// Check if user is authenticated
	if session.Get("user") == nil {
		// Clear any potentially corrupted session data
		session.Clear()
		_ = session.Save()
		onReject(c, "unauthenticated")
		return false
	}

	// Check for inactivity timeout if configured
	if inactivityTimeout > 0 {
		lastActivity := session.Get("last_activity")
		if lastActivity != nil {
			lastActivityTime, ok := lastActivity.(int64)
			if ok {
				// Calculate time since last activity
				elapsedMinutes := time.Since(time.Unix(lastActivityTime, 0)).Minutes()
				if elapsedMinutes > float64(inactivityTimeout) {
					// Session expired due to inactivity
					session.Clear()
					_ = session.Save()
					onReject(c, "timeout")
					return false
				}
			} else {
				// Invalid last_activity format, reset session
				session.Clear()
				_ = session.Save()
				onReject(c, "invalid")
				return false
			}
		}

		// Update last activity time
		session.Set("last_activity", time.Now().Unix())
		_ = session.Save()
	}

	return true
}

// AuthRequired is a middleware that requires authentication and checks for inactivity timeout
func AuthRequired(inactivityTimeout int) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !checkSession(c, inactivityTimeout, func(c *gin.Context, reason string) {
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
func APIAuthRequired(inactivityTimeout int) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !checkSession(c, inactivityTimeout, func(c *gin.Context, reason string) {
			message := "Authentication required"
			if reason == "timeout" {
				message = "Session expired due to inactivity"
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
