package handlers

import (
	"database/sql"
	"testing"

	_ "github.com/glebarez/sqlite"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/database"
	"golang.org/x/crypto/bcrypt"
)

func TestDummyHashIsRealBcrypt(t *testing.T) {
	// A malformed hash makes bcrypt return instantly, leaking which users exist.
	if cost, err := bcrypt.Cost(dummyHash); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("dummy hash unusable: cost=%d err=%v", cost, err)
	}
}

func TestLookupUserAssignsRandomToken(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if err := database.InitDB(db, logger.New()); err != nil {
		t.Fatal(err)
	}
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
	if _, _, _, err := h.LookupUser("missing"); err != sql.ErrNoRows {
		t.Fatalf("missing user: %v", err)
	}
}
