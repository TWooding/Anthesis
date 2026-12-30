package database

import (
	"database/sql"
	"os"
	"strings"

	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/models"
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
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		last_login DATETIME,
		session_token TEXT NOT NULL DEFAULT '',
		sso_subject TEXT
	);`
	_, err = db.Exec(createUsersTableSQL)
	if err != nil {
		return err
	}

	// Migration: Add last_login column to users if it doesn't exist
	_, err = db.Exec(`ALTER TABLE users ADD COLUMN last_login DATETIME`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add last_login column", "error", err)
	}

	// Migration: session_token backs server-side session revocation. Empty
	// values are filled with a random token on first lookup.
	_, err = db.Exec(`ALTER TABLE users ADD COLUMN session_token TEXT NOT NULL DEFAULT ''`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return err
	}

	// Migration: sso_subject binds SSO logins to the IdP's immutable sub claim.
	_, err = db.Exec(`ALTER TABLE users ADD COLUMN sso_subject TEXT`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return err
	}
	if _, err = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_sso_subject ON users(sso_subject) WHERE sso_subject IS NOT NULL AND sso_subject != ''`); err != nil {
		return err
	}

	// Create playbooks table
	createPlaybooksTableSQL := `
	CREATE TABLE IF NOT EXISTS playbooks (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		description TEXT,
		content TEXT NOT NULL,
		owner_id INTEGER DEFAULT 1,
		visibility TEXT DEFAULT 'global',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = db.Exec(createPlaybooksTableSQL)
	if err != nil {
		return err
	}

	// Add visibility columns if they don't exist (Migration)
	_, err = db.Exec("ALTER TABLE playbooks ADD COLUMN owner_id INTEGER DEFAULT 1")
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add owner_id column", "error", err)
	}
	_, err = db.Exec("ALTER TABLE playbooks ADD COLUMN visibility TEXT DEFAULT 'global'")
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add visibility column", "error", err)
	}

	createHostsTableSQL := `
	CREATE TABLE IF NOT EXISTS hosts (
		id TEXT PRIMARY KEY,
		address TEXT NOT NULL,
		port INTEGER NOT NULL,
		user TEXT,
		ssh_password_enc TEXT,
		sudo_password_enc TEXT,
		key_file TEXT,
		auth_method TEXT,
		groups TEXT,
		metadata TEXT,
		tags TEXT,
		connector_type TEXT,
		ssh_jump TEXT,
		status TEXT DEFAULT 'unknown',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = db.Exec(createHostsTableSQL)
	if err != nil {
		return err
	}

	// Migration: Add tags column if it doesn't exist
	_, err = db.Exec(`ALTER TABLE hosts ADD COLUMN tags TEXT`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add tags column", "error", err)
	}

	// Migration: bcrypt hashes of host passwords were never read, but allowed
	// offline cracking from a DB copy without the encryption key. Drop them and
	// VACUUM so the old values don't linger in free pages.
	dropped := false
	for _, col := range []string{"ssh_password_hash", "sudo_password_hash"} {
		_, err = db.Exec("ALTER TABLE hosts DROP COLUMN " + col)
		switch {
		case err == nil:
			dropped = true
		case !strings.Contains(err.Error(), "no such column"):
			return err
		}
	}
	if dropped {
		if _, err := db.Exec("VACUUM"); err != nil {
			logger.Warn("VACUUM after dropping password hash columns failed", "error", err)
		}
		_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
		logger.Info("Removed unused host password hash columns")
	}

	createInventoryGroupsTableSQL := `
	CREATE TABLE IF NOT EXISTS inventory_groups (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL,
		selector TEXT,
		vars TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = db.Exec(createInventoryGroupsTableSQL)
	if err != nil {
		return err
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
		executed_by TEXT,
		FOREIGN KEY (playbook_id) REFERENCES playbooks(id)
	);`
	_, err = db.Exec(createExecutionsTableSQL)
	if err != nil {
		return err
	}

	// Migration: Add executed_by column to executions if it doesn't exist
	_, err = db.Exec(`ALTER TABLE executions ADD COLUMN executed_by TEXT`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add executed_by column", "error", err)
	}

	if _, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_executions_started_at ON executions(started_at)`); err != nil {
		return err
	}
	if _, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_executions_playbook_status ON executions(playbook_id, status)`); err != nil {
		return err
	}

	// Create scheduled_jobs table
	createScheduledJobsTableSQL := `
	CREATE TABLE IF NOT EXISTS scheduled_jobs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		description TEXT,
		playbook_id INTEGER NOT NULL,
		owner_id INTEGER DEFAULT 1,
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

	_, err = db.Exec("ALTER TABLE scheduled_jobs ADD COLUMN owner_id INTEGER DEFAULT 1")
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		logger.Debug("Failed to add owner_id column to scheduled_jobs", "error", err)
	}

	// Create custom_roles table
	createCustomRolesTableSQL := `
	CREATE TABLE IF NOT EXISTS custom_roles (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = db.Exec(createCustomRolesTableSQL)
	if err != nil {
		return err
	}

	// Create role_permissions table
	createRolePermissionsTableSQL := `
	CREATE TABLE IF NOT EXISTS role_permissions (
		role_name TEXT NOT NULL,
		permission TEXT NOT NULL,
		PRIMARY KEY (role_name, permission)
	);`
	_, err = db.Exec(createRolePermissionsTableSQL)
	if err != nil {
		return err
	}

	// Create playbook_shares table for controlled shared visibility
	createPlaybookSharesTableSQL := `
	CREATE TABLE IF NOT EXISTS playbook_shares (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		playbook_id INTEGER NOT NULL,
		user_id INTEGER,
		role TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (playbook_id) REFERENCES playbooks(id),
		FOREIGN KEY (user_id) REFERENCES users(id),
		UNIQUE(playbook_id, user_id, role)
	);`
	_, err = db.Exec(createPlaybookSharesTableSQL)
	if err != nil {
		return err
	}

	// Create templates table for reusable file content
	createTemplatesTableSQL := `
	CREATE TABLE IF NOT EXISTS templates (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL,
		owner_id INTEGER DEFAULT 1,
		visibility TEXT NOT NULL DEFAULT 'private',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = db.Exec(createTemplatesTableSQL)
	if err != nil {
		return err
	}

	// Create template_shares table for controlled shared visibility
	createTemplateSharesTableSQL := `
	CREATE TABLE IF NOT EXISTS template_shares (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		template_id INTEGER NOT NULL,
		user_id INTEGER,
		role TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (template_id) REFERENCES templates(id),
		FOREIGN KEY (user_id) REFERENCES users(id),
		UNIQUE(template_id, user_id, role)
	);`
	_, err = db.Exec(createTemplateSharesTableSQL)
	if err != nil {
		return err
	}

	// Check if any admin user exists. If not, setup is required.
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM users WHERE role = ?", "admin").Scan(&count)
	if err != nil {
		return err
	}

	if count == 0 {
		logger.Info("No admin user found. Setup required via web interface.")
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

// LoadCustomRoles reads all custom roles and their permissions from the database
// and loads them into the given RoleStore.
//
// Important: roles are collected first and the rows are closed before querying
// permissions for each role. This avoids a connection-pool deadlock when
// MaxOpenConns is 1 (nested db.Query calls would otherwise block forever
// waiting for the single connection held by the outer rows iterator).
func LoadCustomRoles(db *sql.DB, store *models.RoleStore, logger logger.Logger) error {
	rows, err := db.Query("SELECT id, name, description, created_at FROM custom_roles ORDER BY name ASC")
	if err != nil {
		return err
	}

	// Collect all roles first so we can close rows before issuing more queries.
	var roles []models.RoleInfo
	for rows.Next() {
		var info models.RoleInfo
		var createdAt string
		if err := rows.Scan(&info.ID, &info.Name, &info.Description, &createdAt); err != nil {
			logger.Error("Failed to scan custom role", "error", err)
			continue
		}
		info.IsBuiltin = false
		roles = append(roles, info)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	// Now load permissions for each role (connection is free).
	for i := range roles {
		permRows, err := db.Query("SELECT permission FROM role_permissions WHERE role_name = ?", roles[i].Name)
		if err != nil {
			logger.Error("Failed to load permissions for role", "role", roles[i].Name, "error", err)
			continue
		}
		for permRows.Next() {
			var perm string
			if err := permRows.Scan(&perm); err != nil {
				logger.Error("Failed to scan permission", "error", err)
				continue
			}
			roles[i].Permissions = append(roles[i].Permissions, perm)
		}
		permRows.Close()

		store.LoadCustomRole(&roles[i])
		logger.Debug("Loaded custom role", "name", roles[i].Name, "permissions", len(roles[i].Permissions))
	}

	return nil
}
