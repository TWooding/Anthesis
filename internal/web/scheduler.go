package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/go-co-op/gocron/v2"
	"github.com/google/uuid"
	"github.com/twooding/anthesis/internal/config"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/models"
)

// scheduledRunTimeout bounds how long a scheduled playbook execution may run
// when fired by the scheduler (no request context to inherit). It is tighter
// than DefaultPlaybookTimeout for interactive runs: nobody is waiting on a
// scheduled execution, so a stuck playbook shouldn't hold resources for an hour.
const scheduledRunTimeout = 30 * time.Minute

// ScheduledJob represents a scheduled job
type ScheduledJob struct {
	ID          int        `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	PlaybookID  int        `json:"playbook_id"`
	OwnerID     int64      `json:"owner_id"`
	CronExpr    string     `json:"cron_expr"`
	Enabled     bool       `json:"enabled"`
	NextRun     time.Time  `json:"next_run"`
	LastRun     *time.Time `json:"last_run"`
	LastStatus  *string    `json:"last_status"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// Scheduler manages scheduled playbook executions
type Scheduler struct {
	mu               sync.Mutex // guards jobs
	scheduler        gocron.Scheduler
	db               *sql.DB
	logger           logger.Logger
	executor         *executor.Executor
	inventoryManager *inventory.MultiInventoryManager
	jobs             map[int]uuid.UUID                // job ID to gocron job UUID mapping
	submitDBOp       func(string, func() error) error // Function to submit DB operations to queue
	config           *config.Service
}

// NewScheduler creates a new scheduler instance
func NewScheduler(db *sql.DB, logger logger.Logger, executor *executor.Executor, inventoryManager *inventory.MultiInventoryManager, submitDBOp func(string, func() error) error, cfg *config.Service) (*Scheduler, error) {
	s, err := gocron.NewScheduler(gocron.WithLocation(time.UTC))
	if err != nil {
		return nil, fmt.Errorf("failed to create scheduler: %w", err)
	}

	scheduler := &Scheduler{
		scheduler:        s,
		db:               db,
		logger:           logger,
		executor:         executor,
		inventoryManager: inventoryManager,
		jobs:             make(map[int]uuid.UUID),
		submitDBOp:       submitDBOp,
		config:           cfg,
	}

	// Start the scheduler
	s.Start()

	return scheduler, nil
}

// InitDB creates the scheduled_jobs table if it doesn't exist
func (s *Scheduler) InitDB() error {
	createTableSQL := `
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

	_, err := s.db.Exec(createTableSQL)
	if err != nil {
		return err
	}

	_, err = s.db.Exec("ALTER TABLE scheduled_jobs ADD COLUMN owner_id INTEGER DEFAULT 1")
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		s.logger.Debug("Failed to add owner_id column to scheduled_jobs", "error", err)
	}

	// Load existing scheduled jobs
	return s.loadScheduledJobs()
}

// loadScheduledJobs loads all enabled scheduled jobs from the database and schedules them
func (s *Scheduler) loadScheduledJobs() error {
	rows, err := s.db.Query("SELECT id, name, playbook_id, cron_expr FROM scheduled_jobs WHERE enabled = 1")
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var id, playbookID int
		var name, cronExpr string
		err := rows.Scan(&id, &name, &playbookID, &cronExpr)
		if err != nil {
			s.logger.Error("Failed to scan scheduled job", "error", err)
			continue
		}

		// Schedule the job
		err = s.scheduleJob(id, playbookID, cronExpr)
		if err != nil {
			s.logger.Error("Failed to schedule job", "job_id", id, "error", err)
		} else {
			s.logger.Info("Loaded scheduled job", "job_id", id, "name", name)
		}
	}

	if err = rows.Err(); err != nil {
		return err
	}

	// Ensure next run times are updated for all loaded jobs
	s.mu.Lock()
	jobIDs := make([]int, 0, len(s.jobs))
	for jobID := range s.jobs {
		jobIDs = append(jobIDs, jobID)
	}
	s.mu.Unlock()
	for _, jobID := range jobIDs {
		s.updateNextRunTime(jobID)
	}

	return nil
}

// scheduleJob schedules a job with the cron scheduler
func (s *Scheduler) scheduleJob(jobID, playbookID int, cronExpr string) error {
	// Remove existing job if it exists
	s.mu.Lock()
	jobUUID, exists := s.jobs[jobID]
	if exists {
		delete(s.jobs, jobID)
	}
	s.mu.Unlock()
	if exists {
		if err := s.scheduler.RemoveJob(jobUUID); err != nil {
			s.logger.Error("Failed to remove existing job", "job_id", jobID, "error", err)
		}
	}

	// Create job name for better tracking
	jobName := fmt.Sprintf("scheduled-job-%d", jobID)

	// Add new job with error handling and event listeners
	job, err := s.scheduler.NewJob(
		gocron.CronJob(cronExpr, false),
		gocron.NewTask(func() {
			s.executeScheduledJob(jobID, playbookID)
		}),
		gocron.WithName(jobName),
		gocron.WithEventListeners(
			gocron.AfterJobRuns(func(jobID uuid.UUID, jobName string) {
				s.logger.Info("Job execution completed", "job_name", jobName, "job_id", jobID)
			}),
			gocron.AfterJobRunsWithError(func(jobID uuid.UUID, jobName string, err error) {
				s.logger.Error("Job execution failed", "job_name", jobName, "job_id", jobID, "error", err)
			}),
		),
	)
	if err != nil {
		return fmt.Errorf("failed to create job: %w", err)
	}

	s.mu.Lock()
	s.jobs[jobID] = job.ID()
	s.mu.Unlock()

	return nil
}

// executeScheduledJob executes a scheduled job
func (s *Scheduler) executeScheduledJob(jobID, playbookID int) {
	s.logger.Info("Executing scheduled job", "job_id", jobID, "playbook_id", playbookID)

	now := time.Now()

	// Re-verify the job owner and playbook authorization at fire time so
	// playbook/host edits, share revocations, or role demotions after
	// scheduling cannot bypass RBAC or PermPlaybookLocalExec.
	var ownerID int64
	if err := s.db.QueryRow("SELECT COALESCE(owner_id, 1) FROM scheduled_jobs WHERE id = ?", jobID).Scan(&ownerID); err != nil {
		s.logger.Error("Failed to determine scheduled job owner", "job_id", jobID, "error", err)
		s.updateJobStatus(jobID, "failed", &now)
		s.updateNextRunTime(jobID)
		return
	}
	var ownerUsername, ownerRole string
	if err := s.db.QueryRow("SELECT username, role FROM users WHERE id = ?", ownerID).Scan(&ownerUsername, &ownerRole); err != nil {
		s.logger.Warn("Scheduled job owner no longer exists; refusing execution", "job_id", jobID, "owner_id", ownerID, "error", err)
		s.updateJobStatus(jobID, "failed", &now)
		s.updateNextRunTime(jobID)
		return
	}
	if !models.RoleHasPermission(models.Role(ownerRole), models.PermPlaybookExecute) {
		s.logger.Warn("Scheduled job owner lacks playbook.execute permission; refusing execution", "job_id", jobID, "owner", ownerUsername, "role", ownerRole)
		s.updateJobStatus(jobID, "failed", &now)
		s.updateNextRunTime(jobID)
		return
	}

	pb, authErr := authorizePlaybookForUser(s.db, s.inventoryManager, s.logger, s.config, playbookID, ownerID, ownerUsername, ownerRole, "scheduled execution")
	if authErr != nil {
		s.logger.Warn("Scheduled job authorization failed; refusing execution", "job_id", jobID, "playbook_id", playbookID, "owner", ownerUsername, "error", authErr.Error())
		s.updateJobStatus(jobID, "failed", &now)
		s.updateNextRunTime(jobID)
		return
	}

	// Execute playbook
	ctx, cancel := context.WithTimeout(context.Background(), scheduledRunTimeout)
	defer cancel()
	result, err := s.executor.Apply(ctx, pb)
	status := "completed"
	if err != nil || (result != nil && (!result.Success || result.Failed > 0)) {
		status = "failed"
		s.logger.Error("Scheduled job execution failed", "job_id", jobID, "error", err)
	}

	// Serialize results with the same secret redaction as interactive runs
	resultsJSON := sanitizeAndFormatJSON(result)

	// Insert execution record using queue system
	execOpName := fmt.Sprintf("insert_execution_job_%d", jobID)
	execErr := s.executeWithRetry(execOpName, func() error {
		_, insertErr := s.db.Exec("INSERT INTO executions (playbook_id, status, started_at, finished_at, results, executed_by) VALUES (?, ?, ?, ?, ?, ?)",
			playbookID, status, now, time.Now(), resultsJSON, "Scheduler")
		return insertErr
	})
	if execErr != nil {
		s.logger.Error("Failed to create execution record for scheduled job", "job_id", jobID, "error", execErr)
	}

	// Update job status
	s.updateJobStatus(jobID, status, &now)

	// Update next run time for the next scheduled execution
	s.updateNextRunTime(jobID)
}

// updateJobStatus updates the last run status and time for a job
func (s *Scheduler) updateJobStatus(jobID int, status string, lastRun *time.Time) {
	operationName := fmt.Sprintf("update_job_status_%d", jobID)
	err := s.executeWithRetry(operationName, func() error {
		_, updateErr := s.db.Exec("UPDATE scheduled_jobs SET last_status = ?, last_run = ?, updated_at = ? WHERE id = ?",
			status, lastRun, time.Now(), jobID)
		return updateErr
	})
	if err != nil {
		s.logger.Error("Failed to update job status", "job_id", jobID, "error", err)
	}
}

// updateNextRunTime updates the next run time for a scheduled job
func (s *Scheduler) updateNextRunTime(jobID int) {
	// Get the gocron job UUID
	s.mu.Lock()
	jobUUID, exists := s.jobs[jobID]
	s.mu.Unlock()
	if !exists {
		s.logger.Debug("Job not found in scheduler", "job_id", jobID)
		return
	}

	// Find the job in the scheduler
	var foundJob gocron.Job
	for _, job := range s.scheduler.Jobs() {
		if job.ID() == jobUUID {
			foundJob = job
			break
		}
	}

	if foundJob == nil {
		s.logger.Error("Failed to find job in scheduler", "job_id", jobID, "uuid", jobUUID)
		return
	}

	// Get next run time
	nextRuns, err := foundJob.NextRuns(1)
	if err == nil && len(nextRuns) > 0 {
		// Retry on database lock with exponential backoff
		operationName := fmt.Sprintf("update_next_run_time_job_%d", jobID)
		if err := s.executeWithRetry(operationName, func() error {
			_, updateErr := s.db.Exec("UPDATE scheduled_jobs SET next_run = ? WHERE id = ?", nextRuns[0], jobID)
			return updateErr
		}); err != nil {
			s.logger.Error("Failed to update next run time", "job_id", jobID, "error", err)
		} else {
			s.logger.Debug("Updated next run time", "job_id", jobID, "next_run", nextRuns[0])
		}
	}
}

// executeWithRetry submits a database operation to the serialized queue
func (s *Scheduler) executeWithRetry(operationName string, operation func() error) error {
	return s.submitDBOp(operationName, operation)
}

// CreateScheduledJob creates a new scheduled job
func (s *Scheduler) CreateScheduledJob(name, description string, playbookID int, cronExpr string, ownerID ...int64) (*ScheduledJob, error) {
	resolvedOwnerID := int64(1)
	if len(ownerID) > 0 && ownerID[0] > 0 {
		resolvedOwnerID = ownerID[0]
	}

	// Validate cron expression by trying to create a temporary job
	testJob, err := s.scheduler.NewJob(
		gocron.CronJob(cronExpr, false),
		gocron.NewTask(func() {}),
	)
	if err != nil {
		return nil, fmt.Errorf("invalid cron expression: %w", err)
	}
	// Remove the test job immediately
	_ = s.scheduler.RemoveJob(testJob.ID())

	// Insert job using queue system
	var jobID int64
	operationName := "create_scheduled_job"
	err = s.executeWithRetry(operationName, func() error {
		result, insertErr := s.db.Exec(
			"INSERT INTO scheduled_jobs (name, description, playbook_id, owner_id, cron_expr, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, ?, ?)",
			name, description, playbookID, resolvedOwnerID, cronExpr, time.Now(), time.Now())
		if insertErr != nil {
			return insertErr
		}
		id, idErr := result.LastInsertId()
		if idErr != nil {
			return fmt.Errorf("failed to get new scheduled job id: %w", idErr)
		}
		jobID = id
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Schedule the job
	err = s.scheduleJob(int(jobID), playbookID, cronExpr)
	if err != nil {
		// If scheduling fails, disable the job using queue system
		disableOpName := fmt.Sprintf("disable_failed_create_job_%d", jobID)
		_ = s.executeWithRetry(disableOpName, func() error {
			_, disableErr := s.db.Exec("UPDATE scheduled_jobs SET enabled = 0 WHERE id = ?", jobID)
			return disableErr
		})
		return nil, err
	}

	// Update next run time for the new job
	s.updateNextRunTime(int(jobID))

	return s.GetScheduledJob(int(jobID))
}

// GetScheduledJob retrieves a scheduled job by ID
func (s *Scheduler) GetScheduledJob(id int) (*ScheduledJob, error) {
	var job ScheduledJob
	var lastRun sql.NullTime
	var lastStatus sql.NullString

	err := s.db.QueryRow(`
		SELECT id, name, description, playbook_id, COALESCE(owner_id, 1), cron_expr, enabled, next_run, last_run, last_status, created_at, updated_at
		FROM scheduled_jobs WHERE id = ?`, id).Scan(
		&job.ID, &job.Name, &job.Description, &job.PlaybookID, &job.OwnerID, &job.CronExpr, &job.Enabled,
		&job.NextRun, &lastRun, &lastStatus, &job.CreatedAt, &job.UpdatedAt)

	if err != nil {
		return nil, err
	}

	if lastRun.Valid {
		job.LastRun = &lastRun.Time
	}

	if lastStatus.Valid {
		job.LastStatus = &lastStatus.String
	}

	return &job, nil
}

// ListScheduledJobs returns all scheduled jobs
func (s *Scheduler) ListScheduledJobs() ([]*ScheduledJob, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, playbook_id, COALESCE(owner_id, 1), cron_expr, enabled, next_run, last_run, last_status, created_at, updated_at
		FROM scheduled_jobs ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []*ScheduledJob
	for rows.Next() {
		var job ScheduledJob
		var lastRun sql.NullTime
		var lastStatus sql.NullString

		err := rows.Scan(&job.ID, &job.Name, &job.Description, &job.PlaybookID, &job.OwnerID, &job.CronExpr, &job.Enabled,
			&job.NextRun, &lastRun, &lastStatus, &job.CreatedAt, &job.UpdatedAt)
		if err != nil {
			return nil, err
		}

		if lastRun.Valid {
			job.LastRun = &lastRun.Time
		}

		if lastStatus.Valid {
			job.LastStatus = &lastStatus.String
		}

		jobs = append(jobs, &job)
	}

	return jobs, rows.Err()
}

// UpdateScheduledJob updates a scheduled job
func (s *Scheduler) UpdateScheduledJob(id int, name, description string, playbookID int, cronExpr string, enabled bool) error {
	// Validate cron expression if provided
	if cronExpr != "" {
		testJob, err := s.scheduler.NewJob(
			gocron.CronJob(cronExpr, false),
			gocron.NewTask(func() {}),
		)
		if err != nil {
			return fmt.Errorf("invalid cron expression: %w", err)
		}
		// Remove the test job immediately
		_ = s.scheduler.RemoveJob(testJob.ID())
	}

	// Get current job to check if cron expression changed
	currentJob, err := s.GetScheduledJob(id)
	if err != nil {
		return err
	}

	// Update database using queue system
	operationName := fmt.Sprintf("update_scheduled_job_%d", id)
	err = s.executeWithRetry(operationName, func() error {
		_, updateErr := s.db.Exec(
			"UPDATE scheduled_jobs SET name = ?, description = ?, playbook_id = ?, cron_expr = ?, enabled = ?, updated_at = ? WHERE id = ?",
			name, description, playbookID, cronExpr, enabled, time.Now(), id)
		return updateErr
	})
	if err != nil {
		return err
	}

	// Reschedule if cron expression, playbook, or enabled state changed
	if cronExpr != currentJob.CronExpr || enabled != currentJob.Enabled || playbookID != currentJob.PlaybookID {
		if enabled {
			err = s.scheduleJob(id, playbookID, cronExpr)
			if err != nil {
				// If scheduling fails, disable the job using queue system
				disableOpName := fmt.Sprintf("disable_failed_job_%d", id)
				_ = s.executeWithRetry(disableOpName, func() error {
					_, disableErr := s.db.Exec("UPDATE scheduled_jobs SET enabled = 0 WHERE id = ?", id)
					return disableErr
				})
				return err
			}
		} else {
			// Remove from scheduler if disabled
			s.mu.Lock()
			jobUUID, exists := s.jobs[id]
			if exists {
				delete(s.jobs, id)
			}
			s.mu.Unlock()
			if exists {
				_ = s.scheduler.RemoveJob(jobUUID)
			}
		}
	}

	// Update next run time after any changes
	s.updateNextRunTime(id)

	return nil
}

// DeleteScheduledJob deletes a scheduled job
func (s *Scheduler) DeleteScheduledJob(id int) error {
	// Remove from scheduler
	s.mu.Lock()
	jobUUID, exists := s.jobs[id]
	if exists {
		delete(s.jobs, id)
	}
	s.mu.Unlock()
	if exists {
		if err := s.scheduler.RemoveJob(jobUUID); err != nil {
			s.logger.Error("Failed to remove job from scheduler", "job_id", id, "error", err)
		}
	}

	// Delete from database using queue system
	operationName := fmt.Sprintf("delete_scheduled_job_%d", id)
	return s.executeWithRetry(operationName, func() error {
		_, err := s.db.Exec("DELETE FROM scheduled_jobs WHERE id = ?", id)
		return err
	})
}

// loadDatabaseHostsIntoInventory loads hosts from the database into the inventory manager
func (s *Scheduler) loadDatabaseHostsIntoInventory() error {
	secret := ""
	if s.config != nil {
		secret = s.config.Get().CredentialSecret
	}
	return loadDatabaseHostsIntoInventory(s.db, s.logger, s.inventoryManager, secret)
}

// loadDatabaseHostsIntoInventory loads hosts from the database into the inventory manager.
// Shared by Server and Scheduler; the "database" inventory is created or replaced on every load.
func loadDatabaseHostsIntoInventory(db *sql.DB, log logger.Logger, invMgr *inventory.MultiInventoryManager, credentialSecret string) error {
	rows, err := db.Query("SELECT id, address, port, user, ssh_password_enc, sudo_password_enc, key_file, auth_method, groups, metadata, tags, connector_type, ssh_jump FROM hosts")
	if err != nil {
		return fmt.Errorf("failed to query hosts from database: %w", err)
	}
	defer rows.Close()

	dbInventory := inventory.NewInventory(log)
	dbInventory.SetMetadata(&inventory.Metadata{
		Name:        "database",
		Description: "Hosts loaded from database",
		Version:     "1.0.0",
	})

	for rows.Next() {
		var id, address, user, password, keyFile, authMethod, groupsStr string
		var sudoPassword, connectorType, sshJumpStr, metadataStr, tagsStr sql.NullString
		var port int
		err := rows.Scan(&id, &address, &port, &user, &password, &sudoPassword, &keyFile, &authMethod, &groupsStr, &metadataStr, &tagsStr, &connectorType, &sshJumpStr)
		if err != nil {
			log.Error("Failed to scan host row", "error", err)
			continue
		}

		// Parse groups
		var groups []string
		if groupsStr != "" {
			groups = strings.Split(groupsStr, ",")
			// Trim whitespace from each group
			for i, g := range groups {
				groups[i] = strings.TrimSpace(g)
			}
		}

		// Parse metadata
		var metadata map[string]string
		if metadataStr.Valid && metadataStr.String != "" {
			if err := json.Unmarshal([]byte(metadataStr.String), &metadata); err != nil {
				log.Error("Failed to parse metadata", "host_id", id, "error", err)
				metadata = make(map[string]string)
			}
		}

		// Parse tags
		var tags map[string]string
		if tagsStr.Valid && tagsStr.String != "" {
			if err := json.Unmarshal([]byte(tagsStr.String), &tags); err != nil {
				log.Error("Failed to parse tags", "host_id", id, "error", err)
				tags = make(map[string]string)
			}
		}

		// Extract sudo password if valid
		sudoPass := ""
		if sudoPassword.Valid {
			sudoPass = sudoPassword.String
		}

		decryptedPassword := password
		if sudoPass == "" {
			sudoPass = decryptedPassword
		}

		// Extract connector type if valid
		cType := ""
		if connectorType.Valid {
			cType = connectorType.String
		}

		var sshJump []inventory.SSHHop
		if sshJumpStr.Valid && sshJumpStr.String != "" {
			if err := json.Unmarshal([]byte(sshJumpStr.String), &sshJump); err != nil {
				log.Error("Failed to parse ssh_jump", "host_id", id, "error", err)
			}
		}

		host := &inventory.Host{
			ID:            id,
			Address:       address,
			Port:          port,
			User:          user,
			Password:      decryptedPassword,
			SudoPassword:  sudoPass,
			KeyFile:       keyFile,
			AuthMethod:    authMethod,
			Groups:        groups,
			Metadata:      metadata,
			Tags:          tags,
			ConnectorType: cType,
			SSHJump:       sshJump,
			CredentialKey: credentialSecret,
		}

		// Mark as database source
		if host.Metadata == nil {
			host.Metadata = make(map[string]string)
		}
		host.Metadata["_source"] = "database"

		dbInventory.AddHost(host)
	}

	if err = rows.Err(); err != nil {
		return fmt.Errorf("error iterating host rows: %w", err)
	}

	// Replace (or create) the database inventory in the manager
	invMgr.ReplaceInventory("database", dbInventory)

	log.Debug("Loaded database hosts into inventory", "count", len(dbInventory.GetHosts()))
	return nil
}

// Stop stops the scheduler gracefully
func (s *Scheduler) Stop() error {
	return s.scheduler.Shutdown()
}
