package middleware

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

type fakeUser struct {
	id          int64
	role, token string
}

// Sessions must be re-validated against the user store on every request:
// revoked tokens, deleted users and role changes take effect immediately.
func TestSessionValidatedAgainstStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	users := map[string]*fakeUser{"alice": {id: 7, role: "admin", token: "t1"}}
	lookup := func(name string) (int64, string, string, error) {
		u, ok := users[name]
		if !ok {
			return 0, "", "", sql.ErrNoRows
		}
		return u.id, u.role, u.token, nil
	}

	r := gin.New()
	r.Use(sessions.Sessions("s", cookie.NewStore([]byte("0123456789abcdef0123456789abcdef"))))
	r.GET("/login", func(c *gin.Context) {
		if err := StartSession(c, "alice", lookup); err != nil {
			t.Fatal(err)
		}
	})
	r.GET("/me", APIAuthRequired(30, 480, lookup), func(c *gin.Context) {
		c.JSON(200, gin.H{"id": c.GetInt64("currentUserID"), "role": sessions.Default(c).Get("role")})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/login", nil))
	stolen := w.Result().Cookies()

	get := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/me", nil)
		for _, ck := range stolen {
			req.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	if w := get(); w.Code != http.StatusOK || w.Body.String() != `{"id":7,"role":"admin"}` {
		t.Fatalf("valid session: %d %s", w.Code, w.Body)
	}

	users["alice"].role = "viewer"
	if w := get(); w.Body.String() != `{"id":7,"role":"viewer"}` {
		t.Fatalf("role change not applied: %s", w.Body)
	}

	users["alice"].token = "t2" // logout / password change
	if w := get(); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token accepted: %d", w.Code)
	}

	users["alice"].token = "t1"
	delete(users, "alice")
	if w := get(); w.Code != http.StatusUnauthorized {
		t.Fatalf("deleted user accepted: %d", w.Code)
	}
}
