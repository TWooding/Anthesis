package database

import (
	"database/sql"
	"os"
	"strings"

	"github.com/twooding/anthesis/internal/logger"
	"golang.org/x/crypto/bcrypt"
)

// InitDB initializes the SQLite database and creates tables
func InitDB(db *sql.DB, logger logger.Logger) error {
	var err error

	// Create users table
	createUsersTableSQL := `
	CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT UNIQUE NOT NULL,
		password_hash TEXT NOT NULL,
		role TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = db.Exec(createUsersTableSQL)
	if err != nil {
		return err
	}

	// Create playbooks table
	createPlaybooksTableSQL := `
	CREATE TABLE IF NOT EXISTS playbooks (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		description TEXT,
		content TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = db.Exec(createPlaybooksTableSQL)
	if err != nil {
		return err
	}

	// Create hosts table
	createHostsTableSQL := `
	CREATE TABLE IF NOT EXISTS hosts (
		id TEXT PRIMARY KEY,
		address TEXT NOT NULL,
		port INTEGER DEFAULT 22,
		user TEXT,
		password TEXT,
		sudo_password TEXT,
		key_file TEXT,
		auth_method TEXT,
		groups TEXT,
		metadata TEXT,
		tags TEXT,
		connector_type TEXT,
		status TEXT DEFAULT 'unknown',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = db.Exec(createHostsTableSQL)
	if err != nil {
		return err
	}

	// Migration: Add sudo_password column if it doesn't exist (for existing databases)
	_, err = db.Exec(`ALTER TABLE hosts ADD COLUMN sudo_password TEXT`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add sudo_password column", "error", err)
	}

	// Migration: Add tags column if it doesn't exist
	_, err = db.Exec(`ALTER TABLE hosts ADD COLUMN tags TEXT`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add tags column", "error", err)
	}

	// Migration: Add connector_type column if it doesn't exist
	_, err = db.Exec(`ALTER TABLE hosts ADD COLUMN connector_type TEXT`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add connector_type column", "error", err)
	}

	// Migration: Add last_login column to users if it doesn't exist
	_, err = db.Exec(`ALTER TABLE users ADD COLUMN last_login DATETIME`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add last_login column", "error", err)
	}

	// Create executions table
	createExecutionsTableSQL := `
	CREATE TABLE IF NOT EXISTS executions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		playbook_id INTEGER,
		status TEXT NOT NULL,
		started_at DATETIME,
		finished_at DATETIME,
		results TEXT,
		FOREIGN KEY (playbook_id) REFERENCES playbooks(id)
	);`
	_, err = db.Exec(createExecutionsTableSQL)
	if err != nil {
		return err
	}

	// Create scheduled_jobs table
	createScheduledJobsTableSQL := `
	CREATE TABLE IF NOT EXISTS scheduled_jobs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		description TEXT,
		playbook_id INTEGER NOT NULL,
		cron_expr TEXT NOT NULL,
		enabled BOOLEAN DEFAULT 1,
		next_run DATETIME,
		last_run DATETIME,
		last_status TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (playbook_id) REFERENCES playbooks(id)
	);`
	_, err = db.Exec(createScheduledJobsTableSQL)
	if err != nil {
		return err
	}

	// Check if default user exists, if not create it
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", "anthesis").Scan(&count)
	if err != nil {
		return err
	}

	if count == 0 {
		// Hash the password
		hashedPassword, err := bcrypt.GenerateFromPassword([]byte("anthesis"), bcrypt.DefaultCost)
		if err != nil {
			return err
		}

		// Insert default user
		_, err = db.Exec("INSERT INTO users (username, password_hash, role) VALUES (?, ?, ?)",
			"anthesis", string(hashedPassword), "admin")
		if err != nil {
			return err
		}
		logger.Info("Created default user")
	}

	return nil
}

// ResetDB closes the database, deletes the database file, and reinitializes it
// This is a dangerous operation that will delete all data
func ResetDB(db *sql.DB, dbPath string, logger logger.Logger) (*sql.DB, error) {
	// Close the current database connection
	if err := db.Close(); err != nil {
		logger.Error("Failed to close database", "error", err)
		return nil, err
	}

	logger.Info("Database connection closed, deleting database file", "path", dbPath)

	// Delete the database file
	if err := os.Remove(dbPath); err != nil && !os.IsNotExist(err) {
		logger.Error("Failed to delete database file", "error", err)
		return nil, err
	}

	logger.Info("Database file deleted, creating new database")

	// Open a new database connection
	newDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		logger.Error("Failed to open new database", "error", err)
		return nil, err
	}

	// Initialize the new database with tables
	if err := InitDB(newDB, logger); err != nil {
		logger.Error("Failed to initialize new database", "error", err)
		newDB.Close()
		return nil, err
	}

	logger.Info("Database reset completed successfully")
	return newDB, nil
}
