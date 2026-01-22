package config

import (
	"fmt"
	"os"

	"github.com/spf13/viper"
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

// Load loads configuration from file and environment
func (s *Service) Load(cfgFile string) error {
	if cfgFile != "" {
		// Use config file from the flag
		viper.SetConfigFile(cfgFile)
	} else {
		// Search config in home directory and current directory
		viper.AddConfigPath("$HOME")
		viper.AddConfigPath(".")
		viper.SetConfigType("yaml")
		viper.SetConfigName(".anthesis")
	}

	viper.AutomaticEnv() // Read environment variables

	// If a config file is found, read it in
	if err := viper.ReadInConfig(); err != nil {
		// Ignore error if config file is not found
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return fmt.Errorf("failed to read config file: %w", err)
		}
	}

	// Update config from viper
	s.updateFromViper()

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
	if viper.IsSet("health_check.interval") {
		s.config.HealthCheckInterval = viper.GetInt("health_check.interval")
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
		return fmt.Errorf("invalid log level: %s", s.config.LogLevel)
	}

	if s.config.MaxParallel < 1 {
		return fmt.Errorf("max_parallel must be at least 1")
	}

	if s.config.SSHTimeout < 1 {
		return fmt.Errorf("ssh_timeout must be at least 1 second")
	}

	if s.config.HealthCheckInterval < 10 {
		return fmt.Errorf("health_check_interval must be at least 10 seconds")
	}

	// Validate inventories file exists if specified
	if s.config.InventoriesFile != "" {
		if _, err := os.Stat(s.config.InventoriesFile); os.IsNotExist(err) {
			return fmt.Errorf("inventories file not found: %s", s.config.InventoriesFile)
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
	viper.Set("health_check.interval", s.config.HealthCheckInterval)

	// If no config file is used/found, simplify to ".anthesis.yaml" in current dir
	if viper.ConfigFileUsed() == "" {
		viper.SetConfigFile(".anthesis.yaml")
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
}
