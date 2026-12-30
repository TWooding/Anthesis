# Anthesis

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
![Beta](https://img.shields.io/badge/status-beta-blue.svg)
![Go](https://img.shields.io/badge/go-%2300ADD8.svg?&style=flat&logo=go&logoColor=white)
[![Docs](https://img.shields.io/badge/docs-GitHub%20Pages-blue.svg)](https://twooding.github.io/Anthesis/)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/TWooding/Anthesis/badge)](https://scorecard.dev/viewer/?uri=github.com/TWooding/Anthesis)

Anthesis is a next-generation infrastructure automation tool built with Go, designed to improve upon traditional configuration management approaches with better performance, developer experience, and reliability.

**Status:** Beta. Feature-complete. All 16 built-in modules are tested across Linux (SSH) and Windows (WinRM); minor syntax or API adjustments may still occur before `v1.0.0`.

## Quickstart

```bash
# 1. Build
go build -ldflags="-s -w" -o anthesis ./cmd/anthesis

# 2. Create playbook.yaml
cat > playbook.yaml << 'EOF'
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: hello
  version: "1.0.0"
  description: "A simple hello world playbook"
targets: [localhost]
steps:
  - name: greet
    module: debug
    config:
      message: "Hello from Anthesis!"
EOF

# 3. Create inventory.yaml
cat > inventory.yaml << 'EOF'
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: local
  description: "Local development inventory"
  
hosts:
  - hostname: localhost
    address: 127.0.0.1
    connector_type: local
EOF

# 4. Run it (the debug module logs at DEBUG level, so pass -v to see the message)
./anthesis apply playbook.yaml --inventories inventory.yaml -v

# Preview changes without applying them
./anthesis plan playbook.yaml --inventories inventory.yaml
```

### Run as a Linux Service (systemd)

```bash
chmod +x scripts/install-systemd.sh
sudo ./scripts/install-systemd.sh
```

For full details and manual installation steps, see the [Usage Guide](https://twooding.github.io/Anthesis/v1/usage/usage/#run-as-a-systemd-service-linux).

**Next steps**: Browse the full documentation at **[twooding.github.io/Anthesis](https://twooding.github.io/Anthesis/)** or jump straight to the [Syntax Guide](https://twooding.github.io/Anthesis/v1/usage/syntax/).

## Features

- **High Performance**: Built with Go; hosts within a step run concurrently, bounded by `max_parallel` (default 10) or a playbook's `parallel` setting
- **Typed Variables**: Runtime validation of variable references — invalid paths, missing fields/tags, and type mismatches fail with explicit diagnostics instead of silent defaults
- **Rust-like Error Messages**: Rich, helpful error messages with suggestions and documentation links
- **True Plan / Dry Run**: Dedicated `plan` command showing exact changes per host before execution (Terraform-style)
- **Agent Mode**: Hybrid architecture supporting both "Push" (CLI) and "Pull" (Agent) models for edge/firewalled environments; the agent tracks a local file, HTTPS URL, or git branch/tag, records the converged revision in a state file, applies only when the plan reports changes, and periodically repairs drift
- **Multi-Protocol Support**: Unified connector architecture supporting SSH, WinRM, and local execution
- **Connection Pooling**: Efficient session reuse across multiple operations
- **Modular Design**: 16 composable built-in modules (`debug`, `file`, `stat`, `edit`, `copy`, `package`, `service`, `shell`, `transfer`, `user`, `group`, `cron`, `firewall`, `sysctl`, `hostname`, `reboot`)
- **Declarative State**: Resource modules take a desired `state` (e.g. `present`/`absent`) and compute the diff before changing anything
- **Inventory**: Static YAML inventories with groups and host ranges, plus hosts managed through the web UI; dynamic (cloud) discovery is planned
- **Scheduled Jobs**: Automate playbook execution with cron-based scheduling
- **Web Interface**: Web UI for managing playbooks, inventory, executions, scheduled jobs, and users

## Why Anthesis?

Anthesis was built to address common pain points in traditional configuration management tools while embracing modern infrastructure practices.

### Performance by Default
Unlike interpreted tools based on Python or Ruby, Anthesis is a **compiled Go binary**. This eliminates startup overhead and dependency hell (no virtualenvs or gemfiles required). It uses Go's native concurrency to run each step across hosts in parallel (bounded by `max_parallel`), and uses **Connection Pooling** to reuse SSH/WinRM sessions, reducing latency.

### Safety & Predictability
Anthesis implements a **Linear Barrier** execution strategy. Steps execute in lockstep across all hosts—the system waits for *all* hosts to complete step N before anyone starts step N+1. By default, hosts that fail a step are dropped from remaining steps; for coupled clusters or zero-skew cutovers, `fail_fast: true` and `max_fail_percentage` halt the entire playbook at the barrier when failures breach your threshold.
Additionally, the **True Plan** command calculates exactly what changes will occur *before* touching your infrastructure, similar to Terraform, giving you confidence before applying.

### Hybrid Architecture
Modern infrastructure isn't just SSH access. Anthesis supports:
- **Push Mode**: Traditional CLI-driven execution via SSH/WinRM.
- **Agent Mode**: A pull-based agent for air-gapped, firewalled, or edge environments. See [Agent Mode](https://twooding.github.io/Anthesis/v1/usage/agent-mode/).
- **Multi-Protocol**: Seamlessly mix Linux (SSH), Windows (WinRM), and Local execution in a single playbook.

### Developer Experience
We believe tooling should help you, not fight you.
- **Rust-style Error Messages**: Clear, actionable errors with suggestions and documentation links.
- **Typed Variables**: Invalid variable paths, missing tags, and non-boolean `changed_when` results produce explicit errors rather than silently passing. Step-level `when` evaluation errors mark the affected host as failed (dropping it from subsequent steps) and abort the playbook if no active hosts remain.

## Architecture

Anthesis follows a modular architecture with clear separation of concerns. See [Infrastructure](https://twooding.github.io/Anthesis/contributing/infrastructure/) and [Connector Architecture](https://twooding.github.io/Anthesis/contributing/connector-architecture/) for architecture and implementation details.

## Core Components

### Playbooks

Playbooks define the desired state of your infrastructure using a declarative YAML syntax. See [Syntax Guide](https://twooding.github.io/Anthesis/v1/usage/syntax/) for complete syntax reference and examples.

### Modules

Modules are reusable components that encapsulate specific functionality. See [Modules Documentation](https://twooding.github.io/Anthesis/v1/usage/modules/) for built-in modules and how to create custom ones.

### Inventory

Inventory management supports static hosts, groups, and host ranges with multiple connector types (SSH, WinRM, local). Inventories are loaded from YAML files via `--inventories`/`-i`, and the web UI can manage additional hosts stored in its database. See [Multi-Inventory Guide](https://twooding.github.io/Anthesis/v1/usage/multi-inventory/) for advanced inventory management.

### Scheduled Jobs

Automate playbook execution with cron-based scheduling using the gocron library. Schedule playbooks through the web interface (`anthesis web`) with standard cron expressions; each run is recorded in the execution history.

### Web Interface

A web UI (`anthesis web`, default port 8080) for managing playbooks, inventory, executions, scheduled jobs, and users, with role-based access control. Includes a dashboard with summary statistics (playbook, host, execution, and job counts, plus host health) rendered on page load, and a RESTful API under `/api/v1`. See [Web Dashboard](https://twooding.github.io/Anthesis/v1/usage/web-dashboard/) and [Web API Documentation](https://twooding.github.io/Anthesis/v1/usage/api/).

## Configuration

Anthesis stores all persistent state under `~/.anthesis/`: the configuration file (`~/.anthesis/anthesis.yaml`, created with defaults on first run) and the web UI's SQLite database (`~/.anthesis/anthesis.db`). Nothing is read from or written to the working directory. Override the locations with `--config`/`ANTHESIS_CONFIG` and `--db`/`ANTHESIS_DB`; any config key can also be set through `ANTHESIS_*` environment variables (e.g. `ANTHESIS_MAX_PARALLEL`). See the [Usage Guide](https://twooding.github.io/Anthesis/v1/usage/usage/) and [Environment Variables](https://twooding.github.io/Anthesis/v1/usage/environment-variables/) for configuration options.

## Development

For development instructions, including building from source, running tests, and contributing guidelines, please see [CONTRIBUTING.md](CONTRIBUTING.md).

## Documentation

Full documentation is published at **[twooding.github.io/Anthesis](https://twooding.github.io/Anthesis/)** (built automatically from [`docs/`](docs/) via GitHub Actions on push to `dev`):

- **[v1 Overview](https://twooding.github.io/Anthesis/v1/)** — reference entrypoint for the `anthesis/v1` surface
- **Getting Started & Operations**
  - [Usage Guide](https://twooding.github.io/Anthesis/v1/usage/usage/) — CLI commands (`apply`, `plan`, `agent`, `web`), flags, and systemd service setup
  - [Environment Variables](https://twooding.github.io/Anthesis/v1/usage/environment-variables/) — `ANTHESIS_*` configuration overrides
  - [Multi-Inventory Support](https://twooding.github.io/Anthesis/v1/usage/multi-inventory/) — combining multiple inventory files and host groups
  - [Best Practices](https://twooding.github.io/Anthesis/v1/usage/best_practices/) — macro libraries, organizing hosts, groups, and credentials
  - [Security Considerations](https://twooding.github.io/Anthesis/v1/usage/security/) — privilege escalation, credential encryption, and key management
  - [Error Guide](https://twooding.github.io/Anthesis/v1/usage/error-guide/) — diagnostic error codes (`E1xxx`–`E5xxx`) and remediation
- **Playbook & Inventory Syntax** ([Overview](https://twooding.github.io/Anthesis/v1/usage/syntax/))
  - [Playbook Syntax](https://twooding.github.io/Anthesis/v1/usage/syntax/playbook/) · [Inventory Syntax](https://twooding.github.io/Anthesis/v1/usage/syntax/inventory/) · [Variables & Facts](https://twooding.github.io/Anthesis/v1/usage/syntax/variables/) · [Selectors](https://twooding.github.io/Anthesis/v1/usage/syntax/selectors/) · [Ranges](https://twooding.github.io/Anthesis/v1/usage/syntax/ranges/) · [Macros](https://twooding.github.io/Anthesis/v1/usage/syntax/macros/) · [Complete Examples](https://twooding.github.io/Anthesis/v1/usage/syntax/examples/)
- **Built-in Modules** ([Overview](https://twooding.github.io/Anthesis/v1/usage/modules/))
  - [`copy`](https://twooding.github.io/Anthesis/v1/usage/modules/copy/) · [`cron`](https://twooding.github.io/Anthesis/v1/usage/modules/cron/) · [`debug`](https://twooding.github.io/Anthesis/v1/usage/modules/debug/) · [`edit`](https://twooding.github.io/Anthesis/v1/usage/modules/edit/) · [`file`](https://twooding.github.io/Anthesis/v1/usage/modules/file/) · [`firewall`](https://twooding.github.io/Anthesis/v1/usage/modules/firewall/) · [`group`](https://twooding.github.io/Anthesis/v1/usage/modules/group/) · [`hostname`](https://twooding.github.io/Anthesis/v1/usage/modules/hostname/) · [`package`](https://twooding.github.io/Anthesis/v1/usage/modules/package/) · [`reboot`](https://twooding.github.io/Anthesis/v1/usage/modules/reboot/) · [`service`](https://twooding.github.io/Anthesis/v1/usage/modules/service/) · [`shell`](https://twooding.github.io/Anthesis/v1/usage/modules/shell/) · [`stat`](https://twooding.github.io/Anthesis/v1/usage/modules/stat/) · [`sysctl`](https://twooding.github.io/Anthesis/v1/usage/modules/sysctl/) · [`transfer`](https://twooding.github.io/Anthesis/v1/usage/modules/transfer/) · [`user`](https://twooding.github.io/Anthesis/v1/usage/modules/user/)
- **Agent & Web Interface**
  - [Agent Mode (Pull Mode)](https://twooding.github.io/Anthesis/v1/usage/agent-mode/) — autonomous polling agent for edge and firewalled hosts
  - [Web Dashboard](https://twooding.github.io/Anthesis/v1/usage/web-dashboard/) — UI for playbooks, inventory, scheduled jobs, and RBAC/SSO
  - [Web API](https://twooding.github.io/Anthesis/v1/usage/api/) — `/api/v1` REST endpoints
- **Architecture & Internals**
  - [Infrastructure](https://twooding.github.io/Anthesis/contributing/infrastructure/) — component layout, execution barrier, and module lifecycle
  - [Connector Architecture](https://twooding.github.io/Anthesis/contributing/connector-architecture/) — SSH, WinRM, and local connection pooling

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.

## Support

- Issues: [GitHub Issues](https://github.com/TWooding/Anthesis/issues)
- Discussions: [GitHub Discussions](https://github.com/TWooding/Anthesis/discussions)