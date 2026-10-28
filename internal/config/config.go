package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"

	"github.com/twooding/anthesis/internal/diagnostic"
)

// Config represents application configuration
type Config struct {
	// Logging
	LogLevel string
	Verbose  bool

	// Inventories
	InventoriesFile string

	// Execution
	MaxParallel int

	// SSH Connection
	SSHTimeout        int // seconds
	SSHKeepAlive      bool
	KeepAliveDuration int // seconds

	// Health Checks
	HealthCheckInterval int // seconds

	// Web Session
	SessionSecret     string // secret key for session encryption
	SessionTimeout    int    // session max age in minutes (0 = session cookie)
	InactivityTimeout int    // inactivity timeout in minutes (0 = disabled)

	// Security
	CredentialSecret string // Secret key used to encrypt/decrypt stored credentials
	DisallowLocal    bool   // deny local execution via any connector
	SecureCookies    bool   // set Secure flag on session cookies (requires HTTPS)

	// Single Sign-On (OAuth2) configuration
	SSOEnabled      bool
	SSOClientID     string
	SSOClientSecret string
	SSOAuthURL      string
	SSOTokenURL     string
	SSOUserInfoURL  string
	SSORedirectURL  string
	SSOScopes       string // comma-separated

	// Version
	Version string
}

// DefaultConfig returns default configuration
func DefaultConfig() *Config {
	return &Config{
		LogLevel:            "info",
		Verbose:             false,
		MaxParallel:         10,
		SSHTimeout:          30,
		SSHKeepAlive:        false,
		KeepAliveDuration:   300,
		HealthCheckInterval: 120,
		SessionSecret:       "",  // Must be set via environment or config file
		SessionTimeout:      480, // 8 hours default
		InactivityTimeout:   30,  // 30 minutes default
		DisallowLocal:       false,
		SecureCookies:       false,
		SSOEnabled:          false,
		SSOClientID:         "",
		SSOClientSecret:     "",
		SSOAuthURL:          "",
		SSOTokenURL:         "",
		SSOUserInfoURL:      "",
		SSORedirectURL:      "",
		SSOScopes:           "",
		Version:             "1.0.0",
	}
}

// Service manages application configuration
type Service struct {
	config *Config
}

// NewService creates a new configuration service
func NewService() *Service {
	return &Service{
		config: DefaultConfig(),
	}
}

// DataDir returns the Anthesis user state directory (~/.anthesis on Unix,
// %USERPROFILE%\.anthesis on Windows) and creates it with 0700 permissions
// if it does not exist. All persistent state (config, database) lives here
// so nothing is written to the working directory.
func DataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to determine home directory: %w", err)
	}
	dir := filepath.Join(home, ".anthesis")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create %s: %w", dir, err)
	}
	return dir, nil
}

// DefaultConfigPath returns the default config file path inside DataDir
// (~/.anthesis/anthesis.yaml).
func DefaultConfigPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "anthesis.yaml"), nil
}

// DefaultDBPath returns the default SQLite database path inside DataDir
// (~/.anthesis/anthesis.db).
func DefaultDBPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "anthesis.db"), nil
}

// Load loads configuration from file and environment
func (s *Service) Load(cfgFile string) error {
	// Reset viper to prevent stale state across multiple Load calls (unit tests etc.)
	viper.Reset()

	// Determine config file path by precedence:
	// 1. --config flag
	// 2. ANTHESIS_CONFIG env var
	// 3. ~/.anthesis/anthesis.yaml (created with defaults if missing)
	configPath := cfgFile
	if configPath == "" {
		configPath = os.Getenv("ANTHESIS_CONFIG")
	}

	if configPath != "" {
		// Use provided config file path
		viper.SetConfigFile(configPath)
		viper.SetConfigType("yaml")
	} else {
		// Standard location: ~/.anthesis/anthesis.yaml
		p, err := DefaultConfigPath()
		if err != nil {
			return diagnostic.ConfigError("failed to determine default config path", err)
		}
		configPath = p
		viper.SetConfigFile(p)
		viper.SetConfigType("yaml")
	}

	viper.SetEnvPrefix("ANTHESIS")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.AutomaticEnv() // Read environment variables

	// If a config file is found, read it in
	if err := viper.ReadInConfig(); err != nil {
		shouldCreate := false
		if errors.Is(err, fs.ErrNotExist) {
			// viper returns an *fs.PathError for a SetConfigFile target that
			// does not exist yet — create it with defaults.
			shouldCreate = true
		}

		if shouldCreate {
			if err := s.createDefaultConfig(configPath); err != nil {
				return diagnostic.ConfigError("failed to create default config", err)
			}
			// Now try to read the newly created config
			if err := viper.ReadInConfig(); err != nil {
				return diagnostic.ConfigError("failed to read newly created config", err)
			}
		}

		if !shouldCreate {
			return diagnostic.ConfigError("failed to read config file", err)
		}
	} else {
		// File exists, check if critical fields are missing (e.g. session_secret)
		if !viper.IsSet("web.session_secret") || viper.GetString("web.session_secret") == "" {
			// A critical field is missing, update the file with defaults where needed
			if err := s.fillMissingFields(viper.ConfigFileUsed()); err != nil {
				// We don't necessarily want to fail if we can't write, but we should log/warn if we could have a logger
				fmt.Printf("Warning: Failed to fill missing fields in config: %v\n", err)
			}
			// Re-read after filling
			if err := viper.ReadInConfig(); err != nil {
				return diagnostic.ConfigError("failed to re-read config after filling missing fields", err)
			}
		}
	}

	// Update config from viper
	s.updateFromViper()

	return nil
}

// defaultViperKeys maps viper keys to their default values, used both when
// creating a fresh config file and when filling in missing fields.
var defaultViperKeys = map[string]any{
	"log_level":                          "info",
	"verbose":                            false,
	"max_parallel":                       10,
	"connection.ssh.timeout":             30,
	"connection.ssh.keep_alive":          false,
	"connection.ssh.keep_alive_duration": 300,
	"web.health_check.interval":          120,
	"web.session_timeout":                480,
	"web.inactivity_timeout":             30,
	"security.disallow_local":            false,
	"security.secure_cookies":            true,
	"web.sso.enabled":                    false,
	"web.sso.client_id":                  "",
	"web.sso.client_secret":              "",
	"web.sso.auth_url":                   "",
	"web.sso.token_url":                  "",
	"web.sso.userinfo_url":               "",
	"web.sso.redirect_url":               "",
	"web.sso.scopes":                     "",
}

// fillMissingFields populates missing configuration fields with defaults and saves
func (s *Service) fillMissingFields(configPath string) error {
	// Only set defaults if they aren't already set in the existing file
	for key, value := range defaultViperKeys {
		if !viper.IsSet(key) {
			viper.Set(key, value)
		}
	}

	// We no longer auto-generate the session secret here for security reasons.

	// Save back if possible
	if err := viper.WriteConfig(); err != nil {
		// If WriteConfig fails (e.g. read-only file), we should at least warn
		// In some environments, the file might exist but not be writable.
		return diagnostic.ConfigError("failed to save config with missing fields", err)
	}

	fmt.Printf("Updated configuration file %s with missing required fields.\n", configPath)
	return nil
}

// createDefaultConfig creates a default configuration file with secure defaults
func (s *Service) createDefaultConfig(cfgFile string) error {
	// Generate a secure random session secret (64 characters = 32 bytes)
	secretBytes := make([]byte, 32)
	if _, err := rand.Read(secretBytes); err != nil {
		return diagnostic.ConfigError("failed to generate session secret", err)
	}
	sessionSecret := hex.EncodeToString(secretBytes)

	// Generate a secure random credential secret (64 characters = 32 bytes)
	credSecretBytes := make([]byte, 32)
	if _, err := rand.Read(credSecretBytes); err != nil {
		return diagnostic.ConfigError("failed to generate credential secret", err)
	}
	credentialSecret := hex.EncodeToString(credSecretBytes)

	// Set default values in viper
	viper.Set("inventories", "")
	viper.Set("web.session_secret", sessionSecret)
	viper.Set("security.credential_secret", credentialSecret)
	for key, value := range defaultViperKeys {
		viper.Set(key, value)
	}

	// Determine config file path
	var configPath string
	if cfgFile != "" {
		configPath = cfgFile
	} else {
		// Standard location: ~/.anthesis/anthesis.yaml
		p, err := DefaultConfigPath()
		if err != nil {
			return diagnostic.ConfigError("failed to determine default config path", err)
		}
		configPath = p
	}

	// Ensure the directory exists for requested config path
	if dir := filepath.Dir(configPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return diagnostic.ConfigError("failed to create config directory", err)
		}
	}

	// Create the file with owner-only permissions before viper writes it, so
	// the generated secrets are never group/world readable, even briefly.
	f, err := os.OpenFile(configPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return diagnostic.ConfigError("failed to create default config file", err)
	}
	if err := f.Close(); err != nil {
		return diagnostic.ConfigError("failed to prepare default config file", err)
	}

	// Write the config file (viper rewrites the existing file, keeping its permissions)
	if err := viper.WriteConfigAs(configPath); err != nil {
		return diagnostic.ConfigError("failed to write default config file", err)
	}

	// Defense-in-depth: reassert owner-only permissions in case anything
	// recreated the file with broader permissions.
	if err := os.Chmod(configPath, 0o600); err != nil {
		return diagnostic.ConfigError("failed to set permissions on config file", err)
	}

	// Log that we created a default config (this will be available after logger is initialized)
	fmt.Printf("Created default configuration file: %s\n", configPath)
	fmt.Printf("IMPORTANT: A secure session secret has been automatically generated.\n")
	fmt.Printf("You can customize the configuration in %s\n", configPath)

	// Point viper at the file we just wrote so the immediate re-read in Load
	// and any later Save use it, even when it was not found by the search paths.
	viper.SetConfigFile(configPath)

	return nil
}

// updateFromViper updates config from viper values
func (s *Service) updateFromViper() {
	if viper.IsSet("log_level") {
		s.config.LogLevel = viper.GetString("log_level")
	}
	if viper.IsSet("verbose") {
		s.config.Verbose = viper.GetBool("verbose")
	}
	if viper.IsSet("inventories") {
		s.config.InventoriesFile = viper.GetString("inventories")
	}
	if viper.IsSet("max_parallel") {
		s.config.MaxParallel = viper.GetInt("max_parallel")
	}
	if viper.IsSet("connection.ssh.timeout") {
		s.config.SSHTimeout = viper.GetInt("connection.ssh.timeout")
	}
	if viper.IsSet("connection.ssh.keep_alive") {
		s.config.SSHKeepAlive = viper.GetBool("connection.ssh.keep_alive")
	}
	if viper.IsSet("connection.ssh.keep_alive_duration") {
		s.config.KeepAliveDuration = viper.GetInt("connection.ssh.keep_alive_duration")
	}
	if viper.IsSet("web.health_check.interval") {
		s.config.HealthCheckInterval = viper.GetInt("web.health_check.interval")
	}
	if viper.IsSet("web.session_secret") {
		s.config.SessionSecret = viper.GetString("web.session_secret")
	}
	if viper.IsSet("web.session_timeout") {
		s.config.SessionTimeout = viper.GetInt("web.session_timeout")
	}
	if viper.IsSet("web.inactivity_timeout") {
		s.config.InactivityTimeout = viper.GetInt("web.inactivity_timeout")
	}
	if viper.IsSet("security.credential_secret") {
		s.config.CredentialSecret = viper.GetString("security.credential_secret")
	} else if envSec := os.Getenv("ANTHESIS_CREDENTIAL_SECRET"); envSec != "" {
		s.config.CredentialSecret = envSec
	}
	if viper.IsSet("security.disallow_local") {
		s.config.DisallowLocal = viper.GetBool("security.disallow_local")
	}
	if viper.IsSet("security.secure_cookies") {
		s.config.SecureCookies = viper.GetBool("security.secure_cookies")
	}
	// SSO
	if viper.IsSet("web.sso.enabled") {
		s.config.SSOEnabled = viper.GetBool("web.sso.enabled")
	}
	if viper.IsSet("web.sso.client_id") {
		s.config.SSOClientID = viper.GetString("web.sso.client_id")
	}
	if viper.IsSet("web.sso.client_secret") {
		s.config.SSOClientSecret = viper.GetString("web.sso.client_secret")
	}
	if viper.IsSet("web.sso.auth_url") {
		s.config.SSOAuthURL = viper.GetString("web.sso.auth_url")
	}
	if viper.IsSet("web.sso.token_url") {
		s.config.SSOTokenURL = viper.GetString("web.sso.token_url")
	}
	if viper.IsSet("web.sso.userinfo_url") {
		s.config.SSOUserInfoURL = viper.GetString("web.sso.userinfo_url")
	}
	if viper.IsSet("web.sso.redirect_url") {
		s.config.SSORedirectURL = viper.GetString("web.sso.redirect_url")
	}
	if viper.IsSet("web.sso.scopes") {
		s.config.SSOScopes = viper.GetString("web.sso.scopes")
	}
}

// Get returns the current configuration
func (s *Service) Get() *Config {
	return s.config
}

// SetLogLevel sets the log level
func (s *Service) SetLogLevel(level string) {
	s.config.LogLevel = level
}

// SetVerbose sets verbose mode
func (s *Service) SetVerbose(verbose bool) {
	s.config.Verbose = verbose
	if verbose {
		s.config.LogLevel = "debug"
	}
}

// SetInventoriesFile sets the inventories file path
func (s *Service) SetInventoriesFile(file string) {
	s.config.InventoriesFile = file
}

// GetLogLevel returns the effective log level
func (s *Service) GetLogLevel() string {
	if s.config.Verbose {
		return "debug"
	}
	if s.config.LogLevel == "" {
		return "info"
	}
	return s.config.LogLevel
}

// ConfigFileUsed returns the config file being used
func (s *Service) ConfigFileUsed() string {
	return viper.ConfigFileUsed()
}

// Validate validates the configuration
func (s *Service) Validate() error {
	validLogLevels := map[string]bool{
		"debug": true,
		"info":  true,
		"warn":  true,
		"error": true,
	}

	if !validLogLevels[s.config.LogLevel] && !s.config.Verbose {
		return diagnostic.ConfigError(fmt.Sprintf("invalid log level: %s", s.config.LogLevel), nil)
	}

	if s.config.MaxParallel < 1 {
		return diagnostic.ConfigError("max_parallel must be at least 1", nil)
	}

	if s.config.SSHTimeout < 1 {
		return diagnostic.ConfigError("ssh_timeout must be at least 1 second", nil)
	}

	if s.config.HealthCheckInterval < 10 {
		return diagnostic.ConfigError("health_check_interval must be at least 10 seconds", nil)
	}

	// Validate web session configuration
	if s.config.SessionSecret == "" {
		return diagnostic.ConfigError("session_secret must be set in config file or ANTHESIS_WEB_SESSION_SECRET environment variable", nil)
	}
	if len(s.config.SessionSecret) < 32 {
		return diagnostic.ConfigError("session_secret must be at least 32 characters long", nil)
	}
	if s.config.CredentialSecret == "" {
		if envSec := os.Getenv("ANTHESIS_CREDENTIAL_SECRET"); envSec != "" {
			s.config.CredentialSecret = envSec
		} else {
			return diagnostic.ConfigError("credential_secret must be set in config file or ANTHESIS_CREDENTIAL_SECRET environment variable", nil)
		}
	}
	if len(s.config.CredentialSecret) < 32 {
		return diagnostic.ConfigError("credential_secret must be at least 32 characters long", nil)
	}
	if s.config.SessionTimeout < 0 {
		return diagnostic.ConfigError("session_timeout cannot be negative", nil)
	}
	if s.config.InactivityTimeout < 0 {
		return diagnostic.ConfigError("inactivity_timeout cannot be negative", nil)
	}

	// Validate inventories file exists if specified
	if s.config.InventoriesFile != "" {
		if _, err := os.Stat(s.config.InventoriesFile); errors.Is(err, fs.ErrNotExist) {
			return diagnostic.ConfigError(fmt.Sprintf("inventories file not found: %s", s.config.InventoriesFile), nil)
		}
	}

	return nil
}

// Save writes the current configuration to the config file
func (s *Service) Save() error {
	// Sync struct values back to Viper
	viper.Set("log_level", s.config.LogLevel)
	viper.Set("verbose", s.config.Verbose)
	viper.Set("inventories", s.config.InventoriesFile)
	viper.Set("max_parallel", s.config.MaxParallel)
	viper.Set("connection.ssh.timeout", s.config.SSHTimeout)
	viper.Set("connection.ssh.keep_alive", s.config.SSHKeepAlive)
	viper.Set("connection.ssh.keep_alive_duration", s.config.KeepAliveDuration)
	viper.Set("web.health_check.interval", s.config.HealthCheckInterval)
	viper.Set("web.session_secret", s.config.SessionSecret)
	viper.Set("web.session_timeout", s.config.SessionTimeout)
	viper.Set("web.inactivity_timeout", s.config.InactivityTimeout)
	viper.Set("security.credential_secret", s.config.CredentialSecret)
	viper.Set("security.disallow_local", s.config.DisallowLocal)
	viper.Set("security.secure_cookies", s.config.SecureCookies)
	// SSO
	viper.Set("web.sso.enabled", s.config.SSOEnabled)
	viper.Set("web.sso.client_id", s.config.SSOClientID)
	viper.Set("web.sso.client_secret", s.config.SSOClientSecret)
	viper.Set("web.sso.auth_url", s.config.SSOAuthURL)
	viper.Set("web.sso.token_url", s.config.SSOTokenURL)
	viper.Set("web.sso.userinfo_url", s.config.SSOUserInfoURL)
	viper.Set("web.sso.redirect_url", s.config.SSORedirectURL)
	viper.Set("web.sso.scopes", s.config.SSOScopes)

	// If no config file is used/found, write to the standard location
	// (~/.anthesis/anthesis.yaml) instead of the current directory.
	if viper.ConfigFileUsed() == "" {
		p, err := DefaultConfigPath()
		if err != nil {
			return diagnostic.ConfigError("failed to determine config path", err)
		}
		viper.SetConfigFile(p)
	}

	return viper.WriteConfig()
}

// Update updates the configuration with new values
func (s *Service) Update(newConfig *Config) {
	if newConfig.LogLevel != "" {
		s.config.LogLevel = newConfig.LogLevel
	}
	// Verbose is bool, so we take it as is
	s.config.Verbose = newConfig.Verbose

	s.config.InventoriesFile = newConfig.InventoriesFile

	if newConfig.MaxParallel > 0 {
		s.config.MaxParallel = newConfig.MaxParallel
	}
	if newConfig.SSHTimeout > 0 {
		s.config.SSHTimeout = newConfig.SSHTimeout
	}

	s.config.SSHKeepAlive = newConfig.SSHKeepAlive

	if newConfig.KeepAliveDuration > 0 {
		s.config.KeepAliveDuration = newConfig.KeepAliveDuration
	}

	if newConfig.HealthCheckInterval > 0 {
		s.config.HealthCheckInterval = newConfig.HealthCheckInterval
	}

	if newConfig.SessionSecret != "" {
		s.config.SessionSecret = newConfig.SessionSecret
	}
	if newConfig.SessionTimeout >= 0 {
		s.config.SessionTimeout = newConfig.SessionTimeout
	}
	if newConfig.InactivityTimeout >= 0 {
		s.config.InactivityTimeout = newConfig.InactivityTimeout
	}

	s.config.SecureCookies = newConfig.SecureCookies
	s.config.DisallowLocal = newConfig.DisallowLocal
	// SSO
	s.config.SSOEnabled = newConfig.SSOEnabled
	if newConfig.SSOClientID != "" {
		s.config.SSOClientID = newConfig.SSOClientID
	}
	if newConfig.SSOAuthURL != "" {
		s.config.SSOAuthURL = newConfig.SSOAuthURL
	}
	if newConfig.SSOTokenURL != "" {
		s.config.SSOTokenURL = newConfig.SSOTokenURL
	}
	if newConfig.SSOUserInfoURL != "" {
		s.config.SSOUserInfoURL = newConfig.SSOUserInfoURL
	}
	if newConfig.SSORedirectURL != "" {
		s.config.SSORedirectURL = newConfig.SSORedirectURL
	}
	if newConfig.SSOScopes != "" {
		s.config.SSOScopes = newConfig.SSOScopes
	}
}
