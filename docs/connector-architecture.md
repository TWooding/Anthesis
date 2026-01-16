# Connector Architecture

## Overview

Anthesis now uses a **decoupled connector architecture** that abstracts remote connection protocols, allowing you to switch between SSH, WinRM, and other connectors seamlessly.

## Design

### Core Interfaces

The connector abstraction is defined in [`internal/connector/connector.go`](../../internal/connector/connector.go):

```go
// Connection represents a connection to a remote host
type Connection interface {
    ExecuteCommand(ctx context.Context, command string) (*CommandResult, error)
    Close() error
    Host() string
    User() string
    IsAlive() bool
}

// Manager manages connections with pooling
type Manager interface {
    Connect(ctx context.Context, config ConnectionConfig) (Connection, error)
    GetConnection(hostID string) (Connection, error)
    CloseConnection(hostID string) error
    CloseAll() error
    Type() ConnectionType
}
```

### Supported Connectors

1. **SSH** - Full implementation with connection pooling and session reuse
2. **WinRM** - Stub implementation (ready for full implementation)
3. **Local** - For localhost operations

## Usage

### Inventory Configuration

Specify the connector type in your inventory:

```yaml
hosts:
  - id: linux-server
    address: 192.168.1.100
    user: admin
    connector_type: ssh  # Use SSH connector
    auth_method: ssh_key
    
  - id: windows-server
    address: 192.168.1.200
    user: Administrator
    connector_type: winrm  # Use WinRM connector
    password: "secret"
    metadata:
      winrm_use_https: "true"
      winrm_insecure: "false"
```

### Connection Types

- `ssh` (default) - SSH protocol for Linux/Unix systems
- `winrm` - Windows Remote Management for Windows systems
- `local` - Local execution without network connection

## Architecture Benefits

### 1. **Decoupling**
Modules no longer depend on specific connection implementations. They use the generic `connector.Manager` interface:

```go
type ShellModule struct {
    connManager connector.Manager  // Not ssh.ConnectionManager
    logger      logger.Logger
}
```

### 2. **Session Reuse**
Connections are pooled and reused across multiple module executions:
- Reduces connection overhead
- Improves performance for multi-step playbooks
- Automatic cleanup of idle connections

### 3. **Extensibility**
Adding new connectors is straightforward:

1. Implement the `Connection` interface
2. Implement the `Manager` interface  
3. Register in the executor

### 4. **Protocol-Specific Configuration**
Each connector can have protocol-specific settings:

**SSH:**
- `auth_method`: `ssh_key`, `password`, `agent`
- `key_file`: Path to private key
- `port`: SSH port (default: 22)

**WinRM:**
- `metadata.winrm_use_https`: Use HTTPS (default: `true`)
- `metadata.winrm_insecure`: Skip certificate validation
- `port`: WinRM port (default: 5985/5986)

## Implementation Details

### SSH Connector

Located in [`internal/ssh/`](../../internal/ssh/):
- `connection.go` - Core SSH connection implementation
- `adapter.go` - Adapter to implement connector interfaces

The SSH connector wraps connections in `SSHConnectionWrapper` to convert between SSH-specific `CommandResult` and the generic `connector.CommandResult`.

### WinRM Connector

Located in [`internal/winrm/connection.go`](../../internal/winrm/connection.go):
- Currently a stub implementation
- Ready for integration with a WinRM library
- Follows the same pattern as SSH connector

### Executor Integration

The executor ([`internal/executor/executor.go`](../../internal/executor/executor.go)) manages multiple connector types:

```go
type Executor struct {
    connManagers map[connector.ConnectionType]connector.Manager
    // ...
}
```

When executing against a host, it:
1. Reads the `connector_type` from the host configuration
2. Selects the appropriate connector manager
3. Establishes the connection
4. Passes the manager to modules for execution

## Migration Notes

### For Module Developers

If you're developing custom modules, update the constructor:

**Before:**
```go
func NewMyModule(sshManager *ssh.ConnectionManager, logger logger.Logger) *MyModule
```

**After:**
```go
func NewMyModule(connManager connector.Manager, logger logger.Logger) *MyModule
```

### For Playbook Authors

Add `connector_type` to your inventory hosts:

```yaml
hosts:
  - id: my-host
    connector_type: ssh  # or winrm, local
    # ... other config
```

If omitted, SSH is used by default.

## Future Enhancements

- **Docker connector** - Execute in containers
- **Kubernetes connector** - Execute in pods
- **AWS Systems Manager connector** - Execute via SSM
- **Azure Run Command connector** - Execute on Azure VMs
- **Custom connectors** - Plugin system for user-defined connectors

## Design Principles

1. **Interface Segregation** - Minimal, focused interfaces
2. **Dependency Inversion** - Modules depend on abstractions, not implementations
3. **Open/Closed** - Open for extension (new connectors), closed for modification
4. **Single Responsibility** - Each connector handles one protocol
5. **Idempotency** - Connection reuse doesn't affect operation outcomes
