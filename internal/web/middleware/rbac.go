package middleware

import (
	"net/http"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/web/models"
)

// checkPermission verifies the session role grants the permission.
// On denial it calls onDenied and returns false. Must be applied after AuthRequired.
func checkPermission(c *gin.Context, perm models.Permission, onDenied func(c *gin.Context)) bool {
	session := sessions.Default(c)
	roleVal := session.Get("role")
	if roleVal == nil {
		onDenied(c)
		return false
	}

	role := models.Role(roleVal.(string))
	if !models.RoleHasPermission(role, perm) {
		onDenied(c)
		return false
	}

	return true
}

// RequirePermission returns middleware that checks whether the current user's
// role grants the specified permission. It must be applied after AuthRequired.
func RequirePermission(perm models.Permission) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !checkPermission(c, perm, func(c *gin.Context) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Access denied: insufficient permissions"})
			c.Abort()
		}) {
			return
		}
		c.Next()
	}
}

// RequirePermissionPage is the same as RequirePermission but redirects to
// redirectTo for page (non-API) requests instead of returning JSON.
// Pass "/" to redirect to the dashboard, or "/logout" for the dashboard route itself.
func RequirePermissionPage(perm models.Permission, redirectTo string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !checkPermission(c, perm, func(c *gin.Context) {
			c.Redirect(http.StatusFound, redirectTo)
			c.Abort()
		}) {
			return
		}
		c.Next()
	}
}

// InjectUserContext is middleware that stores the current user's name and role
// in the gin context so handlers can access them without touching the session.
func InjectUserContext() gin.HandlerFunc {
	return func(c *gin.Context) {
		session := sessions.Default(c)
		if user := session.Get("user"); user != nil {
			c.Set("currentUser", user.(string))
		}
		if role := session.Get("role"); role != nil {
			c.Set("currentRole", role.(string))
		}
		c.Next()
	}
}
