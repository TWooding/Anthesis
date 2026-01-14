package web

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/twooding/anthesis/internal/logger"
)

// Server represents the web server
type Server struct {
	router *gin.Engine
	logger logger.Logger
	port   string
}

// NewServer creates a new web server instance
func NewServer(logger logger.Logger, port string) *Server {
	r := gin.Default()

	server := &Server{
		router: r,
		logger: logger,
		port:   port,
	}

	server.setupRoutes()

	return server
}

// setupRoutes configures the API routes
func (s *Server) setupRoutes() {
	// API v1 routes
	v1 := s.router.Group("/api/v1")
	{
		v1.GET("/health", s.healthCheck)
		v1.GET("/playbooks", s.listPlaybooks)
		v1.GET("/inventory", s.getInventory)
		v1.POST("/playbooks/:id/execute", s.executePlaybook)
	}

	// Web UI routes
	s.router.GET("/", s.dashboard)
	s.router.GET("/playbooks", s.playbooksPage)
	s.router.GET("/inventory", s.inventoryPage)
}

// healthCheck handles health check requests
func (s *Server) healthCheck(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "healthy",
		"service": "anthesis-web",
	})
}

// listPlaybooks returns a list of available playbooks
func (s *Server) listPlaybooks(c *gin.Context) {
	// TODO: Implement playbook listing from storage
	playbooks := []gin.H{
		{"id": "webserver", "name": "Web Server Setup", "description": "Setup web servers with NGINX"},
		{"id": "database", "name": "Database Setup", "description": "Setup database servers"},
	}
	c.JSON(http.StatusOK, playbooks)
}

// getInventory returns the current inventory
func (s *Server) getInventory(c *gin.Context) {
	// TODO: Implement inventory retrieval
	inventory := gin.H{
		"hosts": []gin.H{
			{"id": "web-01", "address": "192.168.1.10", "status": "online"},
			{"id": "db-01", "address": "192.168.1.11", "status": "online"},
		},
	}
	c.JSON(http.StatusOK, inventory)
}

// executePlaybook executes a playbook
func (s *Server) executePlaybook(c *gin.Context) {
	id := c.Param("id")
	// TODO: Implement playbook execution
	c.JSON(http.StatusOK, gin.H{
		"message":     "Playbook execution started",
		"playbook_id": id,
	})
}

// dashboard serves the main dashboard page
func (s *Server) dashboard(c *gin.Context) {
	c.HTML(http.StatusOK, "dashboard.html", gin.H{
		"title": "Anthesis Dashboard",
	})
}

// playbooksPage serves the playbooks management page
func (s *Server) playbooksPage(c *gin.Context) {
	c.HTML(http.StatusOK, "playbooks.html", gin.H{
		"title": "Playbooks",
	})
}

// inventoryPage serves the inventory management page
func (s *Server) inventoryPage(c *gin.Context) {
	c.HTML(http.StatusOK, "inventory.html", gin.H{
		"title": "Inventory",
	})
}

// Start starts the web server
func (s *Server) Start() error {
	s.logger.Info("Starting web server", "port", s.port)
	return s.router.Run(":" + s.port)
}

// Stop stops the web server
func (s *Server) Stop() error {
	// TODO: Implement graceful shutdown
	s.logger.Info("Stopping web server")
	return nil
}
