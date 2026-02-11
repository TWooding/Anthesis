# Anthesis: Next-Generation Infrastructure Automation

## Executive Summary

Anthesis is a modern infrastructure automation tool built with Go that improves upon traditional configuration management approaches. This document outlines the current architecture and system design of Anthesis, focusing on performance, developer experience, and cloud-native architecture.

## System Architecture

### Core Architecture

**Features:**
- **CLI Application**: Full-featured command-line interface with `apply` and `inventories` commands, and a `version` flag
- **Module System**: Extensible module architecture with Apply/Plan/Validate lifecycle
- **Inventory Management**: Multi-inventory support with static hosts
- **Connector Architecture**: Protocol-agnostic connection layer supporting SSH, WinRM, and local execution
- **Connection Pooling**: Persistent connections with session reuse across module executions
- **Parallel Execution**: Concurrent task execution across multiple targets
- **Structured Logging**: Production-ready logging with Zap
- **Configuration Management**: YAML-based configuration with Viper
- **Testing Framework**: Basic unit tests for core components

### Performance & Scalability

**Capabilities:**
- **Compiled Execution**: Go-based compilation eliminates runtime interpretation overhead
- **Concurrent Processing**: Native goroutines for parallel task execution
- **Connection Pooling**: Persistent SSH connections reduce overhead
- **Efficient YAML Parsing**: One-time parsing with structured validation
- **Resource Optimization**: Single binary deployment with minimal dependencies

### Execution Strategy

Anthesis uses a **Linear Barrier** execution strategy to ensure predictable state transitions across the infrastructure.

**How it works:**
1. **Step-by-Step Locking**: The executor iterates through the playbook steps sequentially.
2. **Parallel Fan-Out**: For each step, operations are launched in parallel across all target hosts (up to `max_parallel` limit).
3. **Synchronization Barrier**: The system waits for **all** hosts to complete the current step before moving to the next one.
4. **Slowest Host Rule**: The total duration of a step is determined by the slowest host in the batch.

**Why this design?**
- **Safety by Design**: Prevents race conditions by ensuring no host can proceed to dependent steps until all machines in the batch have completed the current step.
- **Synchronization**: Guarantees all machines are in a consistent, synced state before advancing, eliminating timing-dependent failures.
- **Predictability**: The slowest host determines step duration, making execution behavior deterministic and easier to debug.

### Developer Experience

**Features:**
- **Strong Typing**: Go-based type system with compile-time validation
- **IDE Support**: Standard Go tooling with LSP integration
- **CLI Tooling**: Cobra-based CLI with comprehensive help and validation
- **Testing**: Built-in testing framework with testify
- **Documentation**: Comprehensive usage guides and examples
- **Error Handling**: Clear error messages and validation feedback

### Modular Components & Reusability

**Module System:**
- **Go-based Modules**: Native performance with type safety
- **Registry Pattern**: Dynamic module registration and discovery
- **Standard Interface**: Consistent Apply/Plan/Validate contract
- **Built-in Modules**: File, package, service, shell, and debug modules
- **Extensible Architecture**: Easy to add new modules

### Connector Architecture

**Capabilities:**
- **Protocol Abstraction**: Generic `Connection` and `Manager` interfaces for any protocol
- **SSH Connector**: Full implementation with connection pooling and session reuse
- **WinRM Connector**: Stub implementation ready for Windows management
- **Local Connector**: Direct localhost execution without network overhead
- **Session Reuse**: Connections pooled and reused across multiple module executions
- **Multi-Protocol Support**: Single playbook can target both Linux (SSH) and Windows (WinRM) hosts

**Architecture:**
```
┌─────────────────┐
│    Modules      │  Depend on connector.Manager interface
└────────┬────────┘
         │
┌────────▼────────┐
│   Connector     │  Protocol-agnostic abstraction
│   Interface     │
└────────┬────────┘
         │
    ┌────┴─────┬──────────┬─────────┐
    │          │          │         │
┌───▼───┐  ┌──▼────┐  ┌──▼───┐  ┌─▼────┐
│  SSH  │  │ WinRM │  │Local │  │Future│
└───────┘  └───────┘  └──────┘  └──────┘
```

See [Connector Architecture](connector-architecture.md) for detailed information.

### Inventory Management

**Capabilities:**
- **Multi-Inventory Support**: Multiple inventory files with YAML document separators
- **Static Inventory**: Direct host definitions with multiple connector types
- **Host Groups**: Logical grouping with selectors and variables
- **Connector Selection**: Per-host connector type specification (SSH, WinRM, local)
- **Authentication Methods**: SSH key, password, and agent authentication

**Example Multi-Protocol Inventory:**
```yaml
---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: production
  description: "Production environment with mixed OS"

hosts:
  - hostname: web-01
    address: 192.168.1.10
    port: 22
    user: admin
    connector_type: ssh  # Linux server
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa
    groups:
      - webservers
      - linux
  
  - id: app-01
    address: 192.168.1.20
    port: 5986
    user: Administrator
    connector_type: winrm  # Windows server
    password: "SecurePassword"
    metadata:
      winrm_use_https: "true"
    groups:
      - appservers
      - windows

groups:
  - name: webservers
    vars:
      nginx_port: 80
  - name: appservers
    vars:
      iis_port: 8080
```

### State Management

**Capabilities:**
- **Plan/Apply Pattern**: Dry-run planning with change preview
- **Execution Results**: Detailed success/failure/change tracking
- **Error Handling**: Graceful failure handling with partial execution

### User-Friendly Configuration

**Capabilities:**
- **YAML-based Configuration**: Human-readable playbook and inventory files
- **Validation**: Schema validation with clear error messages
- **Configuration Files**: Support for `.anthesis.yaml` and environment variables
- **CLI Flags**: Command-line overrides for all settings

### Error Handling

**Capabilities:**
- **Structured Error Handling**: Go error patterns with context
- **Validation**: Input validation at multiple levels
- **Graceful Shutdown**: Signal handling with cleanup
- **Detailed Logging**: Comprehensive error reporting and debugging

### Security

**Capabilities:**
- **SSH Authentication**: Key-based and password authentication
- **Connection Security**: Encrypted SSH connections
- **Configuration Security**: Secure credential handling

### Observability & Monitoring

**Capabilities:**
- **Structured Logging**: Zap-based logging with levels and context
- **Execution Metrics**: Duration, success/failure counts
- **Debug Output**: Verbose mode for troubleshooting
- **Progress Tracking**: Real-time execution feedback

## System Architecture

```
┌─────────────────┐    ┌─────────────────┐    ┌─────────────────┐
│      CLI        │    │    Executor     │    │    Modules      │
│   (Commands)    │    │  (Execution)    │    │   (Registry)    │
└─────────────────┘    └─────────────────┘    └─────────────────┘
         │                       │                       │
         └───────────────────────┼───────────────────────┘
                                 │
┌─────────────────┐    ┌─────────────────┐    ┌─────────────────┐
│   Inventory     │    │   Connectors    │    │    Logger       │
│  Management     │    │ (SSH/WinRM/Loc) │    │   (Zap)         │
└─────────────────┘    └─────────────────┘    └─────────────────┘
         │                       │                       │
         └───────────────────────┼───────────────────────┘
                                 │
┌─────────────────┐    ┌─────────────────┐    ┌─────────────────┐
│   Web Interface │    │   Scheduler     │    │   Database      │
│   (Dashboard)   │    │  (Cron Jobs)    │    │   (SQLite)      │
└─────────────────┘    └─────────────────┘    └─────────────────┘
```

### Core Components

**CLI Layer (`internal/cli/`):**
- Command definitions using Cobra
- Configuration management with Viper
- User interaction and validation

**Executor (`internal/executor/`):**
- Playbook execution orchestration
- Parallel task processing
- Result aggregation and reporting

**Module System (`internal/module/`):**
- Module registry and lifecycle management
- Built-in modules (file, package, service, shell, debug)
- Extensible plugin architecture

**Inventory (`internal/inventory/`):**
- Multi-inventory file parsing
- Static and dynamic host discovery
- Group management and variable resolution

**SSH Layer (`internal/ssh/`):**
- Connection pooling and management
- Authentication handling
- Remote execution abstraction

**Logger (`internal/logger/`):**
- Structured logging with Zap
- Multiple log levels and contexts
- Development and production configurations

## Implementation Details

### Language Choice: Go
**Why Go for Anthesis:**
- **Performance**: Compiled binaries with fast execution
- **Concurrency**: Native goroutines for parallel task execution
- **Cloud Ecosystem**: Well-suited for integration with Kubernetes and cloud APIs
- **Cross-Platform**: Easy deployment across different operating systems
- **Static Typing**: Compile-time error checking and better IDE support
- **Small Footprint**: Single binary deployment without runtime dependencies

### Module System Architecture
```go
// Core module interface (internal/module/module.go)
type Module interface {
    Name() string
    Version() string
    Apply(ctx context.Context, config interface{}) (*ApplyResult, error)
    Plan(ctx context.Context, config interface{}) (*PlanResult, error)
    Validate(config interface{}) error
}

// Apply and Plan results with change tracking
type ApplyResult struct {
    Changed bool
    Message string
    Changes []string
    Details map[string]interface{}
}

type PlanResult struct {
    WillChange bool
    Changes    []string
    Details    map[string]interface{}
}

// Example implementation (internal/module/debug.go)
type DebugModule struct{}

func (d *DebugModule) Apply(ctx context.Context, config interface{}) (*ApplyResult, error) {
    configMap, ok := config.(map[string]interface{})
    if !ok {
        return nil, fmt.Errorf("invalid configuration type")
    }

    message, ok := configMap["message"].(string)
    if !ok {
        message = "Debug module executed"
    }

    return &ApplyResult{
        Changed: false,
        Message: message,
        Details: configMap,
    }, nil
}

func (d *DebugModule) Plan(ctx context.Context, config interface{}) (*PlanResult, error) {
    return &PlanResult{
        WillChange: false,
        Changes:    []string{"Debug module will output message"},
    }, nil
}
```

### Inventory Management Implementation
```go
// Multi-inventory manager (internal/inventory/inventory.go)
type MultiInventoryManager struct {
    inventories map[string]*Inventory
    mutex       sync.RWMutex
}

// Provider interface for dynamic discovery
type Provider interface {
    Name() string
    Discover(ctx context.Context, config map[string]interface{}) ([]*Host, error)
}

// Static inventory structure
type Inventory struct {
    APIVersion string                 `yaml:"apiVersion"`
    Kind       string                 `yaml:"kind"`
    Metadata   InventoryMetadata     `yaml:"metadata"`
    Hosts      []Host                 `yaml:"hosts,omitempty"`
    Environments map[string]Environment `yaml:"environments,omitempty"`
    Groups     map[string]Group       `yaml:"groups,omitempty"`
}
```

### CLI Implementation
```go
// Root command with configuration (internal/cli/root.go)
var rootCmd = &cobra.Command{
    Use:   "anthesis",
    Short: "Next-generation infrastructure automation tool",
    Long: `Anthesis is a modern infrastructure automation tool built with Go,
designed to improve upon traditional configuration management approaches.`,
    PersistentPreRun: func(cmd *cobra.Command, args []string) {
        // Initialize logger and load configuration
        if verbose {
            log = logger.NewDevelopment()
        } else {
            log = logger.New()
        }
        // Load inventories and setup
    },
}

// Commands: apply, inventories, version
var applyCmd = &cobra.Command{
    Use:   "apply [playbook]",
    Short: "Apply a playbook to target infrastructure",
    Long: `Apply executes the specified playbook against the target infrastructure.`,
    Args: cobra.ExactArgs(1),
    RunE: func(cmd *cobra.Command, args []string) error {
        return runApply(cmd.Context(), args[0])
    },
}
```

## User Experience

### Playbook Format

Anthesis uses a declarative YAML format inspired by Kubernetes:

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: webserver-setup
  version: "1.0.0"
  description: Complete web server setup

targets:
  - production

steps:
  - name: install-nginx
    module: package
    config:
      packages:
        - name: nginx
          state: present

  - name: configure-nginx
    module: file
    depends_on:
      - install-nginx
    config:
      path: /etc/nginx/sites-available/default
      state: file
      content: |
        server {
            listen 80;
            server_name _;
            root /var/www/html;
        }

  - name: start-nginx
    module: service
    config:
      name: nginx
      state: started
      enabled: true
```

### CLI Usage

```bash
# Show execution plan (dry run)
anthesis apply webserver.yaml --plan

# Apply playbook
anthesis apply webserver.yaml --inventories production.yaml

# List inventory hosts
anthesis inventories list production

# Discover dynamic inventory
anthesis inventories discover aws-production

# Get version information
anthesis --version
```

### IDE and Tooling Support

**Developer Experience:**
- **Go Tooling**: Full LSP support with autocomplete and refactoring
- **CLI Help**: Comprehensive `--help` for all commands
- **Validation**: Real-time YAML validation and error messages
- **Testing**: `go test` integration with coverage reporting
- **Documentation**: Inline code documentation and examples

### Module Ecosystem

**Built-in Modules:**
- **debug**: Testing and development module for outputting messages and variables
- **file**: Cross-platform file and directory operations
- **package**: Multi-platform package management (apt, yum, apk)
- **service**: Service management across init systems (systemd, sysvinit)
- **shell**: Execute shell commands on remote hosts

**Extending Modules:**
```go
// Register a new module
registry := module.NewRegistry()
registry.Register("my-module", &MyCustomModule{})

// Use in playbook
steps:
  - name: custom-task
    module: my-module
    config:
      custom_param: value
```

### Configuration Management

**Configuration Sources (in precedence order):**
1. Command-line flags
2. Environment variables (`ANTHESIS_*`)
3. Configuration file (`~/.anthesis.yaml`)
4. Default values

**Example Configuration:**
```yaml
log_level: info
max_parallel: 10
timeout: 300

ssh:
  default_user: admin
  default_key_file: ~/.ssh/id_rsa
  connection_timeout: 30
```

