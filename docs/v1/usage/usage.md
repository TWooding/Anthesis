# Usage Guide

> For playbook and inventory syntax, see the [Syntax Guide](syntax/index.md).

## Installation

### Build from Source

```bash
# Build the binary (untagged local builds report their version as "dev")
go build -ldflags="-s -w" -o anthesis ./cmd/anthesis
```

### Verify Installation

```bash
anthesis --version
# Output: Anthesis v1.2.3 -- next-generation infrastructure automation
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

The default service runs web mode; the unit passes these values to `anthesis web` as `--config`, `--port`, and `--db`:

- `ANTHESIS_CONFIG=/var/lib/anthesis/.anthesis.yaml`
- `ANTHESIS_WEB_PORT=8080`
- `ANTHESIS_DB=/var/lib/anthesis/anthesis.db`

See the [Environment Variables Reference](environment-variables.md) for a full list of available settings.

Manual install paths are available in `deploy/systemd/anthesis.service` if you need to customize the unit.

## Quick Start

See the [Syntax Guide](syntax/index.md) for detailed instructions on creating playbooks and inventories. The examples below assume you have created a playbook file named `playbook.yaml` and an inventory file named `inventory.yaml`.

**Run the playbook**:

```bash

# Apply the playbook (add -v to see debug-level output, such as debug module messages)
anthesis apply playbook.yaml --inventories inventory.yaml
```

> **Tip:** You can combine the inventory and playbook into a single file using YAML document separators (`---`). See the [Complete Examples](syntax/examples.md#example-4-mixed-configuration-file) for details.

## Command Reference

### Global Options

All commands support these global flags:

- `-v, --verbose`: Enable verbose output (sets the log level to `debug`)
- `--config string`: Config file path (default: `~/.anthesis/anthesis.yaml`)
- `-i, --inventories string`: Path to an inventories file
- `-V, --version`: Print version information (root command only)

### `anthesis apply [playbook]`

Apply a playbook to target infrastructure. The playbook file can contain both inventory and playbook definitions in a single YAML file using document separators (`---`).

**Flags:**
- `--become`: Escalate privileges by default for steps without an explicit `as` declaration
- `--become-user string`: Default target user for steps without an explicit `as` declaration (requires sudo rights)

Use the global `-i, --inventories` flag to supply an inventory file; it is optional if the playbook file contains its own inventory documents.

**Examples:**
```bash
# Apply a playbook
anthesis apply webserver.yaml

# Use specific inventory
anthesis apply webserver.yaml --inventories production.yaml

# Escalate privileges for steps without an explicit 'as'
anthesis apply webserver.yaml -i production.yaml --become

# Apply a mixed configuration file (inventory + playbook)
anthesis apply deploy.yaml
```

### `anthesis plan [playbook]`

Generate and display an execution plan without applying changes. This command connects to target hosts, checks current state, and calculates exactly what changes will be performed. Supports mixed configuration files containing both inventories and playbooks.

Accepts the same `--become` and `--become-user` flags as `apply`.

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

Run Anthesis in "Pull Mode" as a long-running agent. The agent watches one source revision (a local file, an HTTPS URL, or a git branch/tag via `git+https://`/`git+ssh://`) and records the converged revision in a state file. It reconciles when the revision changes, retries failures with backoff, and periodically re-plans the last converged revision to repair drift. Inventory documents bundled in the source are loaded per revision. A planning error on any host aborts that run without applying. See [Agent Mode](agent-mode.md) for details.

**Flags:**
- `--source string`: Local path, `https://` URL, or `git+https://`/`git+ssh://` repository URL (required)
- `--interval duration`: Polling/reconciliation interval (default: 5m)
- `--drift-interval duration`: Drift reconciliation interval (default: same as `--interval`)
- `--state-file string`: State file path (default `~/.anthesis/agent-state.json`)
- `--ref string`, `--path string`: Full git ref (`refs/heads/...`/`refs/tags/...`) and playbook path inside the repository (git sources only)
- `--git-token-file`, `--git-username`, `--ssh-key-file`, `--ssh-key-passphrase-file`, `--known-hosts-file`, `--ca-file`: Git authentication and transport options
- `--once`: Run one reconcile cycle and exit

**Examples:**
```bash
# Run agent against a local file, checking every minute
anthesis agent --source /etc/anthesis/site.yaml --interval 1m

# Track a git branch with a token
anthesis agent \
  --source git+https://git.example.com/org/infra.git \
  --ref refs/heads/dev --path hosts/web-01/playbook.yaml \
  --git-token-file /etc/anthesis/git-token --interval 1m --drift-interval 1h
```

#### Agent and CLI

The agent and the CLI run independently: manual `anthesis apply` does not update the agent state file. If a host is managed by an agent, any manual `anthesis apply` against it should use the same playbook source, or the agent will revert the change on its next drift check.

### `anthesis inventories`

Inspect and validate the inventories loaded via `--inventories` (or bundled in a playbook file).

#### `anthesis inventories list [inventory-name]`

List hosts in a specific inventory or all inventories.

**Examples:**
```bash
# List all inventories
anthesis inventories list

# List hosts in specific inventory
anthesis inventories list production
```

#### `anthesis inventories groups <inventory-name>`

List groups in a specific inventory (`<inventory-name>` is required).

**Examples:**
```bash
anthesis inventories groups production
```

#### `anthesis inventories validate [inventory-name]`

Check that the specified inventory (or all loaded inventories) parsed cleanly and warn if an inventory contains zero hosts.

**Examples:**
```bash
anthesis inventories validate -i inventories.yaml
anthesis inventories validate production -i inventories.yaml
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
- `--host string`: Address to bind the web server to (default: `ANTHESIS_WEB_HOST`, else `"127.0.0.1"`)
- `-p, --port string`: Port to run the web server on (default: `ANTHESIS_WEB_PORT`, else "8080")
- `-d, --db string`: Path to the SQLite database file (default: `~/.anthesis/anthesis.db`; also settable via `ANTHESIS_DB`)

**Examples:**
```bash
# Start web server on default port
anthesis web

# Start web server on custom port
anthesis web --port 3000
```

### `anthesis --version`

Display the version. Tagged builds report the release tag (`Anthesis v1.2.3 -- ...`); untagged builds report a SemVer prerelease with the commit date and short SHA (`Anthesis v0.0.0-20261201-1a2b3c4 -- ...`).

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
3. Configuration file (`~/.anthesis/anthesis.yaml`)
4. Default values

### Configuration File

Anthesis stores its configuration, database, and other persistent state in
`~/.anthesis/` — nothing is read from or written to the working directory. The
config file is located by `--config`, then `ANTHESIS_CONFIG`, then
`~/.anthesis/anthesis.yaml`. If it does not exist, it is created (mode `0600`)
with defaults and freshly generated `web.session_secret` and
`security.credential_secret` values.

Supported keys and their defaults:

```yaml
log_level: info          # debug, info, warn, error
verbose: false
max_parallel: 10         # max hosts executing a step concurrently; a playbook's `parallel` overrides it
inventories: ""          # default inventories file (same as --inventories)

connection:
  ssh:
    timeout: 30              # seconds
    keep_alive: false
    keep_alive_duration: 300 # seconds

web:
  session_secret: "<generated>"
  session_timeout: 480       # minutes (0 = browser-session cookie)
  inactivity_timeout: 30     # minutes (0 = disabled)
  health_check:
    interval: 120            # seconds
  sso:
    enabled: false
    client_id: ""
    client_secret: ""
    auth_url: ""
    token_url: ""
    userinfo_url: ""
    redirect_url: ""
    scopes: ""               # comma-separated

security:
  credential_secret: "<generated>"  # encrypts credentials stored in the web database
  disallow_local: false             # deny connections to localhost/local interface addresses, any connector
  secure_cookies: true              # Secure flag on session cookies (requires HTTPS)
```

### Environment Variables

Nested keys map to environment variables by uppercasing and replacing `.` with `_`:

```bash
export ANTHESIS_LOG_LEVEL=debug
export ANTHESIS_MAX_PARALLEL=5
export ANTHESIS_CONNECTION_SSH_TIMEOUT=60
```

See the [Environment Variables Reference](environment-variables.md) for the full list.

## Examples

For complete examples of web server setup, multi-environment deployment, and more, check the `examples/` directory in the repository or [Complete Examples](syntax/examples.md).

## Troubleshooting

See the [Error Guide](error-guide.md) for a full list of error codes and solutions.

Enable verbose logging for diagnostics:

```bash
anthesis --verbose apply playbook.yaml
```

Common issues:

- **SSH Connection Failed** -- verify key permissions (`chmod 600`), confirm `key_file` path, and test manually with `ssh -i <key_file> user@host`.
- **Module Not Found** -- check spelling; available modules: debug, file, stat, edit, copy, package, service, shell, transfer, user, group, cron, firewall, sysctl, hostname, reboot.
- **Permission Denied** -- ensure the inventory user has the required access on the target host.
- **Playbook Validation Errors** -- validate YAML syntax and required fields (`metadata.name`, `metadata.version`, non-empty `targets` and `steps`). `apiVersion` and `kind` are optional but must be `anthesis/v1` and `Playbook` when set; unknown fields are rejected.

For persistent logging:

```bash
anthesis apply playbook.yaml > anthesis.log 2>&1
```

---

For module details see [Modules](modules.md). For the REST API see [API Documentation](api.md).