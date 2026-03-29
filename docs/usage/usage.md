# Usage Guide

> For playbook and inventory syntax, see the [Syntax Guide](syntax/index.md).

## Installation

### Build from Source

```bash
# Build the binary
go build -ldflags="-s -w" -o anthesis cmd/anthesis/main.go
```

### Verify Installation

```bash
anthesis --version
# Output: Anthesis v1.0.0 -- next-generation infrastructure automation
```

### Run as a Systemd Service (Linux)

Install Anthesis as a managed service with one command:

```bash
chmod +x scripts/install-systemd.sh
sudo ./scripts/install-systemd.sh
```

What this script does:

- Installs the Anthesis binary to `/usr/local/bin/anthesis`
- Installs the systemd unit from `deploy/systemd/anthesis.service`
- Creates a dedicated `anthesis` system user/group
- Creates and secures `/var/lib/anthesis`
- Enables and starts the `anthesis` service

Optional: use a prebuilt binary instead of building from source.

```bash
sudo ./scripts/install-systemd.sh --binary /path/to/anthesis
```

Service management:

```bash
sudo systemctl status anthesis --no-pager
sudo systemctl restart anthesis
sudo journalctl -u anthesis -f
```

Configuration overrides:

- Edit `/etc/default/anthesis` on Debian/Ubuntu-based systems
- Or edit `/etc/sysconfig/anthesis` on RHEL/Fedora-based systems

The default service runs web mode using:

- `ANTHESIS_CONFIG=/var/lib/anthesis/.anthesis.yaml`
- `ANTHESIS_PORT=8080`
- `ANTHESIS_DB=/var/lib/anthesis/anthesis.db`

See the [Environment Variables Reference](environment-variables.md) for a full list of available settings.

Manual install paths are available in `deploy/systemd/anthesis.service` if you need to customize the unit.

## Quick Start

See the [Syntax Guide](syntax/index.md) for detailed instructions on creating playbooks and inventories. The examples below assume you have created a playbook file named `playbook.yaml` and an inventory file named `inventory.yaml`.

**Run the playbook**:

```bash
# Show execution plan first
anthesis apply playbook.yaml --plan

# Apply the playbook
anthesis apply playbook.yaml --inventories inventory.yaml
```

> **Tip:** You can combine the inventory and playbook into a single file using YAML document separators (`---`). See the [Syntax Guide](syntax/index.md#example-4-mixed-configuration-file) for details.

## Command Reference

### Global Options

All commands support these global flags:

- `-v, --verbose`: Enable verbose output
- `--config string`: Config file path (default: `$HOME/.anthesis.yaml`)
- `--inventories string`: Path to inventories file

### `anthesis apply [playbook]`

Apply a playbook to target infrastructure. The playbook file can contain both inventory and playbook definitions in a single YAML file using document separators (`---`).

**Flags:**
- `--plan`: Show execution plan without applying changes (legacy flag, use `anthesis plan` instead)
- `--inventory string`: Specify inventory file to use (optional if inventories are defined in the playbook file)

**Examples:**
```bash
# Apply a playbook
anthesis apply webserver.yaml

# Use specific inventory
anthesis apply webserver.yaml --inventory production.yaml

# Apply a mixed configuration file (inventory + playbook)
anthesis apply deploy.yaml
```

### `anthesis plan [playbook]`

Generate and display an execution plan without applying changes. This command connects to target hosts, checks current state, and calculates exactly what changes will be performed. Supports mixed configuration files containing both inventories and playbooks.

**Examples:**
```bash
# Generate execution plan
anthesis plan webserver.yaml

# Plan with specific inventory
anthesis plan webserver.yaml --inventories production.yaml

# Plan a mixed configuration file
anthesis plan deploy.yaml
```

### `anthesis agent`

Run Anthesis in "Pull Mode" as a long-running agent. The agent periodically fetches a playbook from a source (URL or file) and applies it if changes are detected.

**Flags:**
- `--source string`: Source URL or file path for the playbook (required)
- `--interval duration`: Polling interval (default: 5m)

**Examples:**
```bash
# Run agent against a local file, checking every minute
anthesis agent --source /etc/anthesis/site.yaml --interval 1m

# Run agent against a remote URL
anthesis agent --source https://config-repo.corp/webserver.yaml --interval 10m
```

#### Agent vs CLI Distinction

When the agent is active, it serves as the **authority for operations**, autonomously managing the execution of playbooks based on the configured source and polling interval. The agent ensures continuous compliance and automated updates without manual intervention.

In contrast, the CLI is designed for **manual operations** and ad-hoc executions. When using the CLI to perform operations, it should treat the agent's state as the **source of truth** to maintain consistency, prevent conflicts, and ensure that manual changes align with the agent's automated processes.

### `anthesis inventories`

Manage multiple inventories and host discovery.

#### `anthesis inventories list [inventory-name]`

List hosts in a specific inventory or all inventories.

**Examples:**
```bash
# List all inventories
anthesis inventories list

# List hosts in specific inventory
anthesis inventories list production
```

#### `anthesis inventories discover [inventory-name]`

Run inventory discovery on specific or all inventories.

**Examples:**
```bash
# Discover all inventories
anthesis inventories discover

# Discover specific inventory
anthesis inventories discover production
```

#### `anthesis inventories groups [inventory-name]`

List groups in a specific inventory.

**Examples:**
```bash
anthesis inventories groups production
```

#### `anthesis inventories list-all`

List all loaded inventories with their metadata.

**Examples:**
```bash
anthesis inventories list-all
```

### `anthesis web`

Start the web UI server for management and monitoring.

**Flags:**
- `-p, --port string`: Port to run the web server on (default: "8080")

**Examples:**
```bash
# Start web server on default port
anthesis web

# Start web server on custom port
anthesis web --port 3000
```

### `anthesis --version`

Display the version information.

**Examples:**
```bash
anthesis --version
```

## Playbook and Inventory Structure

For detailed information on Playbook structure, Inventory management, variables, and system facts, please refer to the [Syntax Guide](syntax/index.md).

## Configuration

Anthesis can be configured through multiple sources (in order of precedence):

1. Command-line flags
2. Environment variables (`ANTHESIS_*`)
3. Configuration file (`.anthesis.yaml`)
4. Default values

### Configuration File

Create `~/.anthesis.yaml`:

```yaml
log_level: info
max_parallel: 10
timeout: 300

registry:
  default_source: "registry.anthesis"
  cache_dir: "~/.anthesis/cache"

security:
  vault:
    provider: "hashicorp"
    address: "https://vault.example.com"

ssh:
  default_user: "admin"
  default_key_file: "~/.ssh/id_rsa"
  connection_timeout: 30
```

### Environment Variables

```bash
export ANTHESIS_LOG_LEVEL=debug
export ANTHESIS_MAX_PARALLEL=5
export ANTHESIS_SSH_DEFAULT_USER=ubuntu
```

## Examples

For complete examples of web server setup, multi-environment deployment, and more, check the `examples/` directory in the repository or the [Syntax Guide](syntax/index.md#complete-examples).

## Troubleshooting

See the [Error Guide](error-guide.md) for a full list of error codes and solutions.

Enable verbose logging for diagnostics:

```bash
anthesis --verbose apply playbook.yaml
```

Common issues:

- **SSH Connection Failed** -- verify key permissions (`chmod 600`), test with `ssh user@host`, check that the SSH agent is running.
- **Module Not Found** -- check spelling; available modules: debug, file, package, service, shell, transfer, user.
- **Permission Denied** -- ensure the inventory user has the required access on the target host.
- **Playbook Validation Errors** -- validate YAML syntax and required fields (`apiVersion`, `kind`, `metadata.name`, `metadata.version`).

For persistent logging:

```bash
anthesis apply playbook.yaml > anthesis.log 2>&1
```

---

For module details see [Modules](modules.md). For the REST API see [API Documentation](api.md).