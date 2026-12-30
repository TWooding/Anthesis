package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	_ "github.com/glebarez/sqlite"
	"github.com/goccy/go-yaml"
	"github.com/twooding/anthesis/internal/config"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
	"github.com/twooding/anthesis/internal/web/database"
	"github.com/twooding/anthesis/internal/web/handlers"
	"github.com/twooding/anthesis/internal/web/middleware"
	"github.com/twooding/anthesis/internal/web/models"
	"github.com/twooding/anthesis/internal/web/routes"
)

//go:embed templates/*.html static/*
var templateFS embed.FS

// DBOperation represents a database operation to be executed
type DBOperation struct {
	Name   string
	Fn     func() error
	Result chan error
}

// Server represents the web server
type Server struct {
	router            *gin.Engine
	logger            logger.Logger
	host              string
	port              string
	dbPath            string
	db                *sql.DB
	executor          *executor.Executor
	inventoryManager  *inventory.MultiInventoryManager
	scheduler         *Scheduler
	server            *http.Server
	handlers          *handlers.Handlers
	runningExecutions map[int64]context.CancelFunc
	runningMutex      sync.Mutex
	dbOps             chan DBOperation // Database operation queue
	dbOpWg            sync.WaitGroup   // Wait group for database operations
	hostStatuses      map[string]string
	hostStatMu        sync.RWMutex
	config            *config.Service
	roleStore         *models.RoleStore
	serverStarted     chan struct{}
	healthCheckStop   chan struct{}
	dbMu              sync.RWMutex // guards db and dbOps during reset
	accountLockout    *middleware.AccountLockout
	loginRateLimiter  *middleware.RateLimiter
}

// DefaultPlaybookTimeout is the maximum duration a playbook execution may run
// before it is cancelled. Used for both interactive (web) and scheduled runs
// so they share the same bound.
const DefaultPlaybookTimeout = 30 * time.Minute

// NewServer creates a new web server instance
func NewServer(logger logger.Logger, host, port string, dbPath string, inventoryManager *inventory.MultiInventoryManager, exec *executor.Executor, cfg *config.Service) (*Server, error) {
	// Set Gin to release mode for security
	gin.SetMode(gin.ReleaseMode)

	r := gin.New() // Use New() instead of Default() to avoid default middlewares

	// Add recovery middleware for security
	r.Use(gin.Recovery())

	// Add security headers to every response
	r.Use(middleware.SecurityHeaders())

	// Limit request body size globally (10 MB default)
	r.Use(middleware.MaxBodySize(10 << 20))

	// Setup session store with secure configuration
	sessionSecret := []byte(cfg.Get().SessionSecret)
	store := cookie.NewStore(sessionSecret)

	// Configure session options for security
	secureCookies := cfg.Get().SecureCookies
	sessionTimeout := cfg.Get().SessionTimeout
	if sessionTimeout > 0 {
		store.Options(sessions.Options{
			Path:     "/",
			MaxAge:   sessionTimeout * 60, // Convert minutes to seconds
			HttpOnly: true,                // Prevent JavaScript access
			Secure:   secureCookies,       // Requires HTTPS when true
			SameSite: http.SameSiteLaxMode,
		})
	} else {
		// Session cookie (expires when browser closes)
		store.Options(sessions.Options{
			Path:     "/",
			MaxAge:   0,
			HttpOnly: true,
			Secure:   secureCookies,
			SameSite: http.SameSiteLaxMode,
		})
	}

	r.Use(sessions.Sessions("anthesis-session", store))

	// Set trusted proxies for security
	_ = r.SetTrustedProxies([]string{"127.0.0.1", "::1"}) // Only trust localhost

	// Initialize database
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// SQLite optimizations: WAL mode for better concurrent read performance,
	// and connection pool limits appropriate for an embedded database.
	db.SetMaxOpenConns(1) // SQLite only supports one writer at a time
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0) // Connections are reused indefinitely
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		logger.Warn("Failed to enable WAL mode", "error", err)
	}
	if _, err := db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		logger.Warn("Failed to set busy timeout", "error", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		logger.Warn("Failed to enable foreign keys", "error", err)
	}
	// Zero deleted/overwritten content so replaced credentials don't linger in free pages.
	if _, err := db.Exec("PRAGMA secure_delete=ON"); err != nil {
		logger.Warn("Failed to enable secure_delete", "error", err)
	}

	server := &Server{
		router:            r,
		logger:            logger,
		host:              host,
		port:              port,
		dbPath:            dbPath,
		db:                db,
		executor:          exec,
		inventoryManager:  inventoryManager,
		runningExecutions: make(map[int64]context.CancelFunc),
		dbOps:             make(chan DBOperation, 100), // Buffer for 100 operations
		hostStatuses:      make(map[string]string),
		config:            cfg,
		serverStarted:     make(chan struct{}),
		healthCheckStop:   make(chan struct{}),
	}

	// Start the database operation queue processor
	server.startDBOperationQueue()

	// Initialize database tables
	if err := database.InitDB(db, logger); err != nil {
		return nil, fmt.Errorf("failed to initialize database: %w", err)
	}

	if err := sealStoredHostCredentials(db, cfg.Get().CredentialSecret); err != nil {
		logger.Error("Failed to encrypt stored host credentials", "error", err)
	}

	// Clean up stale executions from previous server shutdowns
	if err := server.cleanupStaleExecutions(); err != nil {
		logger.Warn("Failed to cleanup stale executions", "error", err)
		// Continue anyway
	}

	// Initialize handlers
	roleStore := models.NewRoleStore()
	models.DefaultStore = roleStore
	server.roleStore = roleStore

	// Load custom roles from database
	if err := database.LoadCustomRoles(db, roleStore, logger); err != nil {
		logger.Warn("Failed to load custom roles from database", "error", err)
		// Continue anyway - built-in roles are still available
	}

	// Create account lockout tracker for login brute-force protection
	accountLockout := middleware.NewAccountLockout(
		middleware.DefaultMaxLoginAttempts,
		15*time.Minute,
		middleware.DefaultLockoutDuration,
	)
	server.accountLockout = accountLockout

	server.handlers = handlers.NewHandlers(db, logger, exec, inventoryManager, server.getHostStatus, roleStore, accountLockout)

	// Load hosts from database initially
	if err := server.loadDatabaseHostsIntoInventory(); err != nil {
		logger.Error("Failed to load initial database hosts", "error", err)
		// We continue, as database might be empty or we might want to use file inventory only
	}

	// Initialize scheduler
	scheduler, err := NewScheduler(server.db, logger, exec, inventoryManager, server.submitDBOperation, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create scheduler: %w", err)
	}
	server.scheduler = scheduler
	if err := server.scheduler.InitDB(); err != nil {
		return nil, fmt.Errorf("failed to initialize scheduler: %w", err)
	}

	// Load HTML templates and static assets from embedded filesystem
	tmpl := template.Must(template.New("").ParseFS(templateFS, "templates/*.html"))
	r.SetHTMLTemplate(tmpl)

	staticFS, err := fs.Sub(templateFS, "static")
	if err != nil {
		return nil, fmt.Errorf("failed to initialize embedded static assets: %w", err)
	}

	// Create login rate limiter and setup routes with inactivity timeout
	loginRL := middleware.NewRateLimiter(10, 15*time.Minute)
	server.loginRateLimiter = loginRL
	routes.SetupRoutes(r, server, server.handlers, staticFS, loginRL, cfg.Get().InactivityTimeout, cfg.Get().SessionTimeout, cfg.Get().SessionSecret)

	return server, nil
}

// handleDiagnosticError checks if an error is a diagnostic error and returns structured error data
func (s *Server) handleDiagnosticError(err error) gin.H {
	if diag, ok := diagnostic.As(err); ok {
		return gin.H{
			"error": diag.ToStructuredData(),
		}
	}
	return gin.H{"error": err.Error()}
}

func (s *Server) parsePlaybookForWeb(data []byte) (*playbook.Playbook, error) {
	opts := playbook.ParseOptions{
		SourceName:       "playbook.yaml",
		AllowFileImports: false,
	}
	if s.executor != nil {
		opts.Registry = s.executor.Registry()
	}
	res := playbook.ParseBytes(data, opts)
	if err := res.FirstError(); err != nil {
		return nil, err
	}
	return res.Playbook, nil
}

// maxPlaybookValidateBytes matches ImportPlaybook's 1MB ceiling so repeated
// live-editor requests cannot trigger unbounded YAML parsing work.
const maxPlaybookValidateBytes = 1 << 20

// ValidatePlaybook parses and validates Anthesis playbook YAML for the live web
// editor, returning all syntax, schema, macro, module, dependency, and target
// diagnostics in one response.
func (s *Server) ValidatePlaybook(c *gin.Context) {
	// Defense-in-depth permission check (route also enforces APIAuthRequired +
	// RequirePermission(PermPlaybookWrite) + CSRF).
	role := s.currentRole(c)
	if !models.RoleHasPermission(role, models.PermPlaybookWrite) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Access denied: insufficient permissions"})
		return
	}

	var req struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if len(req.Content) > maxPlaybookValidateBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Playbook content too large. Maximum size is 1MB."})
		return
	}

	opts := playbook.ParseOptions{
		SourceName:       "playbook.yaml",
		AllowFileImports: false,
	}
	if s.executor != nil {
		opts.Registry = s.executor.Registry()
	}

	res := playbook.ParseBytes([]byte(req.Content), opts)
	if res.Playbook != nil {
		snapshot, snapErr := s.requestTemplateSnapshot(c)
		if snapErr != nil {
			s.logger.Error("Failed to load templates for playbook validation", "error", snapErr)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load templates"})
			return
		}
		res.Diagnostics = append(res.Diagnostics, playbookTemplateDiagnostics(res.Playbook, snapshot, req.Content)...)
	}

	diagnostics := make([]diagnostic.DiagnosticData, 0, len(res.Diagnostics))
	for _, d := range res.Diagnostics {
		diagnostics = append(diagnostics, d.ToStructuredData())
	}

	warnings := make([]diagnostic.DiagnosticData, 0, len(res.Warnings))
	for _, w := range res.Warnings {
		warnings = append(warnings, w.ToStructuredData())
	}

	summary := gin.H{}
	if res.Playbook != nil {
		summary["name"] = res.Playbook.Metadata.Name
		summary["version"] = res.Playbook.Metadata.Version
		summary["steps"] = len(res.Playbook.Steps)
		summary["targets"] = len(res.Playbook.Targets)

		// Only resolve against inventory (which suggests available groups/hosts
		// on mismatch) if the caller is permitted to read inventory.
		// Reuse the in-memory inventoryManager (kept synced on startup and on
		// every host mutation) instead of re-querying SQLite on every edit check.
		if models.RoleHasPermission(role, models.PermInventoryRead) && s.inventoryManager != nil {
			resolver := executor.NewTargetResolver(s.inventoryManager, s.logger, s.config.Get().DisallowLocal)
			hosts, err := resolver.Resolve(res.Playbook)
			if err != nil {
				if diag, ok := diagnostic.As(err); ok {
					diag.Severity = diagnostic.SeverityWarning
					warnings = append(warnings, diag.ToStructuredData())
				} else {
					w := diagnostic.NewWarning(diagnostic.ErrCodePlaybookInvalidTargets, err.Error())
					warnings = append(warnings, w.ToStructuredData())
				}
			} else {
				summary["resolved_hosts"] = len(hosts)
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"valid":       len(diagnostics) == 0,
		"diagnostics": diagnostics,
		"warnings":    warnings,
		"summary":     summary,
	})
}

// pageContext builds a gin.H with standard fields (Role, IsAdmin, and all
// permission booleans) for any page template. Extra key/values can be passed
// in via the pairs vararg (key string, value any, key string, value any, …).
func (s *Server) pageContext(c *gin.Context, pairs ...any) gin.H {
	session := sessions.Default(c)
	role, _ := session.Get("role").(string)

	ctx := gin.H{
		"User":      session.Get("user"),
		"Role":      role,
		"IsAdmin":   role == "admin",
		"CSRFToken": c.GetString("csrf"),
	}

	// Merge permission flags from RoleStore
	if s.roleStore != nil {
		for k, v := range s.roleStore.TemplateContext(role) {
			ctx[k] = v
		}
	}

	// Merge caller-supplied pairs
	for i := 0; i+1 < len(pairs); i += 2 {
		if key, ok := pairs[i].(string); ok {
			ctx[key] = pairs[i+1]
		}
	}
	return ctx
}

func (s *Server) jsonError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"error": message})
}

func (s *Server) bindJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		s.logger.Error("JSON bind failed", "error", err)
		s.jsonError(c, http.StatusBadRequest, "Invalid request body")
		return false
	}
	return true
}

func (s *Server) defaultPort(connectorType string) int {
	switch strings.ToLower(connectorType) {
	case "winrm":
		return 5985
	case "local":
		return 0
	default:
		return 22
	}
}

func (s *Server) uniqueInventoryHosts() []*inventory.Host {
	hosts := s.inventoryManager.GetAllHosts()
	seen := make(map[string]struct{}, len(hosts))
	unique := make([]*inventory.Host, 0, len(hosts))
	for _, host := range hosts {
		if _, ok := seen[host.ID]; ok {
			continue
		}
		seen[host.ID] = struct{}{}
		unique = append(unique, host)
	}
	return unique
}

func parseJSONMap(input string) (map[string]string, error) {
	result := make(map[string]string)
	if strings.TrimSpace(input) == "" {
		return result, nil
	}
	if err := json.Unmarshal([]byte(input), &result); err != nil {
		return nil, err
	}
	return result, nil
}

// Implement ServerInterface methods by delegating to handlers

func (s *Server) LoginPage(c *gin.Context) {
	session := sessions.Default(c)
	errorMsg := session.Get("error")
	timeoutParam := c.Query("timeout")

	var displayError any
	if timeoutParam == "1" {
		displayError = "Your session has expired. Please log in again."
	} else if errorMsg != nil {
		displayError = errorMsg
		session.Delete("error")
		_ = session.Save()
	}

	cfg := s.config.Get()
	ctx := gin.H{"CSRFToken": c.GetString("csrf"), "SSOEnabled": cfg.SSOEnabled}
	if displayError != nil {
		ctx["Error"] = displayError
	}
	c.HTML(http.StatusOK, "login.html", ctx)
}

func (s *Server) Login(c *gin.Context) {
	s.handlers.Auth.Login(c)
}

const maxSSOResponseBytes = 1 << 20

var awsIPv6IMDS = net.ParseIP("fd00:ec2::254")

var (
	// ssoDiscoveryHostPattern accepts RFC 1123 host labels and dotted-decimal
	// IPv4 literals. IPv6 literals are rejected here and still checked by
	// isBlockedDiscoveryIP where they come from configuration or redirects.
	ssoDiscoveryHostPattern = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	ssoDiscoveryPortPattern = regexp.MustCompile(`^[0-9]{0,5}$`)
	ssoDiscoveryPathPattern = regexp.MustCompile(`^/(?:[A-Za-z0-9._~!$&'()*+,;=:@%/-]|%[0-9A-Fa-f]{2})*$`)
)

func isLoopbackHost(host string) bool {
	h := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		h = parsedHost
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func validateSSOEndpointURL(raw string, allowLoopbackHTTP bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("URL must include a host")
	}
	if u.User != nil {
		return nil, errors.New("URL must not include credentials")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u, nil
	case "http":
		if allowLoopbackHTTP && isLoopbackHost(u.Host) {
			return u, nil
		}
		return nil, errors.New("URL must use https")
	default:
		return nil, errors.New("URL must use https")
	}
}

// isBlockedDiscoveryIP rejects loopback, link-local (including IPv4 IMDS),
// unspecified, multicast, and AWS IPv6 IMDS addresses.
// shortcut: RFC1918/ULA private IPs stay allowed over HTTPS for self-hosted
// intranet IdPs; add ip.IsPrivate() if exposing Anthesis as a multi-tenant SaaS.
func isBlockedDiscoveryIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() ||
		ip.IsMulticast() ||
		ip.Equal(awsIPv6IMDS)
}

// buildSSODiscoveryURL validates an OIDC discovery URL and rebuilds it from
// validated components so the outbound request never uses a raw user-supplied
// URL. Discovery targets must be HTTPS, have a syntactically valid hostname,
// and use an optional numeric port and path made of safe URL path characters.
func buildSSODiscoveryURL(raw string) (string, error) {
	u, err := validateSSOEndpointURL(raw, false)
	if err != nil {
		return "", err
	}
	if isLoopbackHost(u.Host) {
		return "", errors.New("discovery URL must not target loopback addresses")
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil && isBlockedDiscoveryIP(ip) {
		return "", errors.New("discovery URL targets a blocked address")
	}
	if len(host) > 253 {
		return "", errors.New("discovery URL hostname is too long")
	}
	if !ssoDiscoveryHostPattern.MatchString(host) {
		return "", errors.New("discovery URL must use a valid hostname")
	}

	port := u.Port()
	if !ssoDiscoveryPortPattern.MatchString(port) {
		return "", errors.New("discovery URL has an invalid port")
	}
	if port != "" {
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return "", errors.New("discovery URL has an invalid port")
		}
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("discovery URL must not include a query or fragment")
	}

	escapedPath := u.EscapedPath()
	if escapedPath == "" {
		escapedPath = "/"
	}
	if !ssoDiscoveryPathPattern.MatchString(escapedPath) {
		return "", errors.New("discovery URL has an invalid path")
	}

	authority := host
	if port != "" {
		authority = net.JoinHostPort(host, port)
	}
	return "https://" + authority + escapedPath, nil
}

func newSSODiscoveryClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			var ips []net.IP
			if ip := net.ParseIP(host); ip != nil {
				ips = []net.IP{ip}
			} else {
				addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, err
				}
				if len(addrs) == 0 {
					return nil, fmt.Errorf("no addresses resolved for %s", host)
				}
				for _, a := range addrs {
					ips = append(ips, a.IP)
				}
			}
			for _, ip := range ips {
				if isBlockedDiscoveryIP(ip) {
					return nil, fmt.Errorf("refusing connection to blocked IP %s", ip.String())
				}
			}
			var lastErr error
			for _, ip := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			u, err := validateSSOEndpointURL(req.URL.String(), false)
			if err != nil {
				return err
			}
			if isLoopbackHost(u.Host) {
				return errors.New("redirect to loopback host refused")
			}
			if ip := net.ParseIP(u.Hostname()); ip != nil && isBlockedDiscoveryIP(ip) {
				return errors.New("redirect to blocked IP refused")
			}
			return nil
		},
	}
}

func readBoundedBody(r io.Reader, maxBytes int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("response body exceeds %d bytes", maxBytes)
	}
	return body, nil
}

// resolveSSOUser binds an OIDC subject to a local user account without ever
// hijacking local password accounts or trusting unverified claims.
func (s *Server) resolveSSOUser(sub, verifiedEmail string) (string, error) {
	var boundUsername string
	err := s.db.QueryRow("SELECT username FROM users WHERE sso_subject = ?", sub).Scan(&boundUsername)
	if err == nil {
		return boundUsername, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	candidate := sub
	if verifiedEmail != "" {
		candidate = verifiedEmail
	}

	var existingID int64
	var passwordHash, existingSub string
	err = s.db.QueryRow(
		"SELECT id, password_hash, COALESCE(sso_subject, '') FROM users WHERE username = ?",
		candidate,
	).Scan(&existingID, &passwordHash, &existingSub)
	if err == nil {
		if existingSub != "" {
			return "", fmt.Errorf("username %q is already bound to a different SSO subject", candidate)
		}
		if passwordHash != "" {
			return "", fmt.Errorf("username %q belongs to a local password account", candidate)
		}
		res, updErr := s.db.Exec(
			"UPDATE users SET sso_subject = ? WHERE id = ? AND password_hash = '' AND COALESCE(sso_subject, '') = ''",
			sub, existingID,
		)
		if updErr != nil {
			return "", updErr
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return "", fmt.Errorf("failed to bind SSO subject for %q", candidate)
		}
		return candidate, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	if _, err := s.db.Exec(
		"INSERT INTO users (username, password_hash, role, sso_subject) VALUES (?, ?, ?, ?)",
		candidate, "", "viewer", sub,
	); err != nil {
		return "", err
	}
	return candidate, nil
}

// SSOLogin starts the OAuth2 SSO flow
func (s *Server) SSOLogin(c *gin.Context) {
	cfg := s.config.Get()
	if !cfg.SSOEnabled || cfg.SSOClientID == "" || cfg.SSOClientSecret == "" || cfg.SSOAuthURL == "" || cfg.SSOTokenURL == "" || cfg.SSORedirectURL == "" {
		c.String(http.StatusNotImplemented, "SSO is not configured on this server")
		return
	}
	if _, err := validateSSOEndpointURL(cfg.SSOAuthURL, true); err != nil {
		s.logger.Error("Invalid SSO auth URL", "error", err)
		c.String(http.StatusInternalServerError, "SSO is misconfigured on this server")
		return
	}
	if _, err := validateSSOEndpointURL(cfg.SSOTokenURL, true); err != nil {
		s.logger.Error("Invalid SSO token URL", "error", err)
		c.String(http.StatusInternalServerError, "SSO is misconfigured on this server")
		return
	}

	oauthCfg := &oauth2.Config{
		ClientID:     cfg.SSOClientID,
		ClientSecret: cfg.SSOClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  cfg.SSOAuthURL,
			TokenURL: cfg.SSOTokenURL,
		},
		RedirectURL: cfg.SSORedirectURL,
		Scopes:      []string{},
	}
	if cfg.SSOScopes != "" {
		for _, scc := range strings.Split(cfg.SSOScopes, ",") {
			oauthCfg.Scopes = append(oauthCfg.Scopes, strings.TrimSpace(scc))
		}
	}

	// generate state
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		s.logger.Error("Failed to generate oauth state", "error", err)
		c.String(http.StatusInternalServerError, "Internal error")
		return
	}
	state := hex.EncodeToString(b)

	session := sessions.Default(c)
	session.Set("oauth_state", state)
	_ = session.Save()

	authURL := oauthCfg.AuthCodeURL(state, oauth2.AccessTypeOffline)
	c.Redirect(http.StatusFound, authURL)
}

func (s *Server) SSOCallback(c *gin.Context) {
	cfg := s.config.Get()
	if !cfg.SSOEnabled {
		c.String(http.StatusNotImplemented, "SSO is not configured on this server")
		return
	}
	for name, rawURL := range map[string]string{
		"auth_url":     cfg.SSOAuthURL,
		"token_url":    cfg.SSOTokenURL,
		"userinfo_url": cfg.SSOUserInfoURL,
	} {
		if _, err := validateSSOEndpointURL(rawURL, true); err != nil {
			s.logger.Error("Invalid SSO endpoint URL", "field", name, "error", err)
			c.Redirect(http.StatusFound, "/login")
			return
		}
	}

	oauthCfg := &oauth2.Config{
		ClientID:     cfg.SSOClientID,
		ClientSecret: cfg.SSOClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  cfg.SSOAuthURL,
			TokenURL: cfg.SSOTokenURL,
		},
		RedirectURL: cfg.SSORedirectURL,
		Scopes:      []string{},
	}
	if cfg.SSOScopes != "" {
		for _, scc := range strings.Split(cfg.SSOScopes, ",") {
			oauthCfg.Scopes = append(oauthCfg.Scopes, strings.TrimSpace(scc))
		}
	}

	session := sessions.Default(c)
	expectedStr, _ := session.Get("oauth_state").(string)
	session.Delete("oauth_state")
	_ = session.Save()

	state := c.Query("state")
	if expectedStr == "" || state == "" || subtle.ConstantTimeCompare([]byte(expectedStr), []byte(state)) != 1 {
		s.logger.Warn("OAuth2 state mismatch")
		c.Redirect(http.StatusFound, "/login")
		return
	}

	code := c.Query("code")
	if code == "" {
		s.logger.Warn("OAuth2 callback missing code")
		c.Redirect(http.StatusFound, "/login")
		return
	}

	ssoCtx, ssoCancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer ssoCancel()
	token, err := oauthCfg.Exchange(ssoCtx, code)
	if err != nil {
		s.logger.Error("Failed to exchange token", "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}

	req, err := http.NewRequestWithContext(ssoCtx, http.MethodGet, cfg.SSOUserInfoURL, nil)
	if err != nil {
		s.logger.Error("Failed to build userinfo request", "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	ssoClient := &http.Client{Timeout: 10 * time.Second}
	resp, err := ssoClient.Do(req)
	if err != nil {
		s.logger.Error("Failed to fetch userinfo", "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		s.logger.Error("Userinfo endpoint returned non-OK status", "status", resp.StatusCode)
		c.Redirect(http.StatusFound, "/login")
		return
	}
	body, err := readBoundedBody(resp.Body, maxSSOResponseBytes)
	if err != nil {
		s.logger.Error("Failed to read userinfo response body", "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}

	var info map[string]any
	if err := json.Unmarshal(body, &info); err != nil {
		s.logger.Error("Failed to parse userinfo", "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}

	sub, _ := info["sub"].(string)
	sub = strings.TrimSpace(sub)
	if sub == "" {
		s.logger.Error("Userinfo did not contain a sub claim")
		c.Redirect(http.StatusFound, "/login")
		return
	}

	var verifiedEmail string
	if emailVerified, _ := info["email_verified"].(bool); emailVerified {
		if v, ok := info["email"].(string); ok {
			verifiedEmail = strings.TrimSpace(v)
		}
	}

	username, err := s.resolveSSOUser(sub, verifiedEmail)
	if err != nil {
		s.logger.Warn("SSO user resolution refused", "sub", sub, "error", err)
		session.Set("error", "SSO login could not be linked to an account")
		_ = session.Save()
		c.Redirect(http.StatusFound, "/login")
		return
	}

	if err := middleware.StartSession(c, username, s.handlers.Auth.LookupUser); err != nil {
		s.logger.Error("Failed to start SSO session", "username", username, "error", err)
		c.Redirect(http.StatusFound, "/login")
		return
	}

	_, _ = s.db.Exec("UPDATE users SET last_login = CURRENT_TIMESTAMP WHERE username = ?", username)

	s.logger.Info("User logged in via SSO", "username", username)
	c.Redirect(http.StatusFound, "/")
}

// SSODiscover accepts an issuer or discovery URL and returns endpoints usable for config autofill
func (s *Server) SSODiscover(c *gin.Context) {
	var req struct {
		Issuer string `json:"issuer"`
		URL    string `json:"url"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	src := strings.TrimSpace(req.Issuer)
	if src == "" {
		src = strings.TrimSpace(req.URL)
	}
	if src == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "issuer or url required"})
		return
	}

	// If issuer looks like an issuer base, append standard well-known path
	discovery := src
	if !strings.Contains(src, "/.well-known/") {
		discovery = strings.TrimRight(src, "/") + "/.well-known/openid-configuration"
	}

	discoveryURL, err := buildSSODiscoveryURL(discovery)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid discovery URL: " + err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	reqHttp, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid discovery URL"})
		return
	}
	resp, err := newSSODiscoveryClient().Do(reqHttp)
	if err != nil {
		s.logger.Error("Failed to fetch discovery document", "error", err, "url", discoveryURL)
		c.JSON(http.StatusBadGateway, gin.H{"error": "failed to fetch discovery document"})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.JSON(http.StatusBadGateway, gin.H{"error": "discovery document returned non-OK status"})
		return
	}
	body, err := readBoundedBody(resp.Body, maxSSOResponseBytes)
	if err != nil {
		s.logger.Error("Failed to read discovery response body", "error", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "failed to read discovery document"})
		return
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		s.logger.Error("Failed to parse discovery document", "error", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "invalid discovery document"})
		return
	}

	out := gin.H{}
	if v, ok := doc["authorization_endpoint"].(string); ok {
		out["auth_url"] = v
	}
	if v, ok := doc["token_endpoint"].(string); ok {
		out["token_url"] = v
	}
	if v, ok := doc["userinfo_endpoint"].(string); ok {
		out["userinfo_url"] = v
	}
	// scopes_supported can be an array
	if v, ok := doc["scopes_supported"].([]any); ok {
		var scopes []string
		for _, s2 := range v {
			if s3, ok := s2.(string); ok {
				scopes = append(scopes, s3)
			}
		}
		out["scopes"] = strings.Join(scopes, ",")
	}

	c.JSON(http.StatusOK, out)
}

func (s *Server) Logout(c *gin.Context) {
	s.handlers.Auth.Logout(c)
}

func (s *Server) ManageUsers(c *gin.Context) {
	ctx := s.pageContext(c,
		"Title", "Users & Roles",
		"ActiveNav", "users",
		"PageScript", "users.js",
	)
	c.HTML(http.StatusOK, "users.html", ctx)
}

// getStatsHandler is an HTTP handler that returns dashboard statistics as JSON
func (s *Server) GetStatsHandler(c *gin.Context) {
	stats := s.handlers.Dashboard.GetStats()
	c.JSON(http.StatusOK, gin.H{"stats": stats})
}

func (s *Server) HealthCheck(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "healthy",
		"service": "anthesis-web",
	})
}

// getCurrentUserID returns the authenticated user's database ID, as verified by
// the auth middleware. 0 (no such user) if unset, so it never matches an owner.
func (s *Server) getCurrentUserID(c *gin.Context) int64 {
	return c.GetInt64("currentUserID")
}

func (s *Server) currentRole(c *gin.Context) models.Role {
	roleVal, _ := c.Get("currentRole")
	role, _ := roleVal.(string)
	return models.Role(role)
}

func (s *Server) isAdminPlaybookUser(c *gin.Context) bool {
	return roleIsPlaybookAdmin(string(s.currentRole(c)))
}

func (s *Server) canUpdatePlaybook(c *gin.Context, ownerID int64) bool {
	role := s.currentRole(c)
	if models.RoleHasPermission(role, models.PermPlaybookUpdateAny) {
		return true
	}
	return ownerID == s.getCurrentUserID(c) && models.RoleHasPermission(role, models.PermPlaybookUpdateOwn)
}

func (s *Server) canDeletePlaybook(c *gin.Context, ownerID int64) bool {
	role := s.currentRole(c)
	if models.RoleHasPermission(role, models.PermPlaybookDeleteAny) {
		return true
	}
	return ownerID == s.getCurrentUserID(c) && models.RoleHasPermission(role, models.PermPlaybookDeleteOwn)
}

func (s *Server) authorizePlaybookAccess(c *gin.Context, playbookID int, ownerID int64, visibility string) bool {
	currentUserID := s.getCurrentUserID(c)
	currentRole := string(s.currentRole(c))
	adminAccess := s.isAdminPlaybookUser(c)

	if visibility == "private" && ownerID != currentUserID && !adminAccess {
		c.JSON(http.StatusForbidden, gin.H{"error": "Access denied: private playbook"})
		return false
	}
	if visibility == "shared" && ownerID != currentUserID && !adminAccess {
		allowed, err := s.playbookSharedWithUser(playbookID, currentUserID, currentRole)
		if err != nil {
			s.logger.Error("Failed to check shared playbook access", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve playbook"})
			return false
		}
		if !allowed {
			c.JSON(http.StatusForbidden, gin.H{"error": "Access denied: shared playbook"})
			return false
		}
	}
	return true
}

func (s *Server) canUserAccessPlaybookByID(c *gin.Context, playbookID int) bool {
	if s.isAdminPlaybookUser(c) {
		return true
	}
	var ownerID int64
	var visibility string
	err := s.db.QueryRow("SELECT owner_id, visibility FROM playbooks WHERE id = ?", playbookID).Scan(&ownerID, &visibility)
	if err != nil {
		return false
	}
	currentUserID := s.getCurrentUserID(c)
	if visibility == "global" || ownerID == currentUserID {
		return true
	}
	if visibility == "shared" {
		allowed, err := s.playbookSharedWithUser(playbookID, currentUserID, string(s.currentRole(c)))
		return err == nil && allowed
	}
	return false
}

// playbookAuthError carries an authorization or validation failure from
// authorizePlaybookForUser so HTTP handlers preserve exact status codes and
// structured diagnostics while the scheduler can log a clean error message.
type playbookAuthError struct {
	status  int
	message string
	diagErr error
}

func (e *playbookAuthError) Error() string {
	if e.diagErr != nil {
		return e.diagErr.Error()
	}
	return e.message
}

// playbookRequiresLocalExec reports whether pb targets any local controller host
// (via top-level or step-level targets) or accesses the local controller
// filesystem (via the transfer module, local content_file, nested playbook
// inclusion, or import_macros).
func playbookRequiresLocalExec(pb *playbook.Playbook, resolver *executor.TargetResolver, resolvedHosts []*inventory.Host) (bool, error) {
	for _, h := range resolvedHosts {
		if resolver.IsHostLocal(h) {
			return true, nil
		}
	}
	if len(pb.ImportMacros) > 0 {
		return true, nil
	}
	for _, step := range pb.Steps {
		if step.Module == "transfer" || step.Playbook != nil {
			return true, nil
		}
		if step.Module == "file" {
			if raw, ok := step.Config["content_file"]; ok && raw != nil {
				// Relative content_file paths resolve against the Web UI template
				// SourceFS, whereas absolute paths read the controller filesystem.
				if value, isString := raw.(string); !isString || module.IsAbsContentPath(strings.TrimSpace(value)) {
					return true, nil
				}
			}
		}
		if len(step.Targets) == 0 {
			continue
		}
		var staticTargets []string
		for _, t := range step.Targets {
			trimmed := strings.TrimSpace(t)
			if strings.EqualFold(trimmed, "localhost") || strings.EqualFold(trimmed, "127.0.0.1") || strings.EqualFold(trimmed, "::1") {
				return true, nil
			}
			if !strings.Contains(trimmed, "{{") {
				staticTargets = append(staticTargets, trimmed)
			}
		}
		if len(staticTargets) > 0 {
			stepHosts, err := resolver.Resolve(&playbook.Playbook{Targets: staticTargets})
			if err != nil {
				return false, err
			}
			for _, sh := range stepHosts {
				if resolver.IsHostLocal(sh) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// authorizePlaybookForUser loads playbookID, enforces visibility/share access
// for (userID, role), resolves targets under the configured DisallowLocal
// policy, enforces PermPlaybookLocalExec for any local host or controller-
// filesystem module, and attaches the user's template SourceFS. Shared by
// interactive HTTP execution/planning/scheduling and scheduled job runs.
func authorizePlaybookForUser(
	db *sql.DB,
	invMgr *inventory.MultiInventoryManager,
	log logger.Logger,
	cfg *config.Service,
	playbookID int,
	userID int64,
	username, role, action string,
) (*playbook.Playbook, *playbookAuthError) {
	var content, visibility string
	var ownerID int64
	err := db.QueryRow(`SELECT content, owner_id, visibility FROM playbooks WHERE id = ?`, playbookID).Scan(&content, &ownerID, &visibility)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &playbookAuthError{status: http.StatusNotFound, message: "Playbook not found"}
		}
		log.Error("Failed to retrieve playbook", "error", err)
		return nil, &playbookAuthError{status: http.StatusInternalServerError, message: "Failed to retrieve playbook"}
	}

	adminAccess := roleIsPlaybookAdmin(role)
	if visibility == "private" && ownerID != userID && !adminAccess {
		return nil, &playbookAuthError{status: http.StatusForbidden, message: "Access denied: private playbook"}
	}
	if visibility == "shared" && ownerID != userID && !adminAccess {
		allowed, err := playbookSharedWithUser(db, playbookID, userID, role)
		if err != nil {
			log.Error("Failed to check shared playbook access", "error", err)
			return nil, &playbookAuthError{status: http.StatusInternalServerError, message: "Failed to retrieve playbook"}
		}
		if !allowed {
			return nil, &playbookAuthError{status: http.StatusForbidden, message: "Access denied: shared playbook"}
		}
	}

	pb, err := playbook.LoadFromBytes([]byte(content))
	if err != nil {
		log.Error("Failed to load playbook", "error", err)
		return nil, &playbookAuthError{status: http.StatusBadRequest, diagErr: err}
	}

	credSecret := ""
	disallowLocal := false
	if cfg != nil {
		c := cfg.Get()
		credSecret = c.CredentialSecret
		disallowLocal = c.DisallowLocal
	}

	if err := loadDatabaseHostsIntoInventory(db, log, invMgr, credSecret); err != nil {
		log.Error("Failed to load database hosts into inventory", "error", err)
		return nil, &playbookAuthError{status: http.StatusInternalServerError, message: "Failed to load database hosts"}
	}

	resolver := executor.NewTargetResolver(invMgr, log, disallowLocal)
	hosts, err := resolver.Resolve(pb)
	if err != nil {
		log.Error("Failed to resolve playbook targets", "error", err)
		return nil, &playbookAuthError{status: http.StatusBadRequest, diagErr: err}
	}

	requiresLocal, err := playbookRequiresLocalExec(pb, resolver, hosts)
	if err != nil {
		log.Error("Failed to resolve step targets", "error", err)
		return nil, &playbookAuthError{status: http.StatusBadRequest, diagErr: err}
	}

	hasLocalExec := models.RoleHasPermission(models.Role(role), models.PermPlaybookLocalExec)
	if requiresLocal && !hasLocalExec {
		log.Warn("User attempted local playbook operation without permission",
			"action", action, "user", username, "role", role)
		return nil, &playbookAuthError{
			status:  http.StatusForbidden,
			message: fmt.Sprintf("Permission denied: %s of playbooks that target the local system or access the controller filesystem is restricted to administrators.", action),
		}
	}

	snapshot, err := loadTemplateSnapshot(db, userID, role)
	if err != nil {
		log.Error("Failed to load templates for playbook", "error", err)
		return nil, &playbookAuthError{status: http.StatusInternalServerError, message: "Failed to load templates"}
	}
	if diags := playbookTemplateDiagnostics(pb, snapshot, content); len(diags) > 0 {
		return nil, &playbookAuthError{status: http.StatusBadRequest, diagErr: diags[0]}
	}

	pb.SourceFS = dbTemplateFS(snapshot)
	pb.DisallowLocalFiles = disallowLocal || !hasLocalExec
	return pb, nil
}

// authorizePlaybookForExecution loads playbookID, enforces visibility/share
// access, resolves targets under the configured DisallowLocal policy, attaches
// the caller's template SourceFS, and enforces PermPlaybookLocalExec for any
// local host or controller-filesystem module. On failure it writes the HTTP
// response and returns (nil, false).
func (s *Server) authorizePlaybookForExecution(c *gin.Context, playbookID int, action string) (*playbook.Playbook, bool) {
	roleVal, exists := c.Get("currentRole")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication required"})
		return nil, false
	}
	role, ok := roleVal.(string)
	if !ok {
		c.AbortWithStatus(http.StatusInternalServerError)
		return nil, false
	}
	usernameVal, _ := c.Get("currentUser")
	username, _ := usernameVal.(string)

	pb, authErr := authorizePlaybookForUser(
		s.db, s.inventoryManager, s.logger, s.config,
		playbookID, s.getCurrentUserID(c), username, role, action,
	)
	if authErr != nil {
		if authErr.diagErr != nil {
			c.JSON(authErr.status, s.handleDiagnosticError(authErr.diagErr))
		} else {
			c.JSON(authErr.status, gin.H{"error": authErr.message})
		}
		return nil, false
	}
	return pb, true
}

func playbookSharedWithUser(db *sql.DB, playbookID int, userID int64, role string) (bool, error) {
	var count int
	err := db.QueryRow(`
		SELECT COUNT(*)
		FROM playbook_shares
		WHERE playbook_id = ? AND (user_id = ? OR role = ?)
	`, playbookID, userID, role).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *Server) playbookSharedWithUser(playbookID int, userID int64, role string) (bool, error) {
	return playbookSharedWithUser(s.db, playbookID, userID, role)
}

func (s *Server) savePlaybookShares(playbookID int64, sharedUsers, sharedRoles []string, visibility string) error {
	_, err := s.db.Exec("DELETE FROM playbook_shares WHERE playbook_id = ?", playbookID)
	if err != nil {
		return err
	}
	if visibility != "shared" {
		return nil
	}
	if len(sharedUsers) == 0 && len(sharedRoles) == 0 {
		return fmt.Errorf("shared playbook must specify at least one user or role")
	}

	seenUsers := map[int64]bool{}
	seenRoles := map[string]bool{}
	for _, username := range sharedUsers {
		username = strings.TrimSpace(username)
		if username == "" {
			continue
		}
		var userID int64
		if err := s.db.QueryRow("SELECT id FROM users WHERE username = ?", username).Scan(&userID); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("unknown shared user: %s", username)
			}
			return err
		}
		if seenUsers[userID] {
			continue
		}
		seenUsers[userID] = true
		if _, err := s.db.Exec("INSERT INTO playbook_shares (playbook_id, user_id) VALUES (?, ?)", playbookID, userID); err != nil {
			return err
		}
	}

	for _, roleName := range sharedRoles {
		roleName = strings.TrimSpace(roleName)
		if roleName == "" {
			continue
		}
		if !models.IsValidRole(roleName) {
			return fmt.Errorf("unknown shared role: %s", roleName)
		}
		if seenRoles[roleName] {
			continue
		}
		seenRoles[roleName] = true
		if _, err := s.db.Exec("INSERT INTO playbook_shares (playbook_id, role) VALUES (?, ?)", playbookID, roleName); err != nil {
			return err
		}
	}

	return nil
}

// listPlaybooks returns a list of available playbooks
func (s *Server) ListPlaybooks(c *gin.Context) {
	currentUserID := s.getCurrentUserID(c)
	adminAccess := s.isAdminPlaybookUser(c)
	roleVal, _ := c.Get("currentRole")
	currentRole, _ := roleVal.(string)

	query := `
		SELECT DISTINCT p.id, p.name, p.description, p.owner_id, p.visibility, COALESCE(u.username, '') AS owner_name, p.created_at, p.updated_at
		FROM playbooks p
		LEFT JOIN users u ON p.owner_id = u.id
		LEFT JOIN playbook_shares ps ON ps.playbook_id = p.id
		WHERE p.visibility = 'global'
		   OR p.owner_id = ?
		   OR (p.visibility = 'shared' AND (ps.user_id = ? OR ps.role = ?))
		ORDER BY p.created_at DESC`
	if adminAccess {
		query = `
		SELECT p.id, p.name, p.description, p.owner_id, p.visibility, COALESCE(u.username, '') AS owner_name, p.created_at, p.updated_at
		FROM playbooks p
		LEFT JOIN users u ON p.owner_id = u.id
		ORDER BY p.created_at DESC`
	}

	var rows *sql.Rows
	var err error
	if adminAccess {
		rows, err = s.db.Query(query)
	} else {
		rows, err = s.db.Query(query, currentUserID, currentUserID, currentRole)
	}
	if err != nil {
		s.logger.Error("Failed to query playbooks", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve playbooks"})
		return
	}
	defer rows.Close()

	playbooks := []gin.H{}
	for rows.Next() {
		var id int
		var name, description, visibility, ownerName, createdAt, updatedAt string
		var ownerID int64
		err := rows.Scan(&id, &name, &description, &ownerID, &visibility, &ownerName, &createdAt, &updatedAt)
		if err != nil {
			s.logger.Error("Failed to scan playbook row", "error", err)
			continue
		}
		playbooks = append(playbooks, gin.H{
			"id":          id,
			"name":        name,
			"description": description,
			"visibility":  visibility,
			"owner_id":    ownerID,
			"owner_name":  ownerName,
			"created_at":  createdAt,
			"updated_at":  updatedAt,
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
func (s *Server) CreatePlaybook(c *gin.Context) {
	var req struct {
		Name        string   `json:"name" binding:"required"`
		Description string   `json:"description"`
		Content     string   `json:"content" binding:"required"`
		Visibility  string   `json:"visibility"`
		SharedUsers []string `json:"shared_users"`
		SharedRoles []string `json:"shared_roles"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	roleVal, _ := c.Get("currentRole")
	role, _ := roleVal.(string)
	visibility := strings.TrimSpace(strings.ToLower(req.Visibility))
	if visibility == "" {
		visibility = "private"
	}
	if visibility != "private" && visibility != "shared" && visibility != "global" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "visibility must be one of private, shared, or global"})
		return
	}
	if visibility != "private" && !models.RoleHasPermission(models.Role(role), models.PermPlaybookSetVisibility) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot change playbook visibility"})
		return
	}
	if visibility == "shared" && len(req.SharedUsers) == 0 && len(req.SharedRoles) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "shared playbook must include at least one user or role"})
		return
	}

	// Validate YAML content (syntax, schema, macros, and static module checks)
	pb, err := s.parsePlaybookForWeb([]byte(req.Content))
	if err != nil {
		c.JSON(http.StatusBadRequest, s.handleDiagnosticError(err))
		return
	}
	if !s.validatePlaybookTemplateRefs(c, pb, req.Content) {
		return
	}

	// Load database hosts into inventory and validate targets
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to load database hosts into inventory", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load database hosts"})
		return
	}

	// Validate targets exist in inventory
	resolver := executor.NewTargetResolver(s.inventoryManager, s.logger, s.config.Get().DisallowLocal)
	_, err = resolver.Resolve(pb)
	if err != nil {
		s.logger.Error("Failed to resolve playbook targets", "error", err)
		c.JSON(http.StatusBadRequest, s.handleDiagnosticError(err))
		return
	}

	ownerID := s.getCurrentUserID(c)

	// Check if playbook with same name already exists (idempotency)
	var existingID int64
	var existingContent, existingDescription, existingVisibility string
	var existingOwnerID int64
	err = s.db.QueryRow("SELECT id, content, description, owner_id, visibility FROM playbooks WHERE name = ?", req.Name).Scan(&existingID, &existingContent, &existingDescription, &existingOwnerID, &existingVisibility)
	if err == nil {
		if !s.canUpdatePlaybook(c, existingOwnerID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot modify another user's playbook"})
			return
		}

		if existingContent != req.Content || existingVisibility != visibility || existingDescription != req.Description {
			_, err := s.db.Exec("UPDATE playbooks SET description = ?, content = ?, visibility = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
				req.Description, req.Content, visibility, existingID)
			if err != nil {
				s.logger.Error("Failed to update playbook", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update playbook"})
				return
			}
			if err := s.savePlaybookShares(existingID, req.SharedUsers, req.SharedRoles, visibility); err != nil {
				s.logger.Error("Failed to save playbook share settings", "error", err)
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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
	result, err := s.db.Exec("INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES (?, ?, ?, ?, ?)",
		req.Name, req.Description, req.Content, ownerID, visibility)
	if err != nil {
		s.logger.Error("Failed to create playbook", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create playbook"})
		return
	}

	id, _ := result.LastInsertId()
	if err := s.savePlaybookShares(id, req.SharedUsers, req.SharedRoles, visibility); err != nil {
		s.logger.Error("Failed to save playbook share settings", "error", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	s.logger.Info("Playbook created successfully", "name", req.Name, "id", id, "visibility", visibility, "owner_id", ownerID)
	c.JSON(http.StatusCreated, gin.H{"id": id})
}

// ImportPlaybook imports a playbook from an uploaded YAML file
func (s *Server) ImportPlaybook(c *gin.Context) {
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No file uploaded or invalid form field. Use 'file' as the form field name."})
		return
	}
	defer file.Close()

	// Validate file extension
	ext := strings.ToLower(filepath.Ext(header.Filename))
	if ext != ".yaml" && ext != ".yml" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Only .yaml or .yml files are supported"})
		return
	}

	// Read file content with a size limit (1MB)
	const maxSize = 1 << 20
	if header.Size > maxSize {
		c.JSON(http.StatusBadRequest, gin.H{"error": "File too large. Maximum size is 1MB."})
		return
	}

	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		s.logger.Error("Failed to read uploaded file", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read uploaded file"})
		return
	}
	if len(data) > maxSize {
		c.JSON(http.StatusBadRequest, gin.H{"error": "File too large. Maximum size is 1MB."})
		return
	}

	content := string(data)

	// Validate YAML content by parsing it as a playbook
	pb, err := s.parsePlaybookForWeb(data)
	if err != nil {
		c.JSON(http.StatusBadRequest, s.handleDiagnosticError(err))
		return
	}
	if !s.validatePlaybookTemplateRefs(c, pb, content) {
		return
	}

	// Load database hosts into inventory and validate targets
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to load database hosts into inventory", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load database hosts"})
		return
	}

	// Validate targets exist in inventory
	resolver := executor.NewTargetResolver(s.inventoryManager, s.logger, s.config.Get().DisallowLocal)
	_, err = resolver.Resolve(pb)
	if err != nil {
		s.logger.Error("Failed to resolve playbook targets", "error", err)
		c.JSON(http.StatusBadRequest, s.handleDiagnosticError(err))
		return
	}

	// Extract name and description from the playbook metadata
	name := pb.Metadata.Name
	description := pb.Metadata.Description

	ownerID := s.getCurrentUserID(c)

	// Check if playbook with same name already exists (idempotency)
	var existingID int64
	var existingContent string
	var existingOwnerID int64
	err = s.db.QueryRow("SELECT id, content, owner_id FROM playbooks WHERE name = ?", name).Scan(&existingID, &existingContent, &existingOwnerID)
	if err == nil {
		if !s.canUpdatePlaybook(c, existingOwnerID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot modify another user's playbook"})
			return
		}

		// Playbook exists - update if content differs
		if existingContent != content {
			_, err := s.db.Exec("UPDATE playbooks SET description = ?, content = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
				description, content, existingID)
			if err != nil {
				s.logger.Error("Failed to update playbook", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update playbook"})
				return
			}
			s.logger.Info("Playbook updated via YAML import", "name", name, "id", existingID, "file", header.Filename)
			c.JSON(http.StatusOK, gin.H{"id": existingID, "name": name, "message": "Playbook updated from YAML import"})
		} else {
			s.logger.Info("Playbook already exists with same content (YAML import)", "name", name, "id", existingID)
			c.JSON(http.StatusOK, gin.H{"id": existingID, "name": name, "message": "Playbook already exists with identical content"})
		}
		return
	}

	// Playbook doesn't exist, create new one
	result, err := s.db.Exec("INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES (?, ?, ?, ?, ?)",
		name, description, content, ownerID, "private")
	if err != nil {
		s.logger.Error("Failed to create playbook from YAML import", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create playbook"})
		return
	}

	id, _ := result.LastInsertId()
	s.logger.Info("Playbook imported from YAML file", "name", name, "id", id, "file", header.Filename)
	c.JSON(http.StatusCreated, gin.H{"id": id, "name": name, "message": "Playbook imported successfully"})
}

// ImportInventory imports hosts from an uploaded YAML inventory file into the database
func (s *Server) ImportInventory(c *gin.Context) {
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No file uploaded or invalid form field. Use 'file' as the form field name."})
		return
	}
	defer file.Close()

	// Validate file extension
	ext := strings.ToLower(filepath.Ext(header.Filename))
	if ext != ".yaml" && ext != ".yml" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Only .yaml or .yml files are supported"})
		return
	}

	// Read file content with a size limit (1MB)
	const maxSize = 1 << 20
	if header.Size > maxSize {
		c.JSON(http.StatusBadRequest, gin.H{"error": "File too large. Maximum size is 1MB."})
		return
	}

	data, err := io.ReadAll(file)
	if err != nil {
		s.logger.Error("Failed to read uploaded inventory file", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read uploaded file"})
		return
	}

	configs, err := inventory.ParseInventoryConfigs(data, "web-upload")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to parse YAML: " + err.Error()})
		return
	}

	for _, config := range configs {
		if config.Metadata.Name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Inventory metadata.name is required"})
			return
		}
		for _, h := range config.Hosts {
			if strings.TrimSpace(h.SecretsFile) != "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Host '%s' specifies secrets_file, which is not permitted in web-uploaded inventories", h.ID)})
				return
			}
		}
		for gName, g := range config.Groups {
			if strings.TrimSpace(g.SecretsFile) != "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Group '%s' specifies secrets_file, which is not permitted in web-uploaded inventories", gName)})
				return
			}
		}
	}

	if len(configs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No Inventory documents found in the YAML file"})
		return
	}

	imported := 0
	updated := 0
	skipped := 0
	credsCleared := []string{}

	for _, config := range configs {
		for _, host := range config.Hosts {
			// Default port
			port := host.Port
			if port == 0 {
				port = 22
			}

			groupsStr := strings.Join(host.Groups, ",")

			// Serialize metadata and tags to JSON
			metadataJSON := "{}"
			if len(host.Metadata) > 0 {
				if b, err := json.Marshal(host.Metadata); err == nil {
					metadataJSON = string(b)
				}
			}

			tagsJSON := "{}"
			if len(host.Tags) > 0 {
				if b, err := json.Marshal(host.Tags); err == nil {
					tagsJSON = string(b)
				}
			}

			// Serialize ssh_jump to JSON
			sshJumpJSON := "[]"
			if len(host.SSHJump) > 0 {
				if b, err := json.Marshal(host.SSHJump); err == nil {
					sshJumpJSON = string(b)
				}
			}

			// Use address from host, default to host ID if empty
			address := host.Address
			if address == "" {
				address = host.ID
			}

			storedCreds, err := s.getStoredHostCredentials(host.ID)
			if err != nil {
				s.logger.Error("Failed to load existing host credentials during inventory import", "host_id", host.ID, "error", err)
				skipped++
				continue
			}

			target := hostTarget{ID: host.ID, Address: address, Port: port, ConnectorType: host.ConnectorType, SSHJump: sshJumpJSON}
			creds, err := resolveCredentialWriteValues(s.logger, s.config.Get().CredentialSecret, host.Password, host.SudoPassword, storedCreds, target)
			if err != nil {
				s.logger.Error("Failed to process host credentials during inventory import", "host_id", host.ID, "error", err)
				skipped++
				continue
			}
			storedJump := ""
			if storedCreds != nil {
				storedJump = storedCreds.Target.SSHJump
			}
			if sshJumpJSON, err = sealJumpHosts(s.config.Get().CredentialSecret, sshJumpJSON, storedJump); err != nil {
				s.logger.Error("Failed to process jump host credentials during inventory import", "host_id", host.ID, "error", err)
				skipped++
				continue
			}

			if storedCreds != nil {
				// Host exists — update it
				_, err := s.db.Exec(`UPDATE hosts SET address = ?, port = ?, user = ?, ssh_password_enc = ?, sudo_password_enc = ?, key_file = ?, auth_method = ?, groups = ?, metadata = ?, tags = ?, connector_type = ?, ssh_jump = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
					address, port, host.User, creds.Password, creds.SudoPassword, host.KeyFile, host.AuthMethod, groupsStr, metadataJSON, tagsJSON, host.ConnectorType, sshJumpJSON, host.ID)
				if err != nil {
					s.logger.Error("Failed to update host during inventory import", "host_id", host.ID, "error", err)
					skipped++
					continue
				}
				updated++
				if creds.Cleared {
					credsCleared = append(credsCleared, host.ID)
				}
			} else {
				// Insert new host
				_, err = s.db.Exec(`INSERT INTO hosts (id, address, port, user, ssh_password_enc, sudo_password_enc, key_file, auth_method, groups, metadata, tags, connector_type, ssh_jump)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					host.ID, address, port, host.User, creds.Password, creds.SudoPassword, host.KeyFile, host.AuthMethod, groupsStr, metadataJSON, tagsJSON, host.ConnectorType, sshJumpJSON)
				if err != nil {
					s.logger.Error("Failed to insert host during inventory import", "host_id", host.ID, "error", err)
					skipped++
					continue
				}
				imported++
			}
		}

		for groupName, groupConfig := range config.Groups {
			selectorJSON := "[]"
			if len(groupConfig.Selector) > 0 {
				if b, err := json.Marshal(groupConfig.Selector); err == nil {
					selectorJSON = string(b)
				}
			}

			varsJSON := "{}"
			if len(groupConfig.Vars) > 0 {
				if b, err := json.Marshal(groupConfig.Vars); err == nil {
					varsJSON = string(b)
				}
			}

			// Check if group exists
			var groupID int
			err := s.db.QueryRow(`SELECT id FROM inventory_groups WHERE name = ?`, groupName).Scan(&groupID)
			if err == sql.ErrNoRows {
				// Insert new group
				_, err = s.db.Exec(`INSERT INTO inventory_groups (name, selector, vars) VALUES (?, ?, ?)`, groupName, selectorJSON, varsJSON)
				if err != nil {
					s.logger.Error("Failed to insert inventory group during import", "group", groupName, "error", err)
				}
			} else if err != nil {
				s.logger.Error("Failed to query inventory group during import", "group", groupName, "error", err)
			} else {
				// Update existing group
				_, err = s.db.Exec(`UPDATE inventory_groups SET selector = ?, vars = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, selectorJSON, varsJSON, groupID)
				if err != nil {
					s.logger.Error("Failed to update inventory group during import", "group", groupName, "error", err)
				}
			}
		}
	}

	// Reload database hosts into the inventory manager
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to reload database hosts after inventory import", "error", err)
	}

	s.logger.Info("Inventory imported from YAML file", "file", header.Filename, "imported", imported, "updated", updated, "skipped", skipped)
	resp := gin.H{
		"message":             fmt.Sprintf("Inventory import complete: %d imported, %d updated, %d skipped", imported, updated, skipped),
		"imported":            imported,
		"updated":             updated,
		"skipped":             skipped,
		"credentials_cleared": credsCleared,
	}
	if len(credsCleared) > 0 {
		resp["warnings"] = []string{credentialsClearedWarning + " Affected hosts: " + strings.Join(credsCleared, ", ")}
	}
	c.JSON(http.StatusOK, resp)
}

// ExportInventory exports the database-managed inventory (hosts and groups) as
// a downloadable anthesis/v1 YAML document. All host, sudo, and jump-host
// passwords are excluded by construction.
func (s *Server) ExportInventory(c *gin.Context) {
	type exportHop struct {
		Host       string `yaml:"host"`
		Port       int    `yaml:"port,omitempty"`
		User       string `yaml:"user,omitempty"`
		AuthMethod string `yaml:"auth_method,omitempty"`
		KeyFile    string `yaml:"key_file,omitempty"`
	}
	type exportHost struct {
		ID            string            `yaml:"hostname"`
		Address       string            `yaml:"address,omitempty"`
		Port          int               `yaml:"port,omitempty"`
		User          string            `yaml:"user,omitempty"`
		KeyFile       string            `yaml:"key_file,omitempty"`
		AuthMethod    string            `yaml:"auth_method,omitempty"`
		ConnectorType string            `yaml:"connector_type,omitempty"`
		SSHJump       []exportHop       `yaml:"ssh_jump,omitempty"`
		Groups        []string          `yaml:"groups,omitempty"`
		Metadata      map[string]string `yaml:"metadata,omitempty"`
		Tags          map[string]string `yaml:"tags,omitempty"`
	}
	type exportGroup struct {
		Selector []string       `yaml:"selector,omitempty"`
		Vars     map[string]any `yaml:"vars,omitempty"`
	}
	type exportInventory struct {
		APIVersion string                 `yaml:"apiVersion"`
		Kind       string                 `yaml:"kind"`
		Metadata   inventory.Metadata     `yaml:"metadata"`
		Groups     map[string]exportGroup `yaml:"groups,omitempty"`
		Hosts      []exportHost           `yaml:"hosts,omitempty"`
	}

	hostRows, err := s.db.Query(`
		SELECT id, address, port, COALESCE(user, ''), COALESCE(key_file, ''),
		       COALESCE(auth_method, ''), COALESCE(groups, ''), COALESCE(metadata, ''),
		       COALESCE(tags, ''), COALESCE(connector_type, ''), COALESCE(ssh_jump, '')
		FROM hosts
		ORDER BY id ASC`)
	if err != nil {
		s.logger.Error("Failed to query hosts for export", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to export inventory"})
		return
	}

	var hosts []exportHost
	for hostRows.Next() {
		var (
			id, address, user, keyFile, authMethod, groupsStr string
			metadataStr, tagsStr, connectorType, sshJumpStr   string
			port                                              int
		)
		if err := hostRows.Scan(&id, &address, &port, &user, &keyFile, &authMethod, &groupsStr, &metadataStr, &tagsStr, &connectorType, &sshJumpStr); err != nil {
			hostRows.Close()
			s.logger.Error("Failed to scan host for export", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to export inventory"})
			return
		}

		eh := exportHost{
			ID:            id,
			Address:       address,
			Port:          port,
			User:          user,
			KeyFile:       keyFile,
			AuthMethod:    authMethod,
			ConnectorType: connectorType,
		}

		if groupsStr != "" {
			for _, g := range strings.Split(groupsStr, ",") {
				if g = strings.TrimSpace(g); g != "" {
					eh.Groups = append(eh.Groups, g)
				}
			}
		}

		if metadataStr != "" {
			var meta map[string]string
			if err := json.Unmarshal([]byte(metadataStr), &meta); err == nil {
				for k := range meta {
					if strings.HasPrefix(k, "_") {
						delete(meta, k)
					}
				}
				if len(meta) > 0 {
					eh.Metadata = meta
				}
			}
		}

		if tagsStr != "" {
			var tags map[string]string
			if err := json.Unmarshal([]byte(tagsStr), &tags); err == nil && len(tags) > 0 {
				eh.Tags = tags
			}
		}

		if sshJumpStr != "" {
			var hops []inventory.SSHHop
			if err := json.Unmarshal([]byte(sshJumpStr), &hops); err == nil && len(hops) > 0 {
				eh.SSHJump = make([]exportHop, 0, len(hops))
				for _, hop := range hops {
					eh.SSHJump = append(eh.SSHJump, exportHop{
						Host:       hop.Host,
						Port:       hop.Port,
						User:       hop.User,
						AuthMethod: hop.AuthMethod,
						KeyFile:    hop.KeyFile,
					})
				}
			}
		}

		hosts = append(hosts, eh)
	}
	if err := hostRows.Err(); err != nil {
		hostRows.Close()
		s.logger.Error("Failed to iterate hosts for export", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to export inventory"})
		return
	}
	// Close hostRows before querying inventory_groups (single-connection SQLite pool).
	hostRows.Close()

	groupRows, err := s.db.Query(`
		SELECT name, COALESCE(selector, ''), COALESCE(vars, '')
		FROM inventory_groups
		ORDER BY name ASC`)
	if err != nil {
		s.logger.Error("Failed to query inventory groups for export", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to export inventory"})
		return
	}

	groups := make(map[string]exportGroup)
	for groupRows.Next() {
		var name, selectorStr, varsStr string
		if err := groupRows.Scan(&name, &selectorStr, &varsStr); err != nil {
			groupRows.Close()
			s.logger.Error("Failed to scan inventory group for export", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to export inventory"})
			return
		}
		eg := exportGroup{}
		if selectorStr != "" {
			var sel []string
			if err := json.Unmarshal([]byte(selectorStr), &sel); err == nil && len(sel) > 0 {
				eg.Selector = sel
			}
		}
		if varsStr != "" {
			var vars map[string]any
			if err := json.Unmarshal([]byte(varsStr), &vars); err == nil && len(vars) > 0 {
				eg.Vars = vars
			}
		}
		groups[name] = eg
	}
	if err := groupRows.Err(); err != nil {
		groupRows.Close()
		s.logger.Error("Failed to iterate inventory groups for export", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to export inventory"})
		return
	}
	groupRows.Close()

	doc := exportInventory{
		APIVersion: "anthesis/v1",
		Kind:       "Inventory",
		Metadata: inventory.Metadata{
			Name:        "inventory-backup",
			Description: "Backup of Anthesis inventory hosts and groups (passwords excluded)",
			Version:     "1.0.0",
		},
		Hosts: hosts,
	}
	if len(groups) > 0 {
		doc.Groups = groups
	}

	rawYAML, err := yaml.Marshal(doc)
	if err != nil {
		s.logger.Error("Failed to marshal inventory YAML", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate inventory YAML"})
		return
	}

	now := time.Now().UTC()
	header := fmt.Sprintf("# Anthesis Inventory Backup — hosts and groups only (passwords excluded)\n# Generated: %s\n", now.Format(time.RFC3339))
	payload := append([]byte(header), rawYAML...)

	filename := fmt.Sprintf("anthesis-inventory-%s.yaml", now.Format("2006-01-02"))
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, "application/x-yaml; charset=utf-8", payload)
}

// getPlaybook retrieves a single playbook
func (s *Server) GetPlaybook(c *gin.Context) {
	id := c.Param("id")

	var name, description, content, visibility, ownerName, createdAt, updatedAt string
	var ownerID int64
	err := s.db.QueryRow(`
		SELECT p.name, p.description, p.content, p.owner_id, p.visibility, COALESCE(u.username, ''), p.created_at, p.updated_at
		FROM playbooks p
		LEFT JOIN users u ON p.owner_id = u.id
		WHERE p.id = ?
	`, id).Scan(&name, &description, &content, &ownerID, &visibility, &ownerName, &createdAt, &updatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Playbook not found"})
		} else {
			s.logger.Error("Failed to query playbook", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve playbook"})
		}
		return
	}

	playbookID, convErr := strconv.Atoi(id)
	if convErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid playbook ID"})
		return
	}
	if !s.authorizePlaybookAccess(c, playbookID, ownerID, visibility) {
		return
	}

	sharedUsers := []string{}
	sharedRoles := []string{}
	shareRows, err := s.db.Query("SELECT COALESCE(u.username, ''), ps.role FROM playbook_shares ps LEFT JOIN users u ON ps.user_id = u.id WHERE ps.playbook_id = ?", id)
	if err != nil {
		s.logger.Error("Failed to query playbook share targets", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve playbook"})
		return
	}
	defer shareRows.Close()
	for shareRows.Next() {
		var sharedUser, sharedRole string
		if err := shareRows.Scan(&sharedUser, &sharedRole); err != nil {
			s.logger.Error("Failed to scan playbook share row", "error", err)
			continue
		}
		if sharedUser != "" {
			sharedUsers = append(sharedUsers, sharedUser)
		}
		if sharedRole != "" {
			sharedRoles = append(sharedRoles, sharedRole)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"id":           id,
		"name":         name,
		"description":  description,
		"content":      content,
		"visibility":   visibility,
		"owner_id":     ownerID,
		"owner_name":   ownerName,
		"shared_users": sharedUsers,
		"shared_roles": sharedRoles,
		"created_at":   createdAt,
		"updated_at":   updatedAt,
	})
}

// updatePlaybook updates an existing playbook
func (s *Server) UpdatePlaybook(c *gin.Context) {
	idStr := c.Param("id")
	playbookID, convErr := strconv.ParseInt(idStr, 10, 64)
	if convErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid playbook ID"})
		return
	}

	var req struct {
		Name        string   `json:"name" binding:"required"`
		Description string   `json:"description"`
		Content     string   `json:"content" binding:"required"`
		Visibility  string   `json:"visibility"`
		SharedUsers []string `json:"shared_users"`
		SharedRoles []string `json:"shared_roles"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	roleVal, _ := c.Get("currentRole")
	role, _ := roleVal.(string)
	visibility := strings.TrimSpace(strings.ToLower(req.Visibility))
	if visibility != "" && visibility != "private" && visibility != "shared" && visibility != "global" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "visibility must be one of private, shared, or global"})
		return
	}
	if visibility != "" && visibility != "private" && !models.RoleHasPermission(models.Role(role), models.PermPlaybookSetVisibility) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot change playbook visibility"})
		return
	}

	var ownerID int64
	var existingVisibility string
	err := s.db.QueryRow("SELECT owner_id, visibility FROM playbooks WHERE id = ?", playbookID).Scan(&ownerID, &existingVisibility)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Playbook not found"})
			return
		}
		s.logger.Error("Failed to query existing playbook", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update playbook"})
		return
	}

	if !s.canUpdatePlaybook(c, ownerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot modify another user's playbook"})
		return
	}

	if visibility == "" {
		visibility = existingVisibility
	}
	if visibility == "shared" && len(req.SharedUsers) == 0 && len(req.SharedRoles) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "shared playbook must include at least one user or role"})
		return
	}

	// Validate YAML content (syntax, schema, macros, and static module checks)
	pb, err := s.parsePlaybookForWeb([]byte(req.Content))
	if err != nil {
		c.JSON(http.StatusBadRequest, s.handleDiagnosticError(err))
		return
	}
	if !s.validatePlaybookTemplateRefs(c, pb, req.Content) {
		return
	}

	// Load database hosts into inventory and validate targets
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to load database hosts into inventory", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load database hosts"})
		return
	}

	// Validate targets exist in inventory
	resolver := executor.NewTargetResolver(s.inventoryManager, s.logger, s.config.Get().DisallowLocal)
	_, err = resolver.Resolve(pb)
	if err != nil {
		s.logger.Error("Failed to resolve playbook targets", "error", err)
		c.JSON(http.StatusBadRequest, s.handleDiagnosticError(err))
		return
	}

	_, err = s.db.Exec("UPDATE playbooks SET name = ?, description = ?, content = ?, visibility = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		req.Name, req.Description, req.Content, visibility, playbookID)
	if err != nil {
		s.logger.Error("Failed to update playbook", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update playbook"})
		return
	}
	if err := s.savePlaybookShares(playbookID, req.SharedUsers, req.SharedRoles, visibility); err != nil {
		s.logger.Error("Failed to save playbook share settings", "error", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Playbook updated successfully"})
}

// deletePlaybook deletes a playbook
func (s *Server) DeletePlaybook(c *gin.Context) {
	id := c.Param("id")

	playbookID, convErr := strconv.Atoi(id)
	if convErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid playbook ID"})
		return
	}

	var ownerID int64
	err := s.db.QueryRow("SELECT owner_id FROM playbooks WHERE id = ?", playbookID).Scan(&ownerID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Playbook not found"})
			return
		}
		s.logger.Error("Failed to query playbook owner", "playbook_id", playbookID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete playbook"})
		return
	}

	if !s.canDeletePlaybook(c, ownerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot delete another user's playbook"})
		return
	}

	// Remove scheduled jobs through the scheduler so in-memory jobs are unscheduled too.
	jobRows, err := s.db.Query("SELECT id FROM scheduled_jobs WHERE playbook_id = ?", playbookID)
	if err != nil {
		s.logger.Error("Failed to query scheduled jobs for playbook deletion", "playbook_id", playbookID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete playbook"})
		return
	}

	var jobIDs []int
	for jobRows.Next() {
		var jobID int
		if scanErr := jobRows.Scan(&jobID); scanErr != nil {
			jobRows.Close()
			s.logger.Error("Failed to scan scheduled job for playbook deletion", "playbook_id", playbookID, "error", scanErr)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete playbook"})
			return
		}
		jobIDs = append(jobIDs, jobID)
	}
	if rowErr := jobRows.Err(); rowErr != nil {
		jobRows.Close()
		s.logger.Error("Failed to iterate scheduled jobs for playbook deletion", "playbook_id", playbookID, "error", rowErr)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete playbook"})
		return
	}
	jobRows.Close()

	for _, jobID := range jobIDs {
		if err := s.scheduler.DeleteScheduledJob(jobID); err != nil {
			s.logger.Error("Failed to delete scheduled job while deleting playbook", "playbook_id", playbookID, "job_id", jobID, "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete playbook"})
			return
		}
	}

	// Remove execution history that references the playbook.
	_, err = s.db.Exec("DELETE FROM executions WHERE playbook_id = ?", playbookID)
	if err != nil {
		s.logger.Error("Failed to delete playbook executions", "playbook_id", playbookID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete playbook"})
		return
	}

	result, err := s.db.Exec("DELETE FROM playbooks WHERE id = ?", playbookID)
	if err != nil {
		s.logger.Error("Failed to delete playbook", "playbook_id", playbookID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete playbook"})
		return
	}

	if rows, _ := result.RowsAffected(); rows == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Playbook not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Playbook deleted successfully"})
}

// parseRangeDef parses a range definition string like "prefix-[start..end]" or "prefix-[start..end:step]"
// It preserves explicit zero padding when the stored range string includes it.
func parseRangeDef(s string) (prefix string, start, end, step, padLen int, err error) {
	startIdx := strings.Index(s, "[")
	endIdx := strings.Index(s, "]")
	if startIdx == -1 || endIdx == -1 {
		return "", 0, 0, 0, 0, fmt.Errorf("invalid range format")
	}
	prefix = s[:startIdx]
	rangePart := s[startIdx+1 : endIdx]
	parts := strings.Split(rangePart, "..")
	if len(parts) != 2 {
		return "", 0, 0, 0, 0, fmt.Errorf("invalid range numbers")
	}
	startStr := strings.TrimSpace(parts[0])
	endPart := strings.TrimSpace(parts[1])
	step = 1
	endStr := endPart
	if strings.Contains(endPart, ":") {
		endParts := strings.SplitN(endPart, ":", 2)
		endStr = strings.TrimSpace(endParts[0])
		stepStr := strings.TrimSpace(endParts[1])
		if stepStr == "" {
			return "", 0, 0, 0, 0, fmt.Errorf("invalid range format, missing step value")
		}
		step, err = strconv.Atoi(stepStr)
		if err != nil || step <= 0 {
			return "", 0, 0, 0, 0, fmt.Errorf("invalid step value: %s", stepStr)
		}
	}
	start, err = strconv.Atoi(startStr)
	if err != nil {
		return "", 0, 0, 0, 0, err
	}
	end, err = strconv.Atoi(endStr)
	if err != nil {
		return "", 0, 0, 0, 0, err
	}
	if hasLeadingZero(startStr) || hasLeadingZero(endStr) {
		padLen = max(len(startStr), len(endStr))
	}
	return prefix, start, end, step, padLen, nil
}

func formatRangeDef(prefix string, start, end, step, padLen int) string {
	if padLen > 0 {
		if step > 1 {
			return fmt.Sprintf("%s[%0*d..%0*d:%d]", prefix, padLen, start, padLen, end, step)
		}
		return fmt.Sprintf("%s[%0*d..%0*d]", prefix, padLen, start, padLen, end)
	}
	if step > 1 {
		return fmt.Sprintf("%s[%d..%d:%d]", prefix, start, end, step)
	}
	return fmt.Sprintf("%s[%d..%d]", prefix, start, end)
}

func formatRangeHostID(prefix string, index, padLen int) string {
	if padLen > 0 {
		return fmt.Sprintf("%s%0*d", prefix, padLen, index)
	}
	return fmt.Sprintf("%s%d", prefix, index)
}

func hasLeadingZero(value string) bool {
	return len(value) > 1 && value[0] == '0'
}

// groupHostsIntoRanges groups hosts using metadata or heuristic detection
func (s *Server) groupHostsIntoRanges(hosts []*inventory.Host) []gin.H {
	if len(hosts) == 0 {
		return []gin.H{}
	}

	var result []gin.H

	// Separate hosts into those with range definitions and those without
	rangeGroups := make(map[string][]*inventory.Host)
	var singles []*inventory.Host

	for _, h := range hosts {
		if def, ok := h.Metadata["_range_def"]; ok && def != "" {
			rangeGroups[def] = append(rangeGroups[def], h)
		} else {
			singles = append(singles, h)
		}
	}

	// Process explicit ranges
	for def, groupHosts := range rangeGroups {
		prefix, start, end, step, padLen, err := parseRangeDef(def)
		if err != nil {
			// Fallback if parsing fails (shouldn't happen if created by us)
			for _, h := range groupHosts {
				singles = append(singles, h)
			}
			continue
		}

		// Use the first host as a representative for shared properties
		rep := groupHosts[0]

		// Check if addresses follow a pattern
		addressPattern := s.detectAddressPattern(groupHosts)

		// Build clean metadata (exclude internal keys)
		cleanMeta := make(map[string]string)
		for k, v := range rep.Metadata {
			if !strings.HasPrefix(k, "_") {
				cleanMeta[k] = v
			}
		}
		metadataBytes, _ := json.Marshal(cleanMeta)
		tagsBytes, _ := json.Marshal(rep.Tags)

		source := "yaml"
		if rep.Metadata != nil {
			if srcVal, ok := rep.Metadata["_source"]; ok {
				source = srcVal
			}
		}

		// Determine overall status for the range
		status := s.getRangeStatus(groupHosts)

		sshJumpJSON, jumpErr := redactJumpHosts(rep.SSHJump)
		if jumpErr != nil {
			s.logger.Error("Failed to redact jump hosts", "error", jumpErr)
		}

		result = append(result, gin.H{
			"type":           "range",
			"id":             formatRangeDef(prefix, start, end, step, padLen),
			"prefix":         prefix,
			"start":          start,
			"end":            end,
			"step":           step,
			"padding":        padLen,
			"count":          len(groupHosts),
			"address":        addressPattern,
			"port":           rep.Port,
			"user":           rep.User,
			"key_file":       rep.KeyFile,
			"auth_method":    rep.AuthMethod,
			"has_password":   rep.Password != "",
			"groups":         strings.Join(rep.Groups, ","),
			"connector_type": rep.ConnectorType,
			"ssh_jump":       sshJumpJSON,
			"metadata":       string(metadataBytes),
			"tags":           string(tagsBytes),
			"source":         source,
			"status":         status,
		})
	}

	// Process singles - try to heuristically group remaining ones to handle legacy cases
	if len(singles) > 0 {
		// Sort singles by ID
		sort.Slice(singles, func(i, j int) bool {
			return singles[i].ID < singles[j].ID
		})

		i := 0
		for i < len(singles) {
			host := singles[i]
			// Try to find a range
			prefix, start, end, padLen, ok := findRange(singles, i)
			if ok && end-start >= 2 { // Only group if at least 3 hosts
				// Use the first host in the range as representative
				rep := singles[i]
				cleanMeta := make(map[string]string)
				for k, v := range rep.Metadata {
					if !strings.HasPrefix(k, "_") {
						cleanMeta[k] = v
					}
				}
				hMetaBytes, _ := json.Marshal(cleanMeta)
				hTagsBytes, _ := json.Marshal(rep.Tags)
				hSource := "yaml"
				if rep.Metadata != nil {
					if srcVal, ok := rep.Metadata["_source"]; ok {
						hSource = srcVal
					}
				}
				// Collect the range subgroup for status and address pattern
				rangeSubgroup := singles[i : i+end-start+1]
				hStatus := s.getRangeStatus(rangeSubgroup)
				hAddressPattern := s.detectAddressPattern(rangeSubgroup)

				hSSHJump, jumpErr := redactJumpHosts(rep.SSHJump)
				if jumpErr != nil {
					s.logger.Error("Failed to redact jump hosts", "error", jumpErr)
				}

				result = append(result, gin.H{
					"type":           "range",
					"id":             formatRangeDef(prefix, start, end, 1, padLen),
					"prefix":         prefix,
					"start":          start,
					"end":            end,
					"count":          end - start + 1,
					"address":        hAddressPattern,
					"port":           rep.Port,
					"user":           rep.User,
					"key_file":       rep.KeyFile,
					"auth_method":    rep.AuthMethod,
					"has_password":   rep.Password != "",
					"groups":         strings.Join(rep.Groups, ","),
					"connector_type": rep.ConnectorType,
					"ssh_jump":       hSSHJump,
					"metadata":       string(hMetaBytes),
					"tags":           string(hTagsBytes),
					"source":         hSource,
					"status":         hStatus,
				})
				i += end - start + 1
			} else {
				// Single host
				metadataBytes, _ := json.Marshal(host.Metadata)
				metadataStr := string(metadataBytes)
				tagsBytes, _ := json.Marshal(host.Tags)
				tagsStr := string(tagsBytes)

				// Determine source based on host metadata
				source := "yaml"
				if host.Metadata != nil {
					if srcVal, ok := host.Metadata["_source"]; ok {
						source = srcVal
					}
				}

				// Get actual status from in-memory cache or database
				status := s.getHostStatus(host.ID)

				sshJumpJSON, jumpErr := redactJumpHosts(host.SSHJump)
				if jumpErr != nil {
					s.logger.Error("Failed to redact jump hosts", "error", jumpErr)
				}

				result = append(result, gin.H{
					"type":           "host",
					"id":             host.ID,
					"address":        host.Address,
					"port":           host.Port,
					"user":           host.User,
					"key_file":       host.KeyFile,
					"auth_method":    host.AuthMethod,
					"has_password":   host.Password != "",
					"groups":         strings.Join(host.Groups, ","),
					"metadata":       metadataStr,
					"tags":           tagsStr,
					"connector_type": host.ConnectorType,
					"ssh_jump":       sshJumpJSON,
					"status":         status,
					"source":         source,
				})
				i++
			}
		}
	}

	// Sort final result by ID
	sort.Slice(result, func(i, j int) bool {
		id1, _ := result[i]["id"].(string)
		id2, _ := result[j]["id"].(string)
		return id1 < id2
	})

	return result
}

// findRange finds if hosts starting from index i form a consecutive range
func findRange(hosts []*inventory.Host, startIdx int) (prefix string, start, end, padLen int, ok bool) {
	if startIdx >= len(hosts) {
		return "", 0, 0, 0, false
	}
	first := hosts[startIdx].ID
	// Find common prefix and number
	// Assume format like "machine-01"
	lastDash := strings.LastIndex(first, "-")
	if lastDash == -1 {
		return "", 0, 0, 0, false
	}
	prefix = first[:lastDash+1]
	numStr := first[lastDash+1:]
	num, err := strconv.Atoi(numStr)
	if err != nil {
		return "", 0, 0, 0, false
	}
	start = num
	end = num
	if hasLeadingZero(numStr) {
		padLen = len(numStr)
	}
	for i := startIdx + 1; i < len(hosts); i++ {
		hid := hosts[i].ID
		if !strings.HasPrefix(hid, prefix) {
			break
		}
		nStr := hid[len(prefix):]
		n, err := strconv.Atoi(nStr)
		if err != nil || n != end+1 {
			break
		}
		end = n
		if padLen > 0 && len(nStr) > padLen {
			padLen = len(nStr)
		}
	}
	if end > start {
		return prefix, start, end, padLen, true
	}
	return "", 0, 0, 0, false
}

// getInventory returns the current inventory
func (s *Server) GetInventory(c *gin.Context) {
	selectorStr := c.Query("selector")
	groupFilter := c.Query("group")
	statusFilter := c.Query("status")
	sourceFilter := c.Query("source")

	var selector *inventory.Selector
	if selectorStr != "" {
		var err error
		selector, err = inventory.ParseSelector(selectorStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid selector: " + err.Error()})
			return
		}
	}

	// Hosts are already loaded in memory by the inventory manager
	// We only reload on write operations (Add/Update/Delete)

	allHosts := s.uniqueInventoryHosts()

	filteredHosts := make([]*inventory.Host, 0, len(allHosts))
	for _, host := range allHosts {
		if selector != nil && !host.MatchesSelector(selector) {
			continue
		}

		if groupFilter != "" {
			if groupFilter == "_ungrouped" {
				if len(host.Groups) > 0 {
					continue
				}
			} else if !slices.Contains(host.Groups, groupFilter) {
				continue
			}
		}

		if sourceFilter != "" {
			hostSource := "yaml"
			if host.Metadata != nil {
				if srcVal, ok := host.Metadata["_source"]; ok {
					hostSource = srcVal
				}
			}
			if hostSource != sourceFilter {
				continue
			}
		}

		filteredHosts = append(filteredHosts, host)
	}

	items := s.groupHostsIntoRanges(filteredHosts)

	// Apply status filter on grouped items (must be done after grouping for ranges)
	if statusFilter != "" {
		var filtered []gin.H
		for _, item := range items {
			itemStatus, _ := item["status"].(string)
			switch statusFilter {
			case "reachable":
				// Exact match or range status like "5/10 reachable" (but NOT "unreachable")
				if itemStatus == "reachable" || strings.HasSuffix(itemStatus, " reachable") {
					filtered = append(filtered, item)
				}
			case "unreachable":
				if itemStatus == "unreachable" {
					filtered = append(filtered, item)
				} else if strings.HasSuffix(itemStatus, " reachable") {
					// Range like "3/10 reachable" — include if some are unreachable
					parts := strings.SplitN(itemStatus, "/", 2)
					if len(parts) == 2 {
						num, _ := strconv.Atoi(parts[0])
						denStr := strings.Fields(parts[1])
						if len(denStr) > 0 {
							den, _ := strconv.Atoi(denStr[0])
							if num < den {
								filtered = append(filtered, item)
							}
						}
					}
				}
			default:
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}

	// Build group summary from all hosts (before filtering, for full picture)
	groupSummary := s.buildGroupSummary()

	c.JSON(http.StatusOK, gin.H{
		"hosts":  items,
		"groups": groupSummary,
	})
}

// buildGroupSummary builds a summary of all groups across inventories
func (s *Server) buildGroupSummary() []gin.H {
	groupCounts := make(map[string]int)
	ungroupedCount := 0

	for _, host := range s.uniqueInventoryHosts() {
		if len(host.Groups) == 0 {
			ungroupedCount++
			continue
		}
		for _, g := range host.Groups {
			groupCounts[g]++
		}
	}

	var groups []gin.H

	// Fetch group metadata from database
	rows, err := s.db.Query("SELECT id, name, selector, vars, created_at, updated_at FROM inventory_groups")
	dbGroups := make(map[string]gin.H)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id int
			var name, selectorJSON, varsJSON, createdAt, updatedAt string
			if err := rows.Scan(&id, &name, &selectorJSON, &varsJSON, &createdAt, &updatedAt); err == nil {
				dbGroups[name] = gin.H{
					"id":         id,
					"selector":   selectorJSON,
					"vars":       varsJSON,
					"created_at": createdAt,
					"updated_at": updatedAt,
					"source":     "database",
				}
			}
		}
	} else {
		s.logger.Error("Failed to fetch inventory groups", "error", err)
	}

	// Make a combined list of names from counts and db
	nameSet := make(map[string]bool)
	for name := range groupCounts {
		nameSet[name] = true
	}
	for name := range dbGroups {
		nameSet[name] = true
	}

	groupNames := make([]string, 0, len(nameSet))
	for name := range nameSet {
		groupNames = append(groupNames, name)
	}
	sort.Strings(groupNames)

	for _, name := range groupNames {
		info := gin.H{
			"name":   name,
			"count":  groupCounts[name],
			"source": "yaml",
		}
		if dbg, ok := dbGroups[name]; ok {
			info["id"] = dbg["id"]
			info["selector"] = dbg["selector"]
			info["vars"] = dbg["vars"]
			info["created_at"] = dbg["created_at"]
			info["updated_at"] = dbg["updated_at"]
			info["source"] = dbg["source"]
		}
		groups = append(groups, info)
	}

	if ungroupedCount > 0 {
		groups = append(groups, gin.H{
			"id":    -1,
			"name":  "_ungrouped",
			"count": ungroupedCount,
		})
	}

	return groups
}

func (s *Server) getStoredHostCredentials(hostID string) (*credentialRecord, error) {
	var creds credentialRecord
	err := s.db.QueryRow(
		"SELECT id, address, port, COALESCE(connector_type, ''), COALESCE(ssh_jump, ''), COALESCE(ssh_password_enc, ''), sudo_password_enc FROM hosts WHERE id = ?",
		hostID,
	).Scan(&creds.Target.ID, &creds.Target.Address, &creds.Target.Port, &creds.Target.ConnectorType, &creds.Target.SSHJump,
		&creds.Password, &creds.SudoPassword)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &creds, nil
}

// addHost adds a new host to the inventory
func (s *Server) AddHost(c *gin.Context) {
	var req struct {
		ID            string `json:"id" binding:"required"`
		Address       string `json:"address" binding:"required"`
		Port          int    `json:"port"`
		User          string `json:"user"`
		Password      string `json:"password"`
		SudoPassword  string `json:"sudo_password"`
		KeyFile       string `json:"key_file"`
		AuthMethod    string `json:"auth_method"`
		Groups        string `json:"groups"`
		Metadata      string `json:"metadata"`
		Tags          string `json:"tags"`
		ConnectorType string `json:"connector_type"`
		SSHJump       string `json:"ssh_jump"`
	}

	if !s.bindJSON(c, &req) {
		return
	}

	if req.Port == 0 {
		req.Port = s.defaultPort(req.ConnectorType)
	}

	// Check if host exists in YAML inventories (before checking database)
	yamlHosts := s.uniqueInventoryHosts()
	for _, host := range yamlHosts {
		if host.ID == req.ID {
			c.JSON(http.StatusConflict, gin.H{
				"error": fmt.Sprintf("Host with ID '%s' already exists in YAML inventory. Please use a different ID or edit the YAML file directly.", req.ID),
			})
			return
		}
	}

	storedCreds, err := s.getStoredHostCredentials(req.ID)
	if err != nil {
		s.logger.Error("Failed to check existing host credentials", "id", req.ID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check existing host"})
		return
	}

	storedJump := ""
	if storedCreds != nil {
		storedJump = storedCreds.Target.SSHJump
	}
	sshJump, err := sealJumpHosts(s.config.Get().CredentialSecret, req.SSHJump, storedJump)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if storedCreds != nil {
		target := hostTarget{ID: req.ID, Address: req.Address, Port: req.Port, ConnectorType: req.ConnectorType, SSHJump: req.SSHJump}
		creds, err := resolveCredentialWriteValues(s.logger, s.config.Get().CredentialSecret, req.Password, req.SudoPassword, storedCreds, target)
		if err != nil {
			s.logger.Error("Failed to process host credentials", "id", req.ID, "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process host credentials"})
			return
		}

		// Host exists, update it (UPSERT pattern for idempotency)
		_, err = s.db.Exec(`UPDATE hosts SET address = ?, port = ?, user = ?, ssh_password_enc = ?, sudo_password_enc = ?, key_file = ?, auth_method = ?, groups = ?, metadata = ?, tags = ?, connector_type = ?, ssh_jump = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			req.Address, req.Port, req.User, creds.Password, creds.SudoPassword, req.KeyFile, req.AuthMethod, req.Groups, req.Metadata, req.Tags, req.ConnectorType, sshJump, req.ID)
		if err != nil {
			s.logger.Error("Failed to update host", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update host"})
			return
		}
		s.logger.Info("Host updated (idempotent operation)", "id", req.ID)

		// Drop the cached connection/resolved address so the new target is used.
		if err := s.executor.CloseConnection(req.ID); err != nil {
			s.logger.Warn("Failed to close cached connection for updated host", "host_id", req.ID, "error", err)
		}
		s.closeDependentJumpConnections(req.ID)

		// Reload inventory from database to reflect changes
		if err := s.loadDatabaseHostsIntoInventory(); err != nil {
			s.logger.Error("Failed to reload database hosts", "error", err)
		}

		resp := gin.H{"message": "Host updated successfully", "id": req.ID}
		if warnings := hostWriteWarnings(req.AuthMethod, creds); len(warnings) > 0 {
			resp["warnings"] = warnings
		}
		c.JSON(http.StatusOK, resp)
		return
	}

	creds, err := resolveCredentialWriteValues(s.logger, s.config.Get().CredentialSecret, req.Password, req.SudoPassword, nil, hostTarget{})
	if err != nil {
		s.logger.Error("Failed to process host credentials", "id", req.ID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process host credentials"})
		return
	}

	// Host doesn't exist, create new one
	_, err = s.db.Exec(`INSERT INTO hosts (id, address, port, user, ssh_password_enc, sudo_password_enc, key_file, auth_method, groups, metadata, tags, connector_type, ssh_jump)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		req.ID, req.Address, req.Port, req.User, creds.Password, creds.SudoPassword, req.KeyFile, req.AuthMethod, req.Groups, req.Metadata, req.Tags, req.ConnectorType, sshJump)
	if err != nil {
		s.logger.Error("Failed to add host", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to add host"})
		return
	}

	// Reload inventory from database to reflect changes
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to reload database hosts", "error", err)
	}

	s.logger.Info("Host added successfully", "id", req.ID)
	resp := gin.H{"message": "Host added successfully", "id": req.ID}
	if warnings := getConfigurationWarnings(req.AuthMethod); len(warnings) > 0 {
		resp["warnings"] = warnings
	}
	c.JSON(http.StatusCreated, resp)
}

// updateHost updates an existing host
func (s *Server) UpdateHost(c *gin.Context) {
	id := c.Param("id")

	var req struct {
		ID            string `json:"id"`
		Address       string `json:"address" binding:"required"`
		Port          int    `json:"port"`
		User          string `json:"user"`
		Password      string `json:"password"`
		SudoPassword  string `json:"sudo_password"`
		KeyFile       string `json:"key_file"`
		AuthMethod    string `json:"auth_method"`
		Groups        string `json:"groups"`
		Metadata      string `json:"metadata"`
		Tags          string `json:"tags"`
		ConnectorType string `json:"connector_type"`
		SSHJump       string `json:"ssh_jump"`
		Status        string `json:"status"`
	}

	if !s.bindJSON(c, &req) {
		return
	}

	if req.Port == 0 {
		req.Port = s.defaultPort(req.ConnectorType)
	}

	// Use the new ID if provided, otherwise keep the old one
	updateID := id
	if req.ID != "" {
		updateID = req.ID
	}

	existing, err := s.getStoredHostCredentials(id)
	if err != nil {
		s.logger.Error("Failed to load host credentials", "host_id", id, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process host credentials"})
		return
	}
	target := hostTarget{ID: updateID, Address: req.Address, Port: req.Port, ConnectorType: req.ConnectorType, SSHJump: req.SSHJump}
	creds, err := resolveCredentialWriteValues(s.logger, s.config.Get().CredentialSecret, req.Password, req.SudoPassword, existing, target)
	if err != nil {
		s.logger.Error("Failed to resolve host credentials", "host_id", id, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process host credentials"})
		return
	}
	storedJump := ""
	if existing != nil {
		storedJump = existing.Target.SSHJump
	}
	sshJump, err := sealJumpHosts(s.config.Get().CredentialSecret, req.SSHJump, storedJump)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	_, err = s.db.Exec(`UPDATE hosts SET id = ?, address = ?, port = ?, user = ?, ssh_password_enc = ?, sudo_password_enc = ?, key_file = ?, auth_method = ?, groups = ?, metadata = ?, tags = ?, connector_type = ?, ssh_jump = ?, status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		updateID, req.Address, req.Port, req.User, creds.Password, creds.SudoPassword, req.KeyFile, req.AuthMethod, req.Groups, req.Metadata, req.Tags, req.ConnectorType, sshJump, req.Status, id)
	if err != nil {
		s.logger.Error("Failed to update host", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update host"})
		return
	}

	// Close any cached connection for the updated host so the new config is used.
	if err := s.executor.CloseConnection(id); err != nil {
		s.logger.Warn("Failed to close cached connection for updated host", "host_id", id, "error", err)
	}
	s.closeDependentJumpConnections(id)
	if updateID != id {
		s.closeDependentJumpConnections(updateID)
	}

	// Reload inventory from database to reflect changes
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to reload database hosts", "error", err)
	}

	resp := gin.H{"message": "Host updated successfully"}
	if warnings := hostWriteWarnings(req.AuthMethod, creds); len(warnings) > 0 {
		resp["warnings"] = warnings
	}
	c.JSON(http.StatusOK, resp)
}

// deleteHost deletes a host from the inventory
func (s *Server) DeleteHost(c *gin.Context) {
	id := c.Param("id")

	_, err := s.db.Exec("DELETE FROM hosts WHERE id = ?", id)
	if err != nil {
		s.logger.Error("Failed to delete host", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete host"})
		return
	}

	if err := s.executor.CloseConnection(id); err != nil {
		s.logger.Warn("Failed to close cached connection for deleted host", "host_id", id, "error", err)
	}
	s.closeDependentJumpConnections(id)

	// Reload inventory from database to reflect changes
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to reload database hosts", "error", err)
	}

	c.JSON(http.StatusOK, gin.H{"message": "Host deleted successfully"})
}

// closeDependentJumpConnections drops pooled connections for hosts that jump
// through hostID so address or credential edits on the bastion take effect.
func (s *Server) closeDependentJumpConnections(hostID string) {
	if s.inventoryManager == nil || hostID == "" {
		return
	}
	for _, h := range s.inventoryManager.GetAllHosts() {
		for _, hop := range h.SSHJump {
			if strings.EqualFold(strings.TrimSpace(hop.Host), hostID) {
				_ = s.executor.CloseConnection(h.ID)
				break
			}
		}
	}
}

// getRangeStatus determines the overall status for a group of hosts in a range
func (s *Server) getRangeStatus(hosts []*inventory.Host) string {
	if len(hosts) == 0 {
		return "unknown"
	}
	reachable := 0
	unreachable := 0
	for _, h := range hosts {
		status := s.getHostStatus(h.ID)
		switch status {
		case "reachable":
			reachable++
		case "unreachable":
			unreachable++
		}
	}
	total := len(hosts)
	if reachable == total {
		return "reachable"
	}
	if unreachable == total {
		return "unreachable"
	}
	if reachable > 0 || unreachable > 0 {
		return fmt.Sprintf("%d/%d reachable", reachable, total)
	}
	return "unknown"
}

// detectAddressPattern tries to detect if hosts in a range have sequential addresses
func (s *Server) detectAddressPattern(hosts []*inventory.Host) string {
	if len(hosts) < 2 {
		return hosts[0].Address
	}

	// For ranges, don't show addresses since they don't have meaningful addresses
	if _, ok := hosts[0].Metadata["_range_def"]; ok {
		return ""
	}

	// Check if all addresses are the same
	firstAddr := hosts[0].Address
	allSame := true
	for _, h := range hosts[1:] {
		if h.Address != firstAddr {
			allSame = false
			break
		}
	}
	if allSame {
		return firstAddr
	}

	// Try to detect sequential pattern (e.g., 192.168.1.101, 192.168.1.102, ...)
	// This is a simple heuristic - look for the last number in the address
	addrParts := make([]string, len(hosts))
	numbers := make([]int, len(hosts))

	for i, h := range hosts {
		addrParts[i] = h.Address
		// Extract last number from address
		parts := strings.Split(h.Address, ".")
		if len(parts) >= 1 {
			lastPart := parts[len(parts)-1]
			if num, err := strconv.Atoi(lastPart); err == nil {
				numbers[i] = num
			} else {
				return hosts[0].Address // Can't detect pattern
			}
		} else {
			return hosts[0].Address
		}
	}

	// Check if numbers are sequential
	if len(numbers) >= 2 {
		startNum := numbers[0]
		sequential := true
		for i, num := range numbers {
			expected := startNum + i
			if num != expected {
				sequential = false
				break
			}
		}
		if sequential {
			// Replace the last number with {num} pattern
			baseAddr := strings.TrimSuffix(hosts[0].Address, fmt.Sprintf("%d", startNum))
			return fmt.Sprintf("%s{num}", baseAddr)
		}
	}

	// Fallback to showing first address
	return hosts[0].Address
}

// AddHostRange creates a new host range in the database
func (s *Server) AddHostRange(c *gin.Context) {
	var req struct {
		Prefix        string `json:"prefix" binding:"required"`
		Start         string `json:"start" binding:"required"`
		End           string `json:"end" binding:"required"`
		Step          int    `json:"step"`
		Port          int    `json:"port"`
		User          string `json:"user"`
		Password      string `json:"password"`
		SudoPassword  string `json:"sudo_password"`
		KeyFile       string `json:"key_file"`
		AuthMethod    string `json:"auth_method"`
		Groups        string `json:"groups"`
		Metadata      string `json:"metadata"`
		Tags          string `json:"tags"`
		ConnectorType string `json:"connector_type"`
		SSHJump       string `json:"ssh_jump"`
	}

	if !s.bindJSON(c, &req) {
		return
	}

	startInt, err := strconv.Atoi(req.Start)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Start must be a valid number"})
		return
	}
	endInt, err := strconv.Atoi(req.End)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "End must be a valid number"})
		return
	}

	if startInt > endInt {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Start must be less than or equal to end"})
		return
	}
	if req.Step == 0 {
		req.Step = 1
	}
	if req.Step < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Step must be a positive integer"})
		return
	}
	count := (endInt-startInt)/req.Step + 1
	if count > 1000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Range too large (maximum 1000 hosts)"})
		return
	}

	// Automatic padding based on start/end values and leading zeros
	startStr := strings.TrimSpace(req.Start)
	endStr := strings.TrimSpace(req.End)
	padLen := 0
	if hasLeadingZero(startStr) || hasLeadingZero(endStr) {
		padLen = max(len(startStr), len(endStr))
	}

	if req.Port == 0 {
		switch strings.ToLower(req.ConnectorType) {
		case "winrm":
			req.Port = 5985
		case "local":
			req.Port = 0
		default:
			req.Port = 22
		}
	}

	// Build the range definition for metadata.
	rangeDef := formatRangeDef(req.Prefix, startInt, endInt, req.Step, padLen)

	metaMap, err := parseJSONMap(req.Metadata)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid metadata JSON: " + err.Error()})
		return
	}
	metaMap["_range_def"] = rangeDef
	metaMap["_source"] = "database"
	metaBytes, _ := json.Marshal(metaMap)
	metadataJSON := string(metaBytes)

	tagMap, err := parseJSONMap(req.Tags)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid tags JSON: " + err.Error()})
		return
	}
	tagsBytes, _ := json.Marshal(tagMap)
	tagsJSON := string(tagsBytes)

	creds, err := resolveCredentialWriteValues(s.logger, s.config.Get().CredentialSecret, req.Password, req.SudoPassword, nil, hostTarget{})
	if err != nil {
		s.logger.Error("Failed to process host range credentials", "range_prefix", req.Prefix, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process host range credentials"})
		return
	}

	sshJump, err := sealJumpHosts(s.config.Get().CredentialSecret, req.SSHJump, "")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	created := 0
	skipped := 0
	for i := startInt; i <= endInt; i += req.Step {
		hostID := formatRangeHostID(req.Prefix, i, padLen)

		// Host ranges don't have addresses - use empty string (will be treated as localhost)
		hostAddress := ""

		// Check if host already exists
		var existingID string
		err := s.db.QueryRow("SELECT id FROM hosts WHERE id = ?", hostID).Scan(&existingID)
		if err == nil {
			skipped++
			continue
		}

		_, err = s.db.Exec(`INSERT INTO hosts (id, address, port, user, ssh_password_enc, sudo_password_enc, key_file, auth_method, groups, metadata, tags, connector_type, ssh_jump)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			hostID, hostAddress, req.Port, req.User, creds.Password, creds.SudoPassword, req.KeyFile, req.AuthMethod, req.Groups, metadataJSON, tagsJSON, req.ConnectorType, sshJump)
		if err != nil {
			s.logger.Error("Failed to create host in range", "host_id", hostID, "error", err)
			continue
		}
		created++
	}

	// Reload inventory
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to reload database hosts", "error", err)
	}

	s.logger.Info("Host range created", "range", rangeDef, "created", created, "skipped", skipped)
	resp := gin.H{
		"message": fmt.Sprintf("Host range created: %d hosts added, %d skipped (already exist)", created, skipped),
		"created": created,
		"skipped": skipped,
	}
	if warnings := getConfigurationWarnings(req.AuthMethod); len(warnings) > 0 {
		resp["warnings"] = warnings
	}
	c.JSON(http.StatusCreated, resp)
}

// UpdateHostRange updates all hosts in a range
func getConfigurationWarnings(authMethod string) []string {
	if strings.EqualFold(authMethod, "password") {
		return []string{"Warning: auth_method \"password\" is less secure and enables the unsafe password mode. Use SSH key/agent or external secrets where possible; passwords are encrypted at rest but decrypted at runtime."}
	}
	return nil
}

// hostWriteWarnings combines auth-method warnings with a notice when stored
// credentials were dropped because the connection target changed.
func hostWriteWarnings(authMethod string, creds credentialWriteValues) []string {
	warnings := getConfigurationWarnings(authMethod)
	if creds.Cleared {
		warnings = append(warnings, credentialsClearedWarning)
	}
	return warnings
}

func (s *Server) UpdateHostRange(c *gin.Context) {
	rangeID := c.Param("id")

	var req struct {
		Prefix        *string `json:"prefix"`
		Start         *string `json:"start"`
		End           *string `json:"end"`
		Step          *int    `json:"step"`
		Port          int     `json:"port"`
		User          string  `json:"user"`
		Password      string  `json:"password"`
		SudoPassword  string  `json:"sudo_password"`
		KeyFile       string  `json:"key_file"`
		AuthMethod    string  `json:"auth_method"`
		Groups        string  `json:"groups"`
		Metadata      string  `json:"metadata"`
		Tags          string  `json:"tags"`
		ConnectorType string  `json:"connector_type"`
		SSHJump       *string `json:"ssh_jump"`
	}

	if !s.bindJSON(c, &req) {
		return
	}

	if req.Port == 0 {
		req.Port = s.defaultPort(req.ConnectorType)
	}

	prefix, start, end, oldStep, oldPadLen, err := parseRangeDef(rangeID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid range ID: " + err.Error()})
		return
	}

	if req.Prefix != nil && *req.Prefix != "" && *req.Prefix != prefix {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Range prefix cannot be changed"})
		return
	}

	newStart := start
	newEnd := end
	newStep := oldStep
	newPadLen := oldPadLen
	if req.Start != nil {
		startInt, err := strconv.Atoi(*req.Start)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Start must be a valid number"})
			return
		}
		newStart = startInt
		startStr := strings.TrimSpace(*req.Start)
		if hasLeadingZero(startStr) {
			newPadLen = max(newPadLen, len(startStr))
		}
	}
	if req.End != nil {
		endInt, err := strconv.Atoi(*req.End)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "End must be a valid number"})
			return
		}
		newEnd = endInt

		endStr := strings.TrimSpace(*req.End)
		if hasLeadingZero(endStr) {
			newPadLen = max(newPadLen, len(endStr))
		}
	}
	if req.Step != nil {
		newStep = *req.Step
	}

	if newStart > newEnd {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Start must be less than or equal to end"})
		return
	}
	if newStep < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Step must be a positive integer"})
		return
	}
	count := (newEnd-newStart)/newStep + 1
	if count > 1000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Range too large (maximum 1000 hosts)"})
		return
	}

	metaMap, err := parseJSONMap(req.Metadata)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid metadata JSON: " + err.Error()})
		return
	}
	rangeDef := formatRangeDef(prefix, newStart, newEnd, newStep, newPadLen)
	metaMap["_range_def"] = rangeDef
	metaMap["_source"] = "database"
	metaBytes, _ := json.Marshal(metaMap)
	metadataJSON := string(metaBytes)

	tagMap, err := parseJSONMap(req.Tags)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid tags JSON: " + err.Error()})
		return
	}
	tagsBytes, _ := json.Marshal(tagMap)
	tagsJSON := string(tagsBytes)

	oldIDs := make(map[string]struct{})
	for i := start; i <= end; i += oldStep {
		oldIDs[formatRangeHostID(prefix, i, oldPadLen)] = struct{}{}
	}

	newIDs := make(map[string]struct{})
	for i := newStart; i <= newEnd; i += newStep {
		newIDs[formatRangeHostID(prefix, i, newPadLen)] = struct{}{}
	}

	if req.SSHJump != nil {
		if _, err := sealJumpHosts(s.config.Get().CredentialSecret, *req.SSHJump, ""); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	updated := 0
	credsCleared := 0
	for hostID := range newIDs {
		existing, credErr := s.getStoredHostCredentials(hostID)
		if credErr != nil {
			s.logger.Error("Failed to load credentials for host in range", "host_id", hostID, "error", credErr)
			continue
		}
		target := hostTarget{ID: hostID, Port: req.Port, ConnectorType: req.ConnectorType}
		storedJump := ""
		if existing != nil {
			target.Address = existing.Target.Address
			storedJump = existing.Target.SSHJump
		}
		sshJump := storedJump
		if req.SSHJump != nil {
			var jumpErr error
			sshJump, jumpErr = sealJumpHosts(s.config.Get().CredentialSecret, *req.SSHJump, storedJump)
			if jumpErr != nil {
				s.logger.Error("Failed to seal jump hosts for host in range", "host_id", hostID, "error", jumpErr)
				continue
			}
			target.SSHJump = *req.SSHJump
		} else {
			target.SSHJump = storedJump
		}
		creds, credErr := resolveCredentialWriteValues(s.logger, s.config.Get().CredentialSecret, req.Password, req.SudoPassword, existing, target)
		if credErr != nil {
			s.logger.Error("Failed to resolve credentials for host in range", "host_id", hostID, "error", credErr)
			continue
		}
		if creds.Cleared {
			credsCleared++
		}
		if err := s.executor.CloseConnection(hostID); err != nil {
			s.logger.Warn("Failed to close cached connection for host in range", "host_id", hostID, "error", err)
		}

		result, err := s.db.Exec(`UPDATE hosts SET port = ?, user = ?, ssh_password_enc = ?, sudo_password_enc = ?, key_file = ?, auth_method = ?, groups = ?, metadata = ?, tags = ?, connector_type = ?, ssh_jump = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			req.Port, req.User, creds.Password, creds.SudoPassword, req.KeyFile, req.AuthMethod, req.Groups, metadataJSON, tagsJSON, req.ConnectorType, sshJump, hostID)
		if err != nil {
			s.logger.Error("Failed to update host in range", "host_id", hostID, "error", err)
			continue
		}
		if rows, _ := result.RowsAffected(); rows > 0 {
			updated++
		} else {
			_, err := s.db.Exec(`INSERT INTO hosts (id, address, port, user, ssh_password_enc, sudo_password_enc, key_file, auth_method, groups, metadata, tags, connector_type, ssh_jump)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				hostID, "", req.Port, req.User, creds.Password, creds.SudoPassword, req.KeyFile, req.AuthMethod, req.Groups, metadataJSON, tagsJSON, req.ConnectorType, sshJump)
			if err == nil {
				updated++
			}
		}
	}

	for hostID := range oldIDs {
		if _, keep := newIDs[hostID]; !keep {
			_, err := s.db.Exec("DELETE FROM hosts WHERE id = ?", hostID)
			if err != nil {
				s.logger.Error("Failed to delete host in range", "host_id", hostID, "error", err)
			}
		}
	}

	// Reload inventory
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to reload database hosts", "error", err)
	}

	s.logger.Info("Host range updated", "range", rangeID, "updated", updated)
	resp := gin.H{
		"message": fmt.Sprintf("Host range updated: %d hosts modified", updated),
		"updated": updated,
	}
	if credsCleared > 0 {
		resp["warnings"] = []string{fmt.Sprintf("%s Affected hosts: %d", credentialsClearedWarning, credsCleared)}
	}
	c.JSON(http.StatusOK, resp)
}

// DeleteHostRange deletes all hosts in a range from the database
func (s *Server) DeleteHostRange(c *gin.Context) {
	rangeID := c.Param("id")

	prefix, start, end, step, padLen, err := parseRangeDef(rangeID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid range ID: " + err.Error()})
		return
	}

	deleted := 0
	for i := start; i <= end; i += step {
		hostID := formatRangeHostID(prefix, i, padLen)
		result, err := s.db.Exec("DELETE FROM hosts WHERE id = ?", hostID)
		if err != nil {
			s.logger.Error("Failed to delete host in range", "host_id", hostID, "error", err)
			continue
		}
		if rows, _ := result.RowsAffected(); rows > 0 {
			deleted++
		}
	}

	// Reload inventory
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Error("Failed to reload database hosts", "error", err)
	}

	s.logger.Info("Host range deleted", "range", rangeID, "deleted", deleted)
	c.JSON(http.StatusOK, gin.H{
		"message": fmt.Sprintf("Host range deleted: %d hosts removed", deleted),
		"deleted": deleted,
	})
}

const maxListedExecutions = 200

// getExecutions returns the execution history
func (s *Server) GetExecutions(c *gin.Context) {
	currentUserID := s.getCurrentUserID(c)
	adminAccess := s.isAdminPlaybookUser(c)
	currentRole := string(s.currentRole(c))

	var (
		rows *sql.Rows
		err  error
	)
	if adminAccess {
		rows, err = s.db.Query(`
			SELECT e.id, e.playbook_id, p.name as playbook_name, e.status, e.started_at, e.finished_at, e.results, e.executed_by
			FROM executions e
			LEFT JOIN playbooks p ON e.playbook_id = p.id
			ORDER BY e.started_at DESC
			LIMIT ?
		`, maxListedExecutions)
	} else {
		rows, err = s.db.Query(`
			SELECT DISTINCT e.id, e.playbook_id, p.name as playbook_name, e.status, e.started_at, e.finished_at, e.results, e.executed_by
			FROM executions e
			LEFT JOIN playbooks p ON e.playbook_id = p.id
			LEFT JOIN playbook_shares ps ON ps.playbook_id = p.id
			WHERE p.id IS NULL
			   OR p.visibility = 'global'
			   OR p.owner_id = ?
			   OR (p.visibility = 'shared' AND (ps.user_id = ? OR ps.role = ?))
			ORDER BY e.started_at DESC
			LIMIT ?
		`, currentUserID, currentUserID, currentRole, maxListedExecutions)
	}
	if err != nil {
		s.logger.Error("Failed to query executions", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve executions"})
		return
	}
	defer rows.Close()

	executions := []gin.H{}
	for rows.Next() {
		var id, playbookId int
		var status, startedAt string
		var playbookName, results, executedBy sql.NullString
		var finishedAt sql.NullString
		err := rows.Scan(&id, &playbookId, &playbookName, &status, &startedAt, &finishedAt, &results, &executedBy)
		if err != nil {
			s.logger.Error("Failed to scan execution row", "error", err)
			continue
		}
		finishedAtStr := ""
		if finishedAt.Valid {
			finishedAtStr = finishedAt.String
		}

		playbookNameStr := ""
		if playbookName.Valid {
			playbookNameStr = playbookName.String
		}

		resultsStr := ""
		if results.Valid {
			resultsStr = results.String
		}

		executedByStr := "Unknown"
		if executedBy.Valid && executedBy.String != "" {
			executedByStr = executedBy.String
		}

		executions = append(executions, gin.H{
			"id":            id,
			"playbook_id":   playbookId,
			"playbook_name": playbookNameStr,
			"status":        status,
			"started_at":    startedAt,
			"finished_at":   finishedAtStr,
			"results":       resultsStr,
			"executed_by":   executedByStr,
		})
	}

	if err = rows.Err(); err != nil {
		s.logger.Error("Error iterating execution rows", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve executions"})
		return
	}
	// Release the single DB connection before the CPU-heavy JSON work below.
	rows.Close()

	for _, e := range executions {
		e["results"] = sanitizeAndFormatJSONString(e["results"].(string))
	}

	c.JSON(http.StatusOK, gin.H{"executions": executions})
}

// cleanupStaleExecutions marks executions that were running when the server shut down as failed
func (s *Server) cleanupStaleExecutions() error {
	return s.submitDBOperation("cleanup_stale_executions", func() error {
		// Mark ALL running executions as failed since the server restart means the goroutines are gone
		result, err := s.db.Exec(`
			UPDATE executions
			SET status = 'failed', finished_at = ?, results = ?
			WHERE status = 'running'
		`, time.Now(), `{"error": "Execution interrupted by server restart"}`)

		if err != nil {
			return err
		}

		rowsAffected, _ := result.RowsAffected()
		s.logger.Debug("Cleaned up stale executions on server restart", "count", rowsAffected)
		return nil
	})
}

// clearExecutions deletes all execution records
func (s *Server) ClearExecutions(c *gin.Context) {
	_, err := s.db.Exec("DELETE FROM executions")
	if err != nil {
		s.logger.Error("Failed to clear executions", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to clear execution history"})
		return
	}

	// Reset the auto-increment counter
	_, err = s.db.Exec("DELETE FROM sqlite_sequence WHERE name = 'executions'")
	if err != nil {
		s.logger.Warn("Failed to reset execution sequence", "error", err)
		// We don't return error here, as main task was successful
	}

	s.logger.Info("Execution history cleared")
	c.JSON(http.StatusOK, gin.H{"message": "Execution history cleared successfully"})
}

// executePlaybook executes a playbook
func (s *Server) ExecutePlaybook(c *gin.Context) {
	id := c.Param("id")
	playbookID, convErr := strconv.Atoi(id)
	if convErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid playbook ID"})
		return
	}

	pb, ok := s.authorizePlaybookForExecution(c, playbookID, "execution")
	if !ok {
		return
	}

	// Check for running executions (prevent concurrent executions for idempotency)
	var runningCount int
	err := s.db.QueryRow("SELECT COUNT(*) FROM executions WHERE playbook_id = ? AND status = 'running'", id).Scan(&runningCount)
	if err != nil {
		s.logger.Error("Failed to check running executions", "error", err)
	}
	s.logger.Debug("Checked for running executions", "playbook_id", id, "running_count", runningCount)
	if runningCount > 0 {
		// Return existing running execution info
		var existingExecID int64
		err := s.db.QueryRow("SELECT id FROM executions WHERE playbook_id = ? AND status = 'running' ORDER BY started_at DESC LIMIT 1", id).Scan(&existingExecID)
		if err != nil {
			s.logger.Error("Failed to get existing execution ID", "error", err)
			existingExecID = 0
		}
		s.logger.Info("Playbook already running (idempotent operation)", "playbook_id", id, "execution_id", existingExecID)
		c.JSON(http.StatusOK, gin.H{
			"message":      "Playbook is already running",
			"playbook_id":  id,
			"execution_id": existingExecID,
		})
		return
	}

	// Get current user injected by InjectUserContext middleware
	username, _ := c.Get("currentUser")
	usernameStr, _ := username.(string)

	// Insert execution record
	result, err := s.db.Exec("INSERT INTO executions (playbook_id, status, started_at, executed_by) VALUES (?, ?, ?, ?)",
		id, "running", time.Now(), usernameStr)
	if err != nil {
		s.logger.Error("Failed to create execution record", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to start execution"})
		return
	}
	executionID, _ := result.LastInsertId()

	// Execute playbook asynchronously
	go func() {
		// Safety: Recover from panics in goroutine
		defer func() {
			if r := recover(); r != nil {
				s.logger.Error("Panic in playbook execution goroutine", "panic", r)
				// Try to update status if possible
				_, _ = s.db.Exec("UPDATE executions SET status = ?, finished_at = ? WHERE id = ? AND status = 'running'",
					"failed", time.Now(), executionID)
			}
		}()

		// Set a timeout for the execution to prevent goroutine leaks.
		// Use the shared DefaultPlaybookTimeout so interactive and scheduled
		// runs share the same bound; the hidden viper key is no longer read.
		timeout := DefaultPlaybookTimeout
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		// Store cancel function for potential stopping
		s.runningMutex.Lock()
		s.runningExecutions[executionID] = cancel
		s.runningMutex.Unlock()

		// Clean up when done
		defer func() {
			s.runningMutex.Lock()
			delete(s.runningExecutions, executionID)
			s.runningMutex.Unlock()
		}()

		execResult, err := s.executor.Apply(ctx, pb)
		status := "completed"
		if ctx.Err() == context.Canceled {
			status = "stopped"
			s.logger.Info("Playbook execution stopped", "execution_id", executionID)
		} else if err != nil || (execResult != nil && (!execResult.Success || execResult.Failed > 0)) {
			status = "failed"
			s.logger.Error("Playbook execution failed", "error", err)
		}

		// Serialize results with sanitization and formatting
		resultsJSON := sanitizeAndFormatJSON(execResult)

		// Update execution record
		_, updateErr := s.db.Exec("UPDATE executions SET status = ?, finished_at = ?, results = ? WHERE id = ?",
			status, time.Now(), resultsJSON, executionID)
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

// StopExecution stops a running playbook execution
func (s *Server) StopExecution(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid execution ID"})
		return
	}

	// Check if execution is running
	s.runningMutex.Lock()
	cancel, exists := s.runningExecutions[id]
	s.runningMutex.Unlock()

	if !exists {
		c.JSON(http.StatusNotFound, gin.H{"error": "Execution not found or not running"})
		return
	}

	var playbookID int
	if err := s.db.QueryRow("SELECT COALESCE(playbook_id, 0) FROM executions WHERE id = ?", id).Scan(&playbookID); err == nil && playbookID > 0 {
		if !s.canUserAccessPlaybookByID(c, playbookID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Access denied: cannot stop another user's playbook execution"})
			return
		}
	}

	// Cancel the execution
	cancel()

	// Remove from running executions map
	s.runningMutex.Lock()
	delete(s.runningExecutions, id)
	s.runningMutex.Unlock()

	// Update status to stopped immediately (in case the goroutine hasn't finished yet)
	_, err = s.db.Exec("UPDATE executions SET status = ?, finished_at = ? WHERE id = ? AND status = 'running'",
		"stopped", time.Now(), id)
	if err != nil {
		s.logger.Error("Failed to update execution status to stopped", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to stop execution"})
		return
	}

	s.logger.Info("Execution stopped", "execution_id", id)
	c.JSON(http.StatusOK, gin.H{"message": "Execution stopped successfully"})
}

// PlanPlaybook generates an execution plan for a playbook
func (s *Server) PlanPlaybook(c *gin.Context) {
	id := c.Param("id")
	playbookID, convErr := strconv.Atoi(id)
	if convErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid playbook ID"})
		return
	}

	pb, ok := s.authorizePlaybookForExecution(c, playbookID, "planning")
	if !ok {
		return
	}

	ctx := c.Request.Context()
	plan, err := s.executor.Plan(ctx, pb)
	if err != nil {
		s.logger.Error("Failed to generate plan", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate plan"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "Plan generated successfully",
		"plan":    plan.String(),
	})
}

// isSSHPrivateKeyFile reports whether path begins with a PEM/OpenSSH private
// key header. Reading only the first 128 bytes avoids loading unrelated files
// or leaking non-key entries in ~/.ssh.
func isSSHPrivateKeyFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	var buf [128]byte
	n, err := f.Read(buf[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	firstLine, _, _ := strings.Cut(string(buf[:n]), "\n")
	firstLine = strings.TrimSpace(firstLine)
	return strings.HasPrefix(firstLine, "-----BEGIN ") && strings.HasSuffix(firstLine, "PRIVATE KEY-----")
}

// ListSSHKeys returns portable ~/.ssh/<name> paths for regular SSH private key
// files in the service user's .ssh directory without exposing the server's home
// directory path or unrelated files.
func (s *Server) ListSSHKeys(c *gin.Context) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		c.JSON(http.StatusOK, gin.H{"keys": []string{}})
		return
	}
	sshDir := filepath.Join(home, ".ssh")

	files, err := os.ReadDir(sshDir)
	if err != nil {
		s.logger.Warn("Failed to read SSH directory", "error", err)
		c.JSON(http.StatusOK, gin.H{"keys": []string{}})
		return
	}

	keys := []string{}
	for _, file := range files {
		if !file.Type().IsRegular() {
			continue
		}
		name := file.Name()
		if strings.HasSuffix(name, ".pub") || name == "known_hosts" || name == "config" || name == "authorized_keys" {
			continue
		}
		if !isSSHPrivateKeyFile(filepath.Join(sshDir, name)) {
			continue
		}
		keys = append(keys, "~/.ssh/"+name)
	}

	c.JSON(http.StatusOK, gin.H{"keys": keys})
}

// ManagePlaybooks serves the playbooks management page
func (s *Server) ManagePlaybooks(c *gin.Context) {
	c.HTML(http.StatusOK, "playbooks.html", s.pageContext(c,
		"Title", "Playbooks",
		"ActiveNav", "playbooks",
		"PageScript", "playbooks.js",
	))
}

// ManageInventory serves the inventory management page
func (s *Server) ManageInventory(c *gin.Context) {
	c.HTML(http.StatusOK, "inventory.html", s.pageContext(c,
		"Title", "Inventory",
		"ActiveNav", "inventory",
		"PageScript", "inventory.js",
	))
}

// ManageExecutions serves the execution history page
func (s *Server) ManageExecutions(c *gin.Context) {
	c.HTML(http.StatusOK, "executions.html", s.pageContext(c,
		"Title", "Execution History",
		"ActiveNav", "executions",
		"PageScript", "executions.js",
	))
}

// ManageScheduledJobs serves the scheduled jobs management page
func (s *Server) ManageScheduledJobs(c *gin.Context) {
	c.HTML(http.StatusOK, "scheduled-jobs.html", s.pageContext(c,
		"Title", "Scheduled Jobs",
		"ActiveNav", "jobs",
		"PageScript", "jobs.js",
	))
}

// ManageSettings serves the system settings page
func (s *Server) ManageSettings(c *gin.Context) {
	cfg := s.config.Get()
	ctx := s.pageContext(c,
		"Title", "System Settings",
		"ActiveNav", "settings",
		"PageScript", "settings.js",
		"Config", cfg,
	)
	c.HTML(http.StatusOK, "settings.html", ctx)
}

// UpdateSettings updates the system configuration
func (s *Server) UpdateSettings(c *gin.Context) {
	var req config.Config
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Update config
	s.config.Update(&req)

	// Save to file
	if err := s.config.Save(); err != nil {
		s.logger.Error("Failed to save configuration", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save configuration"})
		return
	}

	s.logger.Info("Configuration updated via web interface")
	c.JSON(http.StatusOK, gin.H{"message": "Settings updated successfully. Some changes may require a restart to take full effect."})
}

// ResetDatabase resets the SQLite database - DANGEROUS OPERATION
func (s *Server) ResetDatabase(c *gin.Context) {
	// Require confirmation from the request
	var req struct {
		Confirmation string `json:"confirmation" binding:"required"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Confirmation required"})
		return
	}

	// Check if confirmation matches expected value
	if req.Confirmation != "RESET DATABASE" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid confirmation. You must type 'RESET DATABASE' exactly."})
		return
	}

	s.logger.Warn("Database reset initiated via web interface")

	// Stop the scheduler before resetting the database
	if s.scheduler != nil {
		s.scheduler.Stop()
		s.logger.Info("Scheduler stopped for database reset")
	}

	// Stop the database operation queue to prevent operations on closed connection.
	// dbMu write lock interlocks with submitDBOperation (RLock) and Stop so a
	// concurrent reset/stop cannot send on a closed channel or double-close.
	s.dbMu.Lock()
	if s.dbOps != nil {
		s.logger.Info("Stopping database operation queue for reset")
		close(s.dbOps)
		s.dbOpWg.Wait()
		s.dbOps = nil
		s.logger.Info("Database operation queue stopped")
	}
	s.dbMu.Unlock()

	// Reset the database
	newDB, err := database.ResetDB(s.db, s.dbPath, s.logger)
	if err != nil {
		s.logger.Error("Failed to reset database", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to reset database"})

		// Try to restart components even if reset failed
		s.restartComponentsAfterReset()
		return
	}

	// Update the server's database reference
	s.dbMu.Lock()
	s.db = newDB
	s.dbMu.Unlock()
	// Restart components with new database
	s.restartComponentsAfterReset()

	s.logger.Warn("Database reset completed successfully")
	c.JSON(http.StatusOK, gin.H{"message": "Database reset successfully. All data has been deleted. You will be redirected to the setup wizard.", "redirect": "/setup"})
}

// restartComponentsAfterReset restarts the scheduler and database operation queue with the new database
func (s *Server) restartComponentsAfterReset() {
	// Update database connections in handlers
	if s.handlers != nil {
		if s.handlers.Auth != nil {
			s.handlers.Auth.UpdateDatabase(s.db)
		}
		if s.handlers.Dashboard != nil {
			s.handlers.Dashboard.UpdateDatabase(s.db)
		}
		if s.handlers.Users != nil {
			s.handlers.Users.UpdateDatabase(s.db)
		}
		if s.handlers.Roles != nil {
			s.handlers.Roles.UpdateDatabase(s.db)
		}
	}

	// Reload custom roles from the (potentially reset) database
	if s.roleStore != nil {
		if err := database.LoadCustomRoles(s.db, s.roleStore, s.logger); err != nil {
			s.logger.Warn("Failed to reload custom roles after reset", "error", err)
		}
	}

	// Restart the database operation queue
	s.dbMu.Lock()
	s.dbOps = make(chan DBOperation, 100)
	s.dbMu.Unlock()
	s.startDBOperationQueue()
	s.logger.Info("Database operation queue restarted after reset")

	// Restart the scheduler with new database
	if s.scheduler != nil {
		newScheduler, err := NewScheduler(s.db, s.logger, s.executor, s.inventoryManager, s.submitDBOperation, s.config)
		if err != nil {
			s.logger.Error("Failed to restart scheduler after database reset", "error", err)
		} else {
			s.scheduler = newScheduler
			s.logger.Info("Scheduler restarted after database reset")
		}
	}
}

// listScheduledJobs returns a list of scheduled jobs
func (s *Server) ListScheduledJobs(c *gin.Context) {
	jobs, err := s.scheduler.ListScheduledJobs()
	if err != nil {
		s.logger.Error("Failed to list scheduled jobs", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve scheduled jobs"})
		return
	}

	if !s.isAdminPlaybookUser(c) {
		currentUserID := s.getCurrentUserID(c)
		filtered := make([]*ScheduledJob, 0, len(jobs))
		for _, job := range jobs {
			if job.OwnerID == currentUserID || s.canUserAccessPlaybookByID(c, job.PlaybookID) {
				filtered = append(filtered, job)
			}
		}
		jobs = filtered
	}

	c.JSON(http.StatusOK, gin.H{"jobs": jobs})
}

// createScheduledJob creates a new scheduled job
func (s *Server) CreateScheduledJob(c *gin.Context) {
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

	if _, ok := s.authorizePlaybookForExecution(c, req.PlaybookID, "scheduling"); !ok {
		return
	}

	currentUserID := s.getCurrentUserID(c)

	// Check if job with same name already exists (idempotency)
	var existingJobID int
	var existingCronExpr string
	var existingPlaybookID int
	var existingOwnerID int64
	err := s.db.QueryRow("SELECT id, cron_expr, playbook_id, COALESCE(owner_id, 1) FROM scheduled_jobs WHERE name = ?", req.Name).Scan(&existingJobID, &existingCronExpr, &existingPlaybookID, &existingOwnerID)
	if err == nil {
		if existingOwnerID != currentUserID && !s.isAdminPlaybookUser(c) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot modify another user's scheduled job"})
			return
		}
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
	job, err := s.scheduler.CreateScheduledJob(req.Name, req.Description, req.PlaybookID, req.CronExpr, currentUserID)
	if err != nil {
		s.logger.Error("Failed to create scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create scheduled job"})
		return
	}

	s.logger.Info("Scheduled job created successfully", "name", req.Name, "id", job.ID)
	c.JSON(http.StatusCreated, job)
}

// getScheduledJob retrieves a scheduled job by ID
func (s *Server) GetScheduledJob(c *gin.Context) {
	id := c.Param("id")

	jobID, err := strconv.Atoi(id)
	if err != nil || jobID <= 0 {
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

	if job.OwnerID != s.getCurrentUserID(c) && !s.isAdminPlaybookUser(c) && !s.canUserAccessPlaybookByID(c, job.PlaybookID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Access denied: scheduled job"})
		return
	}

	c.JSON(http.StatusOK, job)
}

// updateScheduledJob updates a scheduled job
func (s *Server) UpdateScheduledJob(c *gin.Context) {
	id := c.Param("id")

	jobID, err := strconv.Atoi(id)
	if err != nil || jobID <= 0 {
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

	if currentJob.OwnerID != s.getCurrentUserID(c) && !s.isAdminPlaybookUser(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot modify another user's scheduled job"})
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

	if _, ok := s.authorizePlaybookForExecution(c, req.PlaybookID, "scheduling"); !ok {
		return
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
func (s *Server) DeleteScheduledJob(c *gin.Context) {
	id := c.Param("id")

	jobID, err := strconv.Atoi(id)
	if err != nil || jobID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid job ID"})
		return
	}

	currentJob, err := s.scheduler.GetScheduledJob(jobID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Scheduled job not found"})
			return
		}
		s.logger.Error("Failed to get scheduled job", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete scheduled job"})
		return
	}

	if currentJob.OwnerID != s.getCurrentUserID(c) && !s.isAdminPlaybookUser(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Permission denied: cannot delete another user's scheduled job"})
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
	addr := net.JoinHostPort(s.host, s.port)
	s.server = &http.Server{
		Addr:              addr,
		Handler:           s.router,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB
	}

	// Start background health checks
	go s.startHealthChecks()

	// Signal that the server initialization is complete and listener is starting
	close(s.serverStarted)

	if s.NeedsSetup() && !isLoopbackHost(s.host) {
		s.logger.Warn("Initial setup is incomplete while listening on a non-loopback address; complete /setup promptly or bind to 127.0.0.1", "addr", addr)
	}
	s.logger.Info("Starting web server", "addr", addr)
	return s.server.ListenAndServe()
}

// loadDatabaseHostsIntoInventory loads hosts from the database into the inventory manager
func (s *Server) loadDatabaseHostsIntoInventory() error {
	return loadDatabaseHostsIntoInventory(s.db, s.logger, s.inventoryManager, s.config.Get().CredentialSecret)
}

// startDBOperationQueue starts a goroutine that processes database operations sequentially
func (s *Server) startDBOperationQueue() {
	s.dbOpWg.Add(1)
	go func() {
		defer s.dbOpWg.Done()
		for op := range s.dbOps {
			s.logger.Debug("Processing database operation", "operation", op.Name)
			err := op.Fn()
			if err != nil {
				s.logger.Error("Database operation failed", "operation", op.Name, "error", err)
			}
			op.Result <- err
			close(op.Result)
		}
	}()
}

// submitDBOperation submits a database operation to the queue for sequential execution
func (s *Server) submitDBOperation(name string, fn func() error) error {
	op := DBOperation{
		Name:   name,
		Fn:     fn,
		Result: make(chan error, 1),
	}

	// Snapshot the channel under the read lock so a concurrent ResetDatabase
	// (write lock) cannot close s.dbOps while we send.
	s.dbMu.RLock()
	ch := s.dbOps
	s.dbMu.RUnlock()
	if ch == nil {
		return fmt.Errorf("database operation queue is not running")
	}

	select {
	case ch <- op:
		// Operation submitted successfully
	case <-time.After(30 * time.Second):
		return fmt.Errorf("timeout submitting database operation '%s' to queue", name)
	}

	// Wait for the result
	select {
	case err := <-op.Result:
		return err
	case <-time.After(60 * time.Second):
		return fmt.Errorf("timeout waiting for database operation '%s' to complete", name)
	}
}

// Stop stops the web server
func (s *Server) Stop() error {
	s.logger.Info("Stopping web server")
	var shutdownErr error

	// Signal background processes to stop
	select {
	case <-s.healthCheckStop:
	default:
		close(s.healthCheckStop)
	}

	if s.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.server.Shutdown(ctx); err != nil {
			s.logger.Error("Error shutting down server", "error", err)
			shutdownErr = err
		}
	}
	if s.scheduler != nil {
		if err := s.scheduler.Stop(); err != nil {
			s.logger.Error("Error stopping scheduler", "error", err)
			if shutdownErr == nil {
				shutdownErr = err
			}
		}
	}

	// Stop the database operation queue. Interlock with ResetDatabase via the
	// write lock so we cannot double-close a channel reset already closed.
	s.dbMu.Lock()
	if s.dbOps != nil {
		s.logger.Info("Stopping database operation queue")
		close(s.dbOps)
		s.dbOps = nil
		s.dbOpWg.Wait()
	}
	s.dbMu.Unlock()

	// Stop background janitors (lockout cleanup, rate limiter).
	if s.accountLockout != nil {
		s.accountLockout.Stop()
	}
	if s.loginRateLimiter != nil {
		s.loginRateLimiter.Stop()
	}

	if s.db != nil {
		if err := s.db.Close(); err != nil {
			s.logger.Error("Error closing database", "error", err)
			if shutdownErr == nil {
				shutdownErr = err
			}
		}
	}
	return shutdownErr
}

// startHealthChecks starts a periodic background job to check host health
func (s *Server) startHealthChecks() {
	// Wait for server to fully start
	select {
	case <-s.serverStarted:
	case <-s.healthCheckStop:
		return
	}

	// Get the health check interval from config (in seconds)
	interval := s.config.Get().HealthCheckInterval
	if interval < 10 {
		interval = 120 // Default to 2 minutes if invalid
	}

	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()

	// Run immediately on start
	s.checkAllHostsHealth()

	for {
		select {
		case <-s.healthCheckStop:
			return
		case <-ticker.C:
			// Check if interval has changed in config
			newInterval := s.config.Get().HealthCheckInterval
			if newInterval < 10 {
				newInterval = 120
			}
			if newInterval != interval {
				interval = newInterval
				ticker.Reset(time.Duration(interval) * time.Second)
				s.logger.Info("Health check interval updated", "interval_seconds", interval)
			}

			s.checkAllHostsHealth()
		}
	}
}

// checkAllHostsHealth iterates through all hosts and checks their reachability
func (s *Server) checkAllHostsHealth() {
	s.logger.Info("Starting periodic host health check")

	// Get all hosts ensuring we have the latest list
	if err := s.loadDatabaseHostsIntoInventory(); err != nil {
		s.logger.Warn("Failed to refresh database hosts for health check", "error", err)
	}

	allHosts := s.inventoryManager.GetAllHosts()
	if len(allHosts) == 0 {
		return
	}

	var wg sync.WaitGroup
	// Limit concurrency to avoid overwhelming the system
	sem := make(chan struct{}, 10)

	for _, host := range allHosts {
		wg.Add(1)
		sem <- struct{}{} // Acquire semaphore
		go func(h *inventory.Host) {
			defer wg.Done()
			defer func() { <-sem }() // Release semaphore

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			// Use our new CheckReachability method on Executor
			err := s.executor.CheckReachability(ctx, h)

			status := "reachable"
			if err != nil {
				status = "unreachable"
			}

			// Update in-memory cache
			s.hostStatMu.Lock()
			s.hostStatuses[h.ID] = status
			s.hostStatMu.Unlock()

			// Update database if the host exists there
			_, _ = s.db.Exec("UPDATE hosts SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?", status, h.ID)
		}(host)
	}

	wg.Wait()
	s.logger.Info("Host health check completed", "hosts", len(allHosts))
}

// getHostStatus retrieves the current status of a host from cache or database
func (s *Server) getHostStatus(hostID string) string {
	// First check in-memory cache
	s.hostStatMu.RLock()
	if status, exists := s.hostStatuses[hostID]; exists {
		s.hostStatMu.RUnlock()
		return status
	}
	s.hostStatMu.RUnlock()

	// Fall back to database
	var status string
	err := s.db.QueryRow("SELECT status FROM hosts WHERE id = ?", hostID).Scan(&status)
	if err != nil {
		// If not found in DB or error, return unknown
		return "unknown"
	}

	// Cache the result for future requests
	s.hostStatMu.Lock()
	s.hostStatuses[hostID] = status
	s.hostStatMu.Unlock()

	return status
}

// sanitizeAndFormatJSON formats JSON string and redacts sensitive information
func sanitizeAndFormatJSON(v any) string {
	// Marshal to JSON first to get a generic map/interface structure
	// This handles struct tags and everything correctly
	data, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}

	return sanitizeAndFormatJSONString(string(data))
}

// sanitizeAndFormatJSONString formats a JSON string and redacts sensitive information
func sanitizeAndFormatJSONString(jsonStr string) string {
	if jsonStr == "" {
		return ""
	}

	var v any
	if err := json.Unmarshal([]byte(jsonStr), &v); err != nil {
		// return original if it's not valid JSON
		return jsonStr
	}

	sanitizeRecursive(v)

	// Marshal with indentation
	pretty, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return jsonStr
	}
	return string(pretty)
}

// sanitizeRecursive recursively redacts sensitive fields
func sanitizeRecursive(v any) {
	switch val := v.(type) {
	case map[string]any:
		for k, vVal := range val {
			// Check if key is sensitive
			kLower := strings.ToLower(k)
			if strings.Contains(kLower, "password") ||
				strings.Contains(kLower, "pass") ||
				strings.Contains(kLower, "pwd") ||
				strings.Contains(kLower, "secret") ||
				strings.Contains(kLower, "token") ||
				strings.Contains(kLower, "key") ||
				strings.Contains(kLower, "cred") {
				val[k] = "********"
			} else {
				sanitizeRecursive(vVal)
			}
		}
	case []any:
		for _, vVal := range val {
			sanitizeRecursive(vVal)
		}
	}
}

// AddInventoryGroup creates a new group
func (s *Server) AddInventoryGroup(c *gin.Context) {
	var input struct {
		Name     string `json:"name"`
		Selector string `json:"selector"`
		Vars     string `json:"vars"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if input.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Name is required"})
		return
	}

	// Validate JSON lengths
	if input.Selector == "" {
		input.Selector = "[]"
	}
	if input.Vars == "" {
		input.Vars = "{}"
	}

	res, err := s.db.Exec("INSERT INTO inventory_groups (name, selector, vars) VALUES (?, ?, ?)", input.Name, input.Selector, input.Vars)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			c.JSON(http.StatusConflict, gin.H{"error": "A group with this name already exists"})
			return
		}
		s.logger.Error("Failed to create inventory group", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create group"})
		return
	}

	id, _ := res.LastInsertId()
	c.JSON(http.StatusOK, gin.H{"message": "Group created", "id": id, "name": input.Name})
}

// UpdateInventoryGroup updates an existing group
func (s *Server) UpdateInventoryGroup(c *gin.Context) {
	id := c.Param("id")
	var input struct {
		Name     string `json:"name"`
		Selector string `json:"selector"`
		Vars     string `json:"vars"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		s.logger.Error("JSON bind failed", "error", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	if input.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Name is required"})
		return
	}

	if input.Selector == "" {
		input.Selector = "[]"
	}
	if input.Vars == "" {
		input.Vars = "{}"
	}

	_, err := s.db.Exec("UPDATE inventory_groups SET name = ?, selector = ?, vars = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?", input.Name, input.Selector, input.Vars, id)
	if err != nil {
		s.logger.Error("Failed to update inventory group", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update group"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Group updated"})
}

// DeleteInventoryGroup deletes a group
func (s *Server) DeleteInventoryGroup(c *gin.Context) {
	id := c.Param("id")
	_, err := s.db.Exec("DELETE FROM inventory_groups WHERE id = ?", id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete group"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Group deleted"})
}
