# Connector Architecture

## Overview

Anthesis uses a decoupled connector architecture that abstracts remote connection protocols, supporting SSH, WinRM, and local execution through a common interface.

## Core Interfaces

Defined in [`internal/connector/connector.go`](https://github.com/TWooding/Anthesis/blob/dev/internal/connector/connector.go):

```go
type Connection interface {
    ExecuteCommand(ctx context.Context, command string) (*CommandResult, error)
    ExecuteEscalatedCommand(ctx context.Context, command string, config EscalationConfig) (*CommandResult, error)
    CopyFile(ctx context.Context, localPath string, remotePath string, mode os.FileMode) error
    Close() error
    Host() string
    User() string
    IsAlive() bool
}

type Manager interface {
    Connect(ctx context.Context, config ConnectionConfig) (Connection, error)
    GetConnection(hostID string) (Connection, error)
    CloseConnection(hostID string) error
    CloseAll() error
    Type() ConnectionType
}
```

Modules depend on `connector.Manager` rather than specific protocol implementations. For example, the shell module takes a generic manager:

```go
type ShellModule struct {
    connManager connector.Manager
    logger      logger.Logger
}
```

## Connection Types

| Type    | Default Port | Description                        |
|---------|-------------|------------------------------------|
| `ssh`   | 22          | SSH protocol for Linux/Unix (default) |
| `winrm` | 5985        | Windows Remote Management (set `port: 5986` explicitly when using `winrm_use_https: "true"`) |
| `local` | --          | Local execution, no network        |

Specify the connector in your inventory:

```yaml
hosts:
  - hostname: linux-server
    address: 192.168.1.100
    user: admin
    connector_type: ssh
    auth_method: ssh_key

  - hostname: windows-server
    address: 192.168.1.200
    user: Administrator
    connector_type: winrm
    password: "secret"
    metadata:
      winrm_use_https: "true"
    port: 5986
```

If `connector_type` is omitted, SSH is used by default.

## Connection Pooling

Connections are pooled per host and reused across the steps of a playbook run, so a multi-step playbook opens one connection per host instead of one per step. There is no idle timeout: pooled connections stay open (SSH can send keep-alives, see `connection.ssh.keep_alive`) until they are closed explicitly or the process shuts down.

## Implementation

### SSH Connector

Located in [`internal/ssh/`](../../internal/ssh/):
- `connection.go` -- core SSH connection implementation
- `adapter.go` -- adapter implementing the generic connector interfaces

Supports `ssh_key` (recommended) and `password` authentication via inventory configuration (note: `ConnectionConfig.UseAgent` exists in `internal/ssh`, but the executor does not currently enable it from `auth_method: agent`). See the [Syntax Guide](../v1/usage/syntax/inventory.md#host-connection-types) for configuration examples.

### WinRM Connector

Located in [`internal/winrm/`](../../internal/winrm/). Uses the same connector interface pattern as SSH, but implements the WinRM protocol.

> Note: The WinRM connector currently supports only basic authentication (username/password). Kerberos and NTLM are not supported at this time.

### Executor Integration

The executor (`internal/executor/executor.go`) holds a map of connector managers keyed by `ConnectionType`:

```go
type Executor struct {
    connManagers map[connector.ConnectionType]connector.Manager
    // ... other fields: logger, registry, invMgr, targetResolver, etc.
}
```

When executing against a host, it reads `connector_type` from the host configuration, selects the appropriate manager, and passes it to modules.

## Adding a New Connector

1. Implement the `Connection` interface
2. Implement the `Manager` interface
3. Register the new manager in the executor
