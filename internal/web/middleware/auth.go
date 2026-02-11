package middleware

import (
	"net/http"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// AuthRequired is a middleware that requires authentication and checks for inactivity timeout
func AuthRequired(inactivityTimeout int) gin.HandlerFunc {
	return func(c *gin.Context) {
		session := sessions.Default(c)

		// Check if user is authenticated
		user := session.Get("user")
		if user == nil {
			// Clear any potentially corrupted session data
			session.Clear()
			_ = session.Save()
			c.Redirect(http.StatusFound, "/login")
			c.Abort()
			return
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
						c.Redirect(http.StatusFound, "/login?timeout=1")
						c.Abort()
						return
					}
				} else {
					// Invalid last_activity format, reset session
					session.Clear()
					_ = session.Save()
					c.Redirect(http.StatusFound, "/login")
					c.Abort()
					return
				}
			}

			// Update last activity time
			session.Set("last_activity", time.Now().Unix())
			_ = session.Save()
		}

		c.Next()
	}
}

// APIAuthRequired is a middleware that requires authentication for API endpoints and returns JSON errors
func APIAuthRequired(inactivityTimeout int) gin.HandlerFunc {
	return func(c *gin.Context) {
		session := sessions.Default(c)

		// Check if user is authenticated
		user := session.Get("user")
		if user == nil {
			// Clear any potentially corrupted session data
			session.Clear()
			_ = session.Save()
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication required"})
			c.Abort()
			return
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
						c.JSON(http.StatusUnauthorized, gin.H{"error": "Session expired due to inactivity"})
						c.Abort()
						return
					}
				} else {
					// Invalid last_activity format, reset session
					session.Clear()
					_ = session.Save()
					c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid session"})
					c.Abort()
					return
				}
			}

			// Update last activity time
			session.Set("last_activity", time.Now().Unix())
			_ = session.Save()
		}

		c.Next()
	}
}
