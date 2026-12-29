package container

import (
	"fmt"
	"time"

	"github.com/twooding/anthesis/internal/config"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	builtin "github.com/twooding/anthesis/internal/module/builtin"
	"github.com/twooding/anthesis/internal/ssh"
	"github.com/twooding/anthesis/internal/winrm"
)

// Container manages application dependencies
type Container struct {
	config   *config.Service
	logger   logger.Logger
	invMgr   *inventory.MultiInventoryManager
	executor *executor.Executor
}

// New creates a new dependency injection container
func New() *Container {
	return &Container{}
}

// Initialize initializes the container with configuration
func (c *Container) Initialize(cfgFile string, verbose bool, inventoriesFile string) error {
	// Initialize config service
	c.config = config.NewService()
	if err := c.config.Load(cfgFile); err != nil {
		return err
	}

	// Override with flags
	if verbose {
		c.config.SetVerbose(true)
	}
	if inventoriesFile != "" {
		c.config.SetInventoriesFile(inventoriesFile)
	}

	// Validate configuration
	if err := c.config.Validate(); err != nil {
		return err
	}

	// Initialize logger
	c.logger = logger.NewWithLevel(c.config.GetLogLevel())

	// Initialize inventory manager
	c.invMgr = inventory.NewMultiInventoryManager(c.logger)

	// Load inventories if file is specified
	cfg := c.config.Get()
	if cfg.InventoriesFile != "" {
		if err := c.invMgr.LoadInventoriesFromFile(cfg.InventoriesFile); err != nil {
			if diag, ok := diagnostic.As(err); ok {
				c.logger.PrintDiagnostic(diag)
				return diag
			}
			c.logger.Error("Failed to load inventories file", "file", cfg.InventoriesFile, "error", err)
			return err
		}
		inventoryNames := c.invMgr.ListInventories()
		c.logger.Debug("Loaded inventories", "count", len(inventoryNames), "inventories", inventoryNames)
	}

	// Initialize default executor (interactive for CLI)
	exec, err := c.CreateExecutor(true)
	if err != nil {
		return err
	}
	c.executor = exec

	return nil
}

// CreateExecutor creates a new executor with the current configuration
func (c *Container) CreateExecutor(interactive bool) (*executor.Executor, error) {
	cfg := c.config.Get()

	sshTimeout := time.Duration(cfg.SSHTimeout) * time.Second
	keepAliveDuration := time.Duration(0)
	if cfg.SSHKeepAlive {
		keepAliveDuration = time.Duration(cfg.KeepAliveDuration) * time.Second
	}

	// Modules, connectors and the executor log through a redacting wrapper
	// bound to the executor's secret registry, so no log call site can leak
	// a registered secret value.
	redactingLogger := logger.NewRedactingLogger(c.logger)

	// Initialize connector managers
	connManagers := make(map[connector.ConnectionType]connector.Manager)

	// SSH Manager
	connManagers[connector.ConnectionTypeSSH] = ssh.NewConnectionManagerWithConfigAndInteractive(
		redactingLogger,
		sshTimeout,
		keepAliveDuration,
		interactive,
	)

	// WinRM Manager
	connManagers[connector.ConnectionTypeWinRM] = winrm.NewConnectionManagerWithConfig(
		redactingLogger,
		sshTimeout,
		keepAliveDuration,
	)

	// Local Manager
	if !cfg.DisallowLocal {
		connManagers[connector.ConnectionTypeLocal] = connector.NewLocalManager(redactingLogger)
	}

	// Create composite manager for modules
	compositeManager := executor.NewCompositeManager(c.invMgr, connManagers)

	// Register Modules
	registry := module.NewRegistry()
	builtinModules := []struct {
		name string
		mod  module.Module
	}{
		{"debug", builtin.NewDebugModule(compositeManager, redactingLogger)},
		{"file", builtin.NewFileModule(compositeManager, redactingLogger)},
		{"stat", builtin.NewStatModule(compositeManager, redactingLogger)},
		{"edit", builtin.NewEditModule(compositeManager, redactingLogger)},
		{"copy", builtin.NewCopyModule(compositeManager, redactingLogger)},
		{"package", builtin.NewPackageModule(compositeManager, redactingLogger)},
		{"service", builtin.NewServiceModule(compositeManager, redactingLogger)},
		{"shell", builtin.NewShellModule(compositeManager, redactingLogger)},
		{"transfer", builtin.NewTransferModule(compositeManager, redactingLogger)},
		{"user", builtin.NewUserModule(compositeManager, redactingLogger)},
		{"group", builtin.NewGroupModule(compositeManager, redactingLogger)},
		{"cron", builtin.NewCronModule(compositeManager, redactingLogger)},
		{"firewall", builtin.NewFirewallModule(compositeManager, redactingLogger)},
		{"sysctl", builtin.NewSysctlModule(compositeManager, redactingLogger)},
		{"hostname", builtin.NewHostnameModule(compositeManager, redactingLogger)},
		{"reboot", builtin.NewRebootModule(compositeManager, redactingLogger)},
	}
	for _, m := range builtinModules {
		if err := registry.Register(m.name, m.mod); err != nil {
			return nil, fmt.Errorf("register module %q: %w", m.name, err)
		}
	}

	exec := executor.New(
		redactingLogger,
		c.invMgr,
		registry,
		connManagers,
		cfg.MaxParallel,
		cfg.DisallowLocal,
	)

	// Bind log redaction to the executor's secret registry.
	redactingLogger.SetRedactor(exec.RedactString)

	return exec, nil
}

// Config returns the configuration service
func (c *Container) Config() *config.Service {
	return c.config
}

// Logger returns the logger
func (c *Container) Logger() logger.Logger {
	return c.logger
}

// InventoryManager returns the inventory manager
func (c *Container) InventoryManager() *inventory.MultiInventoryManager {
	return c.invMgr
}

// Executor returns the executor
func (c *Container) Executor() *executor.Executor {
	return c.executor
}
