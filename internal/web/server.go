package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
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
		protectedAPI.POST("/playbooks", s.createPlaybook)
		protectedAPI.GET("/playbooks/:id", s.getPlaybook)
		protectedAPI.PUT("/playbooks/:id", s.updatePlaybook)
		protectedAPI.DELETE("/playbooks/:id", s.deletePlaybook)
		protectedAPI.GET("/inventory", s.getInventory)
		protectedAPI.POST("/inventory", s.addHost)
		protectedAPI.PUT("/inventory/:id", s.updateHost)
		protectedAPI.DELETE("/inventory/:id", s.deleteHost)
		protectedAPI.GET("/executions", s.getExecutions)
		protectedAPI.DELETE("/executions", s.clearExecutions)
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

	// Add YAML hosts count
	yamlHosts := s.inventoryManager.GetAllHosts()
	hostsCount += len(yamlHosts)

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

// createPlaybook creates a new playbook
func (s *Server) createPlaybook(c *gin.Context) {
	var req struct {
		Name        string `json:"name" binding:"required"`
		Description string `json:"description"`
		Content     string `json:"content" binding:"required"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Validate YAML content
	_, err := playbook.LoadFromBytes([]byte(req.Content))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid playbook YAML: " + err.Error()})
		return
	}

	// Check if playbook with same name already exists (idempotency)
	var existingID int64
	var existingContent string
	err = s.db.QueryRow("SELECT id, content FROM playbooks WHERE name = ?", req.Name).Scan(&existingID, &existingContent)
	if err == nil {
		// Playbook exists - update if content differs, otherwise return existing
		if existingContent != req.Content {
			_, err := s.db.Exec("UPDATE playbooks SET description = ?, content = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
				req.Description, req.Content, existingID)
			if err != nil {
				s.logger.Error("Failed to update playbook", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update playbook"})
				return
			}
			s.logger.Info("Playbook updated (idempotent operation)", "name", req.Name, "id", existingID)
			c.JSON(http.StatusOK, gin.H{"id": existingID, "message": "Playbook updated"})
		} else {
			s.logger.Info("Playbook already exists with same content (idempotent operation)", "name", req.Name, "id", existingID)
			c.JSON(http.StatusOK, gin.H{"id": existingID, "message": "Playbook already exists"})
		}
		return
	}

	// Playbook doesn't exist, create new one
	result, err := s.db.Exec("INSERT INTO playbooks (name, description, content) VALUES (?, ?, ?)",
		req.Name, req.Description, req.Content)
	if err != nil {
		s.logger.Error("Failed to create playbook", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create playbook"})
		return
	}

	id, _ := result.LastInsertId()
	s.logger.Info("Playbook created successfully", "name", req.Name, "id", id)
	c.JSON(http.StatusCreated, gin.H{"id": id})
}

// getPlaybook retrieves a single playbook
func (s *Server) getPlaybook(c *gin.Context) {
	id := c.Param("id")

	var name, description, content string
	var createdAt, updatedAt string
	err := s.db.QueryRow("SELECT name, description, content, created_at, updated_at FROM playbooks WHERE id = ?", id).Scan(&name, &description, &content, &createdAt, &updatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Playbook not found"})
		} else {
			s.logger.Error("Failed to query playbook", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve playbook"})
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":          id,
		"name":        name,
		"description": description,
		"content":     content,
		"created_at":  createdAt,
		"updated_at":  updatedAt,
	})
}

// updatePlaybook updates an existing playbook
func (s *Server) updatePlaybook(c *gin.Context) {
	id := c.Param("id")

	var req struct {
		Name        string `json:"name" binding:"required"`
		Description string `json:"description"`
		Content     string `json:"content" binding:"required"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Validate YAML content
	_, err := playbook.LoadFromBytes([]byte(req.Content))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid playbook YAML: " + err.Error()})
		return
	}

	_, err = s.db.Exec("UPDATE playbooks SET name = ?, description = ?, content = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		req.Name, req.Description, req.Content, id)
	if err != nil {
		s.logger.Error("Failed to update playbook", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update playbook"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Playbook updated successfully"})
}

// deletePlaybook deletes a playbook
func (s *Server) deletePlaybook(c *gin.Context) {
	id := c.Param("id")

	_, err := s.db.Exec("DELETE FROM playbooks WHERE id = ?", id)
	if err != nil {
		s.logger.Error("Failed to delete playbook", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete playbook"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Playbook deleted successfully"})
}

// getInventory returns the current inventory
func (s *Server) getInventory(c *gin.Context) {
	selectorStr := c.Query("selector")
	var selector *inventory.Selector
	if selectorStr != "" {
		var err error
		selector, err = inventory.ParseSelector(selectorStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid selector: " + err.Error()})
			return
		}
	}

	var hosts []gin.H

	// Add hosts from inventory manager (YAML)
	allHosts := s.inventoryManager.GetAllHosts()
	for _, host := range allHosts {
		if selector != nil && !host.MatchesSelector(selector) {
			continue
		}
		// Convert metadata to JSON string
		metadataBytes, _ := json.Marshal(host.Metadata)
		metadataStr := string(metadataBytes)

		hosts = append(hosts, gin.H{
			"id":          host.ID,
			"address":     host.Address,
			"port":        host.Port,
			"user":        host.User,
			"key_file":    host.KeyFile,
			"auth_method": host.AuthMethod,
			"groups":      strings.Join(host.Groups, ","),
			"metadata":    metadataStr,
			"status":      "unknown", // YAML hosts don't have dynamic status
			"source":      "yaml",
		})
	}

	// Add hosts from database
	rows, err := s.db.Query("SELECT id, address, port, user, key_file, auth_method, groups, metadata, status FROM hosts ORDER BY id")
	if err != nil {
		s.logger.Error("Failed to query hosts from DB", "error", err)
		// Continue with YAML hosts only
	} else {
		defer rows.Close()
		for rows.Next() {
			var id, address, user, keyFile, authMethod, groupsStr, metadataStr, status string
			var port int
			err := rows.Scan(&id, &address, &port, &user, &keyFile, &authMethod, &groupsStr, &metadataStr, &status)
			if err != nil {
				s.logger.Error("Failed to scan host row", "error", err)
				continue
			}

			// Parse groups and metadata
			var groups []string
			if groupsStr != "" {
				groups = strings.Split(groupsStr, ",")
			}
			var metadata map[string]string
			if metadataStr != "" {
				json.Unmarshal([]byte(metadataStr), &metadata)
			}

			host := &inventory.Host{
				ID:         id,
				Address:    address,
				Port:       port,
				User:       user,
				KeyFile:    keyFile,
				AuthMethod: authMethod,
				Groups:     groups,
				Metadata:   metadata,
			}

			// Apply selector filter
			if selector != nil && !host.MatchesSelector(selector) {
				continue
			}

			hosts = append(hosts, gin.H{
				"id":          id,
				"address":     address,
				"port":        port,
				"user":        user,
				"key_file":    keyFile,
				"auth_method": authMethod,
				"groups":      groupsStr,
				"metadata":    metadataStr,
				"status":      status,
				"source":      "db",
			})
		}
		if err = rows.Err(); err != nil {
			s.logger.Error("Error iterating host rows", "error", err)
		}
	}

	c.JSON(http.StatusOK, gin.H{"hosts": hosts})
}

// addHost adds a new host to the inventory
func (s *Server) addHost(c *gin.Context) {
	var req struct {
		ID         string `json:"id" binding:"required"`
		Address    string `json:"address" binding:"required"`
		Port       int    `json:"port"`
		User       string `json:"user"`
		Password   string `json:"password"`
		KeyFile    string `json:"key_file"`
		AuthMethod string `json:"auth_method"`
		Groups     string `json:"groups"`
		Metadata   string `json:"metadata"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if req.Port == 0 {
		req.Port = 22
	}

	// Check if host already exists
	var existingID string
	err := s.db.QueryRow("SELECT id FROM hosts WHERE id = ?", req.ID).Scan(&existingID)
	if err == nil {
		// Host exists, update it (UPSERT pattern for idempotency)
		_, err := s.db.Exec(`UPDATE hosts SET address = ?, port = ?, user = ?, password = ?, key_file = ?, auth_method = ?, groups = ?, metadata = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			req.Address, req.Port, req.User, req.Password, req.KeyFile, req.AuthMethod, req.Groups, req.Metadata, req.ID)
		if err != nil {
			s.logger.Error("Failed to update host", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update host"})
			return
		}
		s.logger.Info("Host updated (idempotent operation)", "id", req.ID)
		c.JSON(http.StatusOK, gin.H{"message": "Host updated successfully", "id": req.ID})
		return
	}

	// Host doesn't exist, create new one
	_, err = s.db.Exec(`INSERT INTO hosts (id, address, port, user, password, key_file, auth_method, groups, metadata)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		req.ID, req.Address, req.Port, req.User, req.Password, req.KeyFile, req.AuthMethod, req.Groups, req.Metadata)
	if err != nil {
		s.logger.Error("Failed to add host", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to add host"})
		return
	}

	s.logger.Info("Host added successfully", "id", req.ID)
	c.JSON(http.StatusCreated, gin.H{"message": "Host added successfully", "id": req.ID})
}

// updateHost updates an existing host
func (s *Server) updateHost(c *gin.Context) {
	id := c.Param("id")

	var req struct {
		Address    string `json:"address" binding:"required"`
		Port       int    `json:"port"`
		User       string `json:"user"`
		Password   string `json:"password"`
		KeyFile    string `json:"key_file"`
		AuthMethod string `json:"auth_method"`
		Groups     string `json:"groups"`
		Metadata   string `json:"metadata"`
		Status     string `json:"status"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if req.Port == 0 {
		req.Port = 22
	}

	_, err := s.db.Exec(`UPDATE hosts SET address = ?, port = ?, user = ?, password = ?, key_file = ?, auth_method = ?, groups = ?, metadata = ?, status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		req.Address, req.Port, req.User, req.Password, req.KeyFile, req.AuthMethod, req.Groups, req.Metadata, req.Status, id)
	if err != nil {
		s.logger.Error("Failed to update host", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update host"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Host updated successfully"})
}

// deleteHost deletes a host from the inventory
func (s *Server) deleteHost(c *gin.Context) {
	id := c.Param("id")

	_, err := s.db.Exec("DELETE FROM hosts WHERE id = ?", id)
	if err != nil {
		s.logger.Error("Failed to delete host", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete host"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Host deleted successfully"})
}

// getExecutions returns the execution history
func (s *Server) getExecutions(c *gin.Context) {
	rows, err := s.db.Query(`
		SELECT e.id, e.playbook_id, p.name as playbook_name, e.status, e.started_at, e.finished_at, e.results
		FROM executions e
		LEFT JOIN playbooks p ON e.playbook_id = p.id
		ORDER BY e.started_at DESC
	`)
	if err != nil {
		s.logger.Error("Failed to query executions", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve executions"})
		return
	}
	defer rows.Close()

	var executions []gin.H
	for rows.Next() {
		var id, playbookId int
		var playbookName, status, startedAt, finishedAt, results string
		err := rows.Scan(&id, &playbookId, &playbookName, &status, &startedAt, &finishedAt, &results)
		if err != nil {
			s.logger.Error("Failed to scan execution row", "error", err)
			continue
		}
		executions = append(executions, gin.H{
			"id":            id,
			"playbook_id":   playbookId,
			"playbook_name": playbookName,
			"status":        status,
			"started_at":    startedAt,
			"finished_at":   finishedAt,
			"results":       results,
		})
	}

	if err = rows.Err(); err != nil {
		s.logger.Error("Error iterating execution rows", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve executions"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"executions": executions})
}

// clearExecutions deletes all execution records
func (s *Server) clearExecutions(c *gin.Context) {
	_, err := s.db.Exec("DELETE FROM executions")
	if err != nil {
		s.logger.Error("Failed to clear executions", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to clear execution history"})
		return
	}

	s.logger.Info("Execution history cleared")
	c.JSON(http.StatusOK, gin.H{"message": "Execution history cleared successfully"})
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

	// Check for running executions (prevent concurrent executions for idempotency)
	var runningCount int
	err = s.db.QueryRow("SELECT COUNT(*) FROM executions WHERE playbook_id = ? AND status = 'running'", id).Scan(&runningCount)
	if err != nil {
		s.logger.Error("Failed to check running executions", "error", err)
	}
	if runningCount > 0 {
		// Return existing running execution info
		var existingExecID int64
		s.db.QueryRow("SELECT id FROM executions WHERE playbook_id = ? AND status = 'running' ORDER BY started_at DESC LIMIT 1", id).Scan(&existingExecID)
		s.logger.Info("Playbook already running (idempotent operation)", "playbook_id", id, "execution_id", existingExecID)
		c.JSON(http.StatusOK, gin.H{
			"message":      "Playbook is already running",
			"playbook_id":  id,
			"execution_id": existingExecID,
		})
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

	// Check if job with same name already exists (idempotency)
	var existingJobID int
	var existingCronExpr string
	var existingPlaybookID int
	err := s.db.QueryRow("SELECT id, cron_expr, playbook_id FROM scheduled_jobs WHERE name = ?", req.Name).Scan(&existingJobID, &existingCronExpr, &existingPlaybookID)
	if err == nil {
		// Job exists - update if configuration differs
		if existingCronExpr != req.CronExpr || existingPlaybookID != req.PlaybookID {
			err := s.scheduler.UpdateScheduledJob(existingJobID, req.Name, req.Description, req.PlaybookID, req.CronExpr, true)
			if err != nil {
				s.logger.Error("Failed to update scheduled job", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update scheduled job"})
				return
			}
			job, _ := s.scheduler.GetScheduledJob(existingJobID)
			s.logger.Info("Scheduled job updated (idempotent operation)", "name", req.Name, "id", existingJobID)
			c.JSON(http.StatusOK, job)
		} else {
			// Same configuration, return existing job
			job, _ := s.scheduler.GetScheduledJob(existingJobID)
			s.logger.Info("Scheduled job already exists (idempotent operation)", "name", req.Name, "id", existingJobID)
			c.JSON(http.StatusOK, job)
		}
		return
	}

	// Job doesn't exist, create new one
	job, err := s.scheduler.CreateScheduledJob(req.Name, req.Description, req.PlaybookID, req.CronExpr)
	if err != nil {
		s.logger.Error("Failed to create scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create scheduled job"})
		return
	}

	s.logger.Info("Scheduled job created successfully", "name", req.Name, "id", job.ID)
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
