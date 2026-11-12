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
			}
			c.logger.Warn("Failed to load inventories file", "file", cfg.InventoriesFile, "error", err)
		} else {
			inventoryNames := c.invMgr.ListInventories()
			c.logger.Debug("Loaded inventories", "count", len(inventoryNames), "inventories", inventoryNames)
		}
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

	// Initialize connector managers
	connManagers := make(map[connector.ConnectionType]connector.Manager)

	// SSH Manager
	connManagers[connector.ConnectionTypeSSH] = ssh.NewConnectionManagerWithConfigAndInteractive(
		c.logger,
		sshTimeout,
		keepAliveDuration,
		interactive,
	)

	// WinRM Manager
	connManagers[connector.ConnectionTypeWinRM] = winrm.NewConnectionManagerWithConfig(
		c.logger,
		sshTimeout,
		keepAliveDuration,
	)

	// Local Manager
	if !cfg.DisallowLocal {
		connManagers[connector.ConnectionTypeLocal] = connector.NewLocalManager(c.logger)
	}

	// Create composite manager for modules
	compositeManager := executor.NewCompositeManager(c.invMgr, connManagers)

	// Register Modules
	registry := module.NewRegistry()
	builtinModules := []struct {
		name string
		mod  module.Module
	}{
		{"debug", builtin.NewDebugModule(compositeManager, c.logger)},
		{"file", builtin.NewFileModule(compositeManager, c.logger)},
		{"edit", builtin.NewEditModule(compositeManager, c.logger)},
		{"copy", builtin.NewCopyModule(compositeManager, c.logger)},
		{"package", builtin.NewPackageModule(compositeManager, c.logger)},
		{"service", builtin.NewServiceModule(compositeManager, c.logger)},
		{"shell", builtin.NewShellModule(compositeManager, c.logger)},
		{"transfer", builtin.NewTransferModule(compositeManager, c.logger)},
		{"user", builtin.NewUserModule(compositeManager, c.logger)},
		{"group", builtin.NewGroupModule(compositeManager, c.logger)},
		{"cron", builtin.NewCronModule(compositeManager, c.logger)},
		{"firewall", builtin.NewFirewallModule(compositeManager, c.logger)},
		{"sysctl", builtin.NewSysctlModule(compositeManager, c.logger)},
		{"hostname", builtin.NewHostnameModule(compositeManager, c.logger)},
		{"reboot", builtin.NewRebootModule(compositeManager, c.logger)},
	}
	for _, m := range builtinModules {
		if err := registry.Register(m.name, m.mod); err != nil {
			return nil, fmt.Errorf("register module %q: %w", m.name, err)
		}
	}

	return executor.New(
		c.logger,
		c.invMgr,
		registry,
		connManagers,
		cfg.MaxParallel,
		cfg.DisallowLocal,
	), nil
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
