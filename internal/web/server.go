package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	_ "github.com/glebarez/sqlite"
	"github.com/spf13/viper"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/playbook"
	"golang.org/x/crypto/bcrypt"
)

// User represents a system user
type User struct {
	Username string
	Password string // In production, this should be hashed
	Role     string
}

// Server represents the web server
type Server struct {
	router           *gin.Engine
	logger           logger.Logger
	port             string
	db               *sql.DB
	templates        string
	executor         *executor.Executor
	inventoryManager *inventory.MultiInventoryManager
	scheduler        *Scheduler
	server           *http.Server
}

// DashboardStats represents dashboard statistics
type DashboardStats struct {
	Playbooks  int
	Hosts      int
	Executions int
	Jobs       int
	Health     string
}

// NewServer creates a new web server instance
func NewServer(logger logger.Logger, port string, inventoryManager *inventory.MultiInventoryManager) *Server {
	// Set Gin to release mode for security
	gin.SetMode(gin.ReleaseMode)

	r := gin.New() // Use New() instead of Default() to avoid default middlewares

	// Add recovery middleware for security
	r.Use(gin.Recovery())

	// Setup session store
	store := cookie.NewStore([]byte("change-this-secret-key-in-production"))
	r.Use(sessions.Sessions("anthesis-session", store))

	// Set trusted proxies for security
	r.SetTrustedProxies([]string{"127.0.0.1", "::1"}) // Only trust localhost

	// Create executor
	maxParallel := viper.GetInt("max_parallel")
	if maxParallel <= 0 {
		maxParallel = 10
	}
	sshTimeout := viper.GetDuration("connection.ssh.timeout") * time.Second
	if sshTimeout <= 0 {
		sshTimeout = 30 * time.Second
	}
	sshKeepAlive := viper.GetBool("connection.ssh.keep_alive")
	keepAliveDuration := 300 * time.Second
	if !sshKeepAlive {
		keepAliveDuration = 0
	}
	exec := executor.NewWithConfig(logger, inventoryManager, maxParallel, sshTimeout, keepAliveDuration)

	server := &Server{
		router:           r,
		logger:           logger,
		port:             port,
		templates:        "./internal/web/templates/*",
		executor:         exec,
		inventoryManager: inventoryManager,
	}

	// Initialize database
	if err := server.initDB(); err != nil {
		logger.Error("Failed to initialize database", "error", err)
		panic(err) // In production, handle this better
	}

	// Initialize scheduler
	scheduler, err := NewScheduler(server.db, logger, exec)
	if err != nil {
		logger.Error("Failed to create scheduler", "error", err)
		panic(err) // In production, handle this better
	}
	server.scheduler = scheduler
	if err := server.scheduler.InitDB(); err != nil {
		logger.Error("Failed to initialize scheduler", "error", err)
		panic(err) // In production, handle this better
	}

	// Load HTML templates
	r.LoadHTMLGlob(server.templates)

	server.setupRoutes()

	return server
}

// initDB initializes the SQLite database and creates tables
func (s *Server) initDB() error {
	var err error
	s.db, err = sql.Open("sqlite", "./anthesis.db")
	if err != nil {
		return err
	}

	// Create users table
	createUsersTableSQL := `
	CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT UNIQUE NOT NULL,
		password_hash TEXT NOT NULL,
		role TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = s.db.Exec(createUsersTableSQL)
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
	_, err = s.db.Exec(createPlaybooksTableSQL)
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
		key_file TEXT,
		auth_method TEXT,
		groups TEXT,
		metadata TEXT,
		status TEXT DEFAULT 'unknown',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`
	_, err = s.db.Exec(createHostsTableSQL)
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
		FOREIGN KEY (playbook_id) REFERENCES playbooks(id)
	);`
	_, err = s.db.Exec(createExecutionsTableSQL)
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
	_, err = s.db.Exec(createScheduledJobsTableSQL)
	if err != nil {
		return err
	}

	// Check if default user exists, if not create it
	var count int
	err = s.db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", "anthesis").Scan(&count)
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
		_, err = s.db.Exec("INSERT INTO users (username, password_hash, role) VALUES (?, ?, ?)",
			"anthesis", string(hashedPassword), "admin")
		if err != nil {
			return err
		}
		s.logger.Info("Created default user")
	}

	return nil
}

// setupRoutes configures the API routes
func (s *Server) setupRoutes() {
	// Public routes
	s.router.GET("/login", s.loginPage)
	s.router.POST("/login", s.login)
	s.router.POST("/logout", s.logout)

	// Protected routes (require authentication)
	protected := s.router.Group("/")
	protected.Use(s.authRequired())
	{
		protected.GET("/", s.dashboard)
		protected.GET("/manage/playbooks", s.managePlaybooks)
		protected.GET("/manage/inventory", s.manageInventory)
		protected.GET("/manage/executions", s.manageExecutions)
		protected.GET("/manage/scheduled-jobs", s.manageScheduledJobs)
		protected.GET("/manage/settings", s.manageSettings)
	}

	// API v1 routes (some protected)
	v1 := s.router.Group("/api/v1")
	{
		v1.GET("/health", s.healthCheck)
	}

	// Protected API routes
	protectedAPI := s.router.Group("/api/v1")
	protectedAPI.Use(s.authRequired())
	{
		protectedAPI.GET("/playbooks", s.listPlaybooks)
		protectedAPI.GET("/inventory", s.getInventory)
		protectedAPI.POST("/playbooks/:id/execute", s.executePlaybook)
		protectedAPI.GET("/stats", s.getStatsHandler)
		protectedAPI.GET("/scheduled-jobs", s.listScheduledJobs)
		protectedAPI.POST("/scheduled-jobs", s.createScheduledJob)
		protectedAPI.GET("/scheduled-jobs/:id", s.getScheduledJob)
		protectedAPI.PUT("/scheduled-jobs/:id", s.updateScheduledJob)
		protectedAPI.DELETE("/scheduled-jobs/:id", s.deleteScheduledJob)
	}
}

// authRequired is a middleware that requires authentication
func (s *Server) authRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		session := sessions.Default(c)
		user := session.Get("user")
		if user == nil {
			c.Redirect(http.StatusFound, "/login")
			c.Abort()
			return
		}
		c.Next()
	}
}

// loginPage serves the login page
func (s *Server) loginPage(c *gin.Context) {
	session := sessions.Default(c)
	errorMsg := session.Get("error")
	if errorMsg != nil {
		session.Delete("error")
		session.Save()
		c.HTML(http.StatusOK, "login.html", gin.H{"Error": errorMsg})
	} else {
		c.HTML(http.StatusOK, "login.html", gin.H{})
	}
}

// login handles user login
func (s *Server) login(c *gin.Context) {
	username := c.PostForm("username")
	password := c.PostForm("password")

	session := sessions.Default(c)

	var hashedPassword string
	var role string
	err := s.db.QueryRow("SELECT password_hash, role FROM users WHERE username = ?", username).Scan(&hashedPassword, &role)
	if err != nil {
		if err == sql.ErrNoRows {
			session.Set("error", "Invalid username or password")
		} else {
			s.logger.Error("Database error during login", "error", err)
			session.Set("error", "Internal server error")
		}
		session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	// Verify password
	err = bcrypt.CompareHashAndPassword([]byte(hashedPassword), []byte(password))
	if err != nil {
		session.Set("error", "Invalid username or password")
		session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	session.Set("user", username)
	session.Set("role", role)
	session.Save()

	s.logger.Info("User logged in", "username", username)
	c.Redirect(http.StatusFound, "/")
}

// logout handles user logout
func (s *Server) logout(c *gin.Context) {
	session := sessions.Default(c)
	user := session.Get("user")
	if user != nil {
		s.logger.Info("User logged out", "username", user.(string))
	}
	session.Clear()
	session.Save()
	c.Redirect(http.StatusFound, "/login")
}

// getStats retrieves actual statistics from the database
func (s *Server) getStats() DashboardStats {
	var playbooksCount, hostsCount, executionsCount, jobsCount int
	var health string = "Good"

	// Count playbooks
	err := s.db.QueryRow("SELECT COUNT(*) FROM playbooks").Scan(&playbooksCount)
	if err != nil {
		s.logger.Error("Failed to count playbooks", "error", err)
		playbooksCount = 0
	}

	// Count hosts
	err = s.db.QueryRow("SELECT COUNT(*) FROM hosts").Scan(&hostsCount)
	if err != nil {
		s.logger.Error("Failed to count hosts", "error", err)
		hostsCount = 0
	}

	// Count executions
	err = s.db.QueryRow("SELECT COUNT(*) FROM executions").Scan(&executionsCount)
	if err != nil {
		s.logger.Error("Failed to count executions", "error", err)
		executionsCount = 0
	}

	// Count scheduled jobs
	err = s.db.QueryRow("SELECT COUNT(*) FROM scheduled_jobs").Scan(&jobsCount)
	if err != nil {
		s.logger.Error("Failed to count scheduled jobs", "error", err)
		jobsCount = 0
	}

	// Check health - simple check if database is responsive
	err = s.db.Ping()
	if err != nil {
		health = "Degraded"
		s.logger.Error("Database health check failed", "error", err)
	}

	return DashboardStats{
		Playbooks:  playbooksCount,
		Hosts:      hostsCount,
		Executions: executionsCount,
		Jobs:       jobsCount,
		Health:     health,
	}
}

// getStatsHandler is an HTTP handler that returns dashboard statistics as JSON
func (s *Server) getStatsHandler(c *gin.Context) {
	stats := s.getStats()
	c.JSON(http.StatusOK, gin.H{"stats": stats})
}

func (s *Server) healthCheck(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "healthy",
		"service": "anthesis-web",
	})
}

// listPlaybooks returns a list of available playbooks
func (s *Server) listPlaybooks(c *gin.Context) {
	rows, err := s.db.Query("SELECT id, name, description FROM playbooks ORDER BY created_at DESC")
	if err != nil {
		s.logger.Error("Failed to query playbooks", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve playbooks"})
		return
	}
	defer rows.Close()

	var playbooks []gin.H
	for rows.Next() {
		var id int
		var name, description string
		err := rows.Scan(&id, &name, &description)
		if err != nil {
			s.logger.Error("Failed to scan playbook row", "error", err)
			continue
		}
		playbooks = append(playbooks, gin.H{
			"id":          id,
			"name":        name,
			"description": description,
		})
	}

	if err = rows.Err(); err != nil {
		s.logger.Error("Error iterating playbook rows", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve playbooks"})
		return
	}

	c.JSON(http.StatusOK, playbooks)
}

// getInventory returns the current inventory
func (s *Server) getInventory(c *gin.Context) {
	rows, err := s.db.Query("SELECT id, address, port, user, auth_method, status FROM hosts ORDER BY id")
	if err != nil {
		s.logger.Error("Failed to query hosts", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve inventory"})
		return
	}
	defer rows.Close()

	var hosts []gin.H
	for rows.Next() {
		var id, address, user, authMethod, status string
		var port int
		err := rows.Scan(&id, &address, &port, &user, &authMethod, &status)
		if err != nil {
			s.logger.Error("Failed to scan host row", "error", err)
			continue
		}
		hosts = append(hosts, gin.H{
			"id":          id,
			"address":     address,
			"port":        port,
			"user":        user,
			"auth_method": authMethod,
			"status":      status,
		})
	}

	if err = rows.Err(); err != nil {
		s.logger.Error("Error iterating host rows", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve inventory"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"hosts": hosts})
}

// executePlaybook executes a playbook
func (s *Server) executePlaybook(c *gin.Context) {
	id := c.Param("id")

	// Get playbook content from database
	var content string
	err := s.db.QueryRow("SELECT content FROM playbooks WHERE id = ?", id).Scan(&content)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Playbook not found"})
			return
		}
		s.logger.Error("Failed to retrieve playbook", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve playbook"})
		return
	}

	// Load playbook from content
	pb, err := playbook.LoadFromBytes([]byte(content))
	if err != nil {
		s.logger.Error("Failed to load playbook", "error", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid playbook content"})
		return
	}

	// Insert execution record
	result, err := s.db.Exec("INSERT INTO executions (playbook_id, status, started_at) VALUES (?, ?, ?)",
		id, "running", time.Now())
	if err != nil {
		s.logger.Error("Failed to create execution record", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to start execution"})
		return
	}
	executionID, _ := result.LastInsertId()

	// Execute playbook asynchronously
	go func() {
		ctx := context.Background()
		execResult, err := s.executor.Apply(ctx, pb)
		status := "completed"
		if err != nil {
			status = "failed"
			s.logger.Error("Playbook execution failed", "error", err)
		}

		// Serialize results
		resultsJSON, _ := json.Marshal(execResult)

		// Update execution record
		_, updateErr := s.db.Exec("UPDATE executions SET status = ?, finished_at = ?, results = ? WHERE id = ?",
			status, time.Now(), string(resultsJSON), executionID)
		if updateErr != nil {
			s.logger.Error("Failed to update execution record", "error", updateErr)
		}
	}()

	c.JSON(http.StatusOK, gin.H{
		"message":      "Playbook execution started",
		"playbook_id":  id,
		"execution_id": executionID,
	})
}

// dashboard serves the main dashboard page
func (s *Server) dashboard(c *gin.Context) {
	session := sessions.Default(c)
	username := session.Get("user")

	// Get real stats from database
	stats := s.getStats()

	c.HTML(http.StatusOK, "dashboard.html", gin.H{
		"Title": "Anthesis Management Panel",
		"User":  username,
		"Stats": stats,
	})
}

// managePlaybooks serves the playbooks management page
func (s *Server) managePlaybooks(c *gin.Context) {
	c.HTML(http.StatusOK, "manage.html", gin.H{
		"Title":   "Playbook Management",
		"Content": "Here you can view, create, edit, and manage your infrastructure playbooks. Upload new playbooks, modify existing ones, and organize them by categories.",
	})
}

// manageInventory serves the inventory management page
func (s *Server) manageInventory(c *gin.Context) {
	c.HTML(http.StatusOK, "manage.html", gin.H{
		"Title":   "Inventory Management",
		"Content": "Manage your infrastructure inventory. Add new hosts, update connection details, organize hosts into groups, and monitor host status.",
	})
}

// manageExecutions serves the execution history page
func (s *Server) manageExecutions(c *gin.Context) {
	c.HTML(http.StatusOK, "manage.html", gin.H{
		"Title":   "Execution History",
		"Content": "View the history of playbook executions. See execution status, logs, timing information, and troubleshoot failed runs.",
	})
}

// manageScheduledJobs serves the scheduled jobs management page
func (s *Server) manageScheduledJobs(c *gin.Context) {
	c.HTML(http.StatusOK, "scheduled-jobs.html", gin.H{
		"Title": "Scheduled Jobs Management",
	})
}

// manageSettings serves the system settings page
func (s *Server) manageSettings(c *gin.Context) {
	c.HTML(http.StatusOK, "manage.html", gin.H{
		"Title":   "System Settings",
		"Content": "Configure system-wide settings including logging levels, connection timeouts, default credentials, and other Anthesis preferences.",
	})
}

// listScheduledJobs returns a list of scheduled jobs
func (s *Server) listScheduledJobs(c *gin.Context) {
	jobs, err := s.scheduler.ListScheduledJobs()
	if err != nil {
		s.logger.Error("Failed to list scheduled jobs", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve scheduled jobs"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"jobs": jobs})
}

// createScheduledJob creates a new scheduled job
func (s *Server) createScheduledJob(c *gin.Context) {
	var req struct {
		Name        string `json:"name" binding:"required"`
		Description string `json:"description"`
		PlaybookID  int    `json:"playbook_id" binding:"required"`
		CronExpr    string `json:"cron_expr" binding:"required"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	job, err := s.scheduler.CreateScheduledJob(req.Name, req.Description, req.PlaybookID, req.CronExpr)
	if err != nil {
		s.logger.Error("Failed to create scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create scheduled job"})
		return
	}

	c.JSON(http.StatusCreated, job)
}

// getScheduledJob retrieves a scheduled job by ID
func (s *Server) getScheduledJob(c *gin.Context) {
	id := c.Param("id")

	var jobID int
	_, err := fmt.Sscanf(id, "%d", &jobID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid job ID"})
		return
	}

	job, err := s.scheduler.GetScheduledJob(jobID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Scheduled job not found"})
			return
		}
		s.logger.Error("Failed to get scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve scheduled job"})
		return
	}

	c.JSON(http.StatusOK, job)
}

// updateScheduledJob updates a scheduled job
func (s *Server) updateScheduledJob(c *gin.Context) {
	id := c.Param("id")

	var jobID int
	_, err := fmt.Sscanf(id, "%d", &jobID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid job ID"})
		return
	}

	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		PlaybookID  int    `json:"playbook_id"`
		CronExpr    string `json:"cron_expr"`
		Enabled     *bool  `json:"enabled"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Get current job to fill in missing fields
	currentJob, err := s.scheduler.GetScheduledJob(jobID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Scheduled job not found"})
			return
		}
		s.logger.Error("Failed to get scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve scheduled job"})
		return
	}

	// Use current values if not provided
	if req.Name == "" {
		req.Name = currentJob.Name
	}
	if req.Description == "" {
		req.Description = currentJob.Description
	}
	if req.PlaybookID == 0 {
		req.PlaybookID = currentJob.PlaybookID
	}
	if req.CronExpr == "" {
		req.CronExpr = currentJob.CronExpr
	}
	enabled := currentJob.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	err = s.scheduler.UpdateScheduledJob(jobID, req.Name, req.Description, req.PlaybookID, req.CronExpr, enabled)
	if err != nil {
		s.logger.Error("Failed to update scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update scheduled job"})
		return
	}

	// Return updated job
	job, err := s.scheduler.GetScheduledJob(jobID)
	if err != nil {
		s.logger.Error("Failed to get updated scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve updated scheduled job"})
		return
	}

	c.JSON(http.StatusOK, job)
}

// deleteScheduledJob deletes a scheduled job
func (s *Server) deleteScheduledJob(c *gin.Context) {
	id := c.Param("id")

	var jobID int
	_, err := fmt.Sscanf(id, "%d", &jobID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid job ID"})
		return
	}

	err = s.scheduler.DeleteScheduledJob(jobID)
	if err != nil {
		s.logger.Error("Failed to delete scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete scheduled job"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Scheduled job deleted successfully"})
}

// Start starts the web server
func (s *Server) Start() error {
	s.server = &http.Server{
		Addr:    ":" + s.port,
		Handler: s.router,
	}

	s.logger.Info("Starting web server", "port", s.port)
	return s.server.ListenAndServe()
}

// Stop stops the web server
func (s *Server) Stop() error {
	s.logger.Info("Stopping web server")
	if s.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.server.Shutdown(ctx); err != nil {
			s.logger.Error("Error shutting down server", "error", err)
			return err
		}
	}
	if s.scheduler != nil {
		if err := s.scheduler.Stop(); err != nil {
			s.logger.Error("Error stopping scheduler", "error", err)
		}
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			s.logger.Error("Error closing database", "error", err)
			return err
		}
	}
	return nil
}
