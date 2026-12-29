# Infrastructure

This document describes the architecture and internal design of Anthesis.

## Architecture Overview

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
│  Management     │    │ (SSH/WinRM/Loc) │    │   (Zap)        │
└─────────────────┘    └─────────────────┘    └─────────────────┘
         │                       │                       │
         └───────────────────────┼───────────────────────┘
                                 │
┌─────────────────┐    ┌─────────────────┐    ┌─────────────────┐
│   Web Interface │    │   Scheduler     │    │   Database      │
│   (Dashboard)   │    │  (Cron Jobs)    │    │   (SQLite)      │
└─────────────────┘    └─────────────────┘    └─────────────────┘
```

## Core Components

**CLI** (`internal/cli/`) -- Cobra-based command definitions, Viper configuration management, and user-facing validation.

**Executor** (`internal/executor/`) -- Orchestrates playbook execution, handles parallel task processing across hosts, and aggregates results.

**Module System** (`internal/module/`) -- Registry-based module lifecycle. All modules implement a standard `Apply`/`Plan`/`Validate` interface. Built-in modules (16): `copy`, `cron`, `debug`, `edit`, `file`, `firewall`, `group`, `hostname`, `package`, `reboot`, `service`, `shell`, `stat`, `sysctl`, `transfer`, `user`.

**Inventory** (`internal/inventory/`) -- Parses multi-inventory YAML files, resolves host groups, and manages variables.

**Connectors** (`internal/connector/`, `internal/ssh/`, `internal/winrm/`) -- Protocol-agnostic connection layer. See [Connector Architecture](connector-architecture.md) for details.

**Logger** (`internal/logger/`) -- Structured console logging built on Zap's production config with configurable log levels, secret redaction (`RedactingLogger`), and `NO_COLOR` support.

**Web/Scheduler** (`internal/web/`) -- Dashboard UI, REST API, cron-based job scheduling, and SQLite-backed persistence.

## Host Credential Storage (Unsafe Password Mode)

When users choose password authentication for hosts (`auth_method: password`) in the web inventory flow, Anthesis stores credentials to allow scheduled and manual runs after service restarts.

- Database columns (`hosts` table):
    - `ssh_password_enc`
    - `sudo_password_enc`
    - `ssh_jump` (hop `password` values encrypted)
- Encryption:
    - `*_enc` fields and hop passwords are encrypted with AES-256-GCM.
    - Key material is derived from `security.credential_secret`.
    - No password hashes are stored (former `*_password_hash` columns are dropped on startup; they enabled offline cracking from a DB copy).
- Credentials are bound to the host's connection target; changing it without re-entering the password clears them (`resolveCredentialWriteValues`).
- Execution-time behavior:
    - Web server and scheduler decrypt credentials only in memory when loading hosts.
    - If sudo password is not provided, Anthesis falls back to SSH password for sudo operations.

This is intentionally a compatibility path for the unsafe password option. Preferred production posture remains SSH keys/agent auth and external secret management.

## Execution Strategy

Anthesis uses a linear barrier execution model:

1. The executor iterates through playbook steps sequentially.
2. For each step, operations fan out in parallel across target hosts (up to `max_parallel`).
3. A synchronization barrier waits for all hosts to complete the current step before advancing.
4. The slowest host determines the step duration.

This means no host starts step N+1 while another host is still on step N, which avoids timing-dependent ordering issues between hosts. By default, hosts that fail a step are dropped from `activeHosts` while remaining hosts continue (halting early only if zero hosts remain); playbooks and individual steps can set `fail_fast: true` or `max_fail_percentage` (`0`–`100`) to abort the entire run at the barrier as soon as cumulative host failures exceed the configured threshold.

## Module Interface

All modules implement the `Module` interface defined in `internal/module/module.go`:

```go
type Module interface {
    Name() string
    Apply(ctx context.Context, config any) (*ApplyResult, error)
    Plan(ctx context.Context, config any) (*PlanResult, error)
    Validate(config any) error
}
```

`Apply` performs the operation and returns whether changes were made. `Plan` previews what would change without executing. `Validate` checks configuration before execution.

Modules are registered with a `Registry` (also in `internal/module/module.go`) and looked up by name at execution time.

### Module code boundaries

Each file in `internal/module/builtin/` that implements a module contains only that module's logic: its config types, `Validate`/`Plan`/`Apply`, and functions specific to it. Shared or general-purpose logic — command execution (`escalatedExecute`, `runCommandResult`), connection-type checks (`isWinRMConn`), quoting (`shellQuote`, `psQuote`, `cmdQuote`), mode parsing, error formatting, and generic collection helpers — lives in `helpers.go`. Modules never import concrete connectors such as `internal/winrm` or `internal/ssh`; when behavior depends on the connection type, the check belongs in a helper.

Shared test doubles (`fakeConn`, `fakeManager`, and the recording connections) live in `fakes_test.go`, so module test files contain only tests.

## Configuration Precedence

1. Command-line flags (highest)
2. Environment variables (`ANTHESIS_*`)
3. Configuration file (`~/.anthesis/anthesis.yaml`)
4. Default values (lowest)

