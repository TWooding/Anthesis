package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	_ "github.com/glebarez/sqlite"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/database"
	"github.com/twooding/anthesis/internal/web/middleware"
	"golang.org/x/crypto/bcrypt"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if err := database.InitDB(db, logger.New()); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDummyHashIsRealBcrypt(t *testing.T) {
	// A malformed hash makes bcrypt return instantly, leaking which users exist.
	if cost, err := bcrypt.Cost(dummyHash); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("dummy hash unusable: cost=%d err=%v", cost, err)
	}
}

func TestLookupUserAssignsRandomToken(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.Exec("INSERT INTO users (username, password_hash, role) VALUES ('a', '', 'viewer')"); err != nil {
		t.Fatal(err)
	}

	h := NewAuthHandlers(db, logger.New(), nil)
	_, role, tok1, err := h.LookupUser("a")
	if err != nil || role != "viewer" || len(tok1) != 32 {
		t.Fatalf("lookup: role=%q token=%q err=%v", role, tok1, err)
	}
	if _, _, again, _ := h.LookupUser("a"); again != tok1 {
		t.Fatalf("token not stable: %q vs %q", again, tok1)
	}
	if _, _, _, err := h.LookupUser("missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing user: %v", err)
	}
}

// Failed logins from one address must not lock the account for everyone else.
func TestLockoutDoesNotLockOutOtherAddresses(t *testing.T) {
	db := newTestDB(t)
	hash, _ := bcrypt.GenerateFromPassword([]byte("Correct#1"), bcrypt.MinCost)
	if _, err := db.Exec("INSERT INTO users (username, password_hash, role) VALUES ('admin', ?, 'admin')", string(hash)); err != nil {
		t.Fatal(err)
	}

	h := NewAuthHandlers(db, logger.New(), middleware.NewAccountLockout(middleware.DefaultMaxLoginAttempts, time.Minute, time.Minute))
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(sessions.Sessions("s", cookie.NewStore([]byte("0123456789abcdef0123456789abcdef"))))
	r.POST("/login", h.Login)

	login := func(ip, password string) string {
		form := url.Values{"username": {"admin"}, "password": {password}}
		req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = ip + ":1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound {
			t.Fatalf("unexpected status %d", w.Code)
		}
		return w.Header().Get("Location")
	}

	for i := 0; i < middleware.DefaultMaxLoginAttempts; i++ {
		login("203.0.113.66", "wrong")
	}
	if got := login("203.0.113.66", "Correct#1"); got != "/login" {
		t.Fatalf("attacker address not locked: redirected to %q", got)
	}
	if got := login("198.51.100.7", "Correct#1"); got != "/" {
		t.Fatalf("real admin locked out from another address: redirected to %q", got)
	}
}
