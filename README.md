# Anthesis

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
![WIP](https://img.shields.io/badge/status-WIP-orange.svg)
![Go](https://img.shields.io/badge/go-%2300ADD8.svg?&style=flat&logo=go&logoColor=white)

Anthesis is a next-generation infrastructure automation tool built with Go, designed to improve upon traditional configuration management approaches with better performance, developer experience, and cloud-native architecture.

**Note:** This project is a work in progress (WIP). Syntax and features may change without notice.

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

For full details and manual installation steps, see the [Usage Guide](docs/v1/usage/usage.md#run-as-a-systemd-service-linux).

**Next steps**: Read the [Syntax Guide](docs/v1/usage/syntax/index.md) to learn all features.

## Features

- **High Performance**: Built with Go; hosts within a step run concurrently, bounded by `max_parallel` (default 10) or a playbook's `parallel` setting
- **Typed Variables**: Runtime validation of variable references — invalid paths, missing fields/tags, and type mismatches fail with explicit diagnostics instead of silent defaults
- **Modern Architecture**: Designed for cloud-native environments
- **Rust-like Error Messages**: Rich, helpful error messages with suggestions and documentation links
- **True Plan / Dry Run**: Dedicated `plan` command showing exact changes per host before execution (Terraform-style)
- **Agent Mode**: Hybrid architecture supporting both "Push" (CLI) and "Pull" (Agent) models for edge/firewalled environments, the agent polls a local file or HTTP URL on an interval and applies only when the plan reports changes
- **Multi-Protocol Support**: Unified connector architecture supporting SSH, WinRM, and local execution
- **Connection Pooling**: Efficient session reuse across multiple operations
- **Modular Design**: 15 composable built-in modules (`debug`, `file`, `edit`, `copy`, `package`, `service`, `shell`, `transfer`, `user`, `group`, `cron`, `firewall`, `sysctl`, `hostname`, `reboot`)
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
- **Agent Mode**: A pull-based agent for air-gapped, firewalled, or edge environments. See [Agent Mode](docs/v1/usage/agent-mode.md).
- **Multi-Protocol**: Seamlessly mix Linux (SSH), Windows (WinRM), and Local execution in a single playbook.

### Developer Experience
We believe tooling should help you, not fight you.
- **Rust-style Error Messages**: Clear, actionable errors with suggestions and documentation links.
- **Typed Variables**: Invalid variable paths, missing tags, and non-boolean `changed_when` results produce explicit errors rather than silently passing. Step-level `when` evaluation errors mark the affected host as failed (dropping it from subsequent steps) and abort the playbook if no active hosts remain.

## Architecture

Anthesis follows a modular architecture with clear separation of concerns. See [Infrastructure](docs/contributing/infrastructure.md) for architecture and implementation details.

## Core Components

### Playbooks

Playbooks define the desired state of your infrastructure using a declarative YAML syntax. See [Syntax Guide](docs/v1/usage/syntax/index.md) for complete syntax reference and examples.

### Modules

Modules are reusable components that encapsulate specific functionality. See [Modules Documentation](docs/v1/usage/modules.md) for built-in modules and how to create custom ones.

### Inventory

Inventory management supports static hosts, groups, and host ranges with multiple connector types (SSH, WinRM, local). Inventories are loaded from YAML files via `--inventories`/`-i`, and the web UI can manage additional hosts stored in its database. See [Multi-Inventory Guide](docs/v1/usage/multi-inventory.md) for advanced inventory management.

### Scheduled Jobs

Automate playbook execution with cron-based scheduling using the gocron library. Schedule playbooks through the web interface (`anthesis web`) with standard cron expressions; each run is recorded in the execution history.

### Web Interface

A web UI (`anthesis web`, default port 8080) for managing playbooks, inventory, executions, scheduled jobs, and users, with role-based access control. Includes a dashboard with summary statistics (playbook, host, execution, and job counts, plus host health) rendered on page load, and a RESTful API under `/api/v1`. See [Web Dashboard](docs/v1/usage/web-dashboard.md) and [Web API Documentation](docs/v1/usage/api.md).

## Configuration

Anthesis stores all persistent state under `~/.anthesis/`: the configuration file (`~/.anthesis/anthesis.yaml`, created with defaults on first run) and the web UI's SQLite database (`~/.anthesis/anthesis.db`). Nothing is read from or written to the working directory. Override the locations with `--config`/`ANTHESIS_CONFIG` and `--db`/`ANTHESIS_DB`; any config key can also be set through `ANTHESIS_*` environment variables (e.g. `ANTHESIS_MAX_PARALLEL`). See the [Usage Guide](docs/v1/usage/usage.md) and [Environment Variables](docs/v1/usage/environment-variables.md) for configuration options.

## Development

For development instructions, including building from source, running tests, and contributing guidelines, please see [CONTRIBUTING.md](CONTRIBUTING.md).

## Documentation

For comprehensive documentation, see the [Documentation Index](docs/index.md).

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.

## Support

- Issues: [GitHub Issues](https://github.com/TWooding/Anthesis/issues)
- Discussions: [GitHub Discussions](https://github.com/TWooding/Anthesis/discussions)