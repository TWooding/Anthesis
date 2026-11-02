# Anthesis

[![Go Report Card](https://goreportcard.com/badge/github.com/anthesis/anthesis)](https://goreportcard.com/report/github.com/anthesis/anthesis)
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

# 4. Run it
./anthesis apply playbook.yaml --inventories inventory.yaml
```

### Run as a Linux Service (systemd)

```bash
chmod +x scripts/install-systemd.sh
sudo ./scripts/install-systemd.sh
```

For full details and manual installation steps, see the [Usage Guide](docs/v1/usage/usage.md#run-as-a-systemd-service-linux).

**Next steps**: Read the [Syntax Guide](docs/v1/usage/syntax/index.md) to learn all features.

## Features

- **High Performance**: Built with Go for fast, concurrent execution
- **Strong Typing**: Built-in type system for variables and return values
- **Modern Architecture**: Designed for cloud-native environments
- **Rust-like Error Messages**: Rich, helpful error messages with suggestions and documentation links
- **True Plan / Dry Run**: Dedicated `plan` command showing exact changes per host before execution (Terraform-style)
- **Agent Mode**: Hybrid architecture supporting both "Push" (CLI) and "Pull" (Agent) models for edge/firewalled environments
- **Multi-Protocol Support**: Unified connector architecture supporting SSH, WinRM, and local execution
- **Connection Pooling**: Efficient session reuse across multiple operations
- **Developer Experience**: First-class IDE support with LSP
- **Modular Design**: Composable modules for better reusability
- **Declarative State**: Move from imperative tasks to declarative resource definitions
- **Advanced Inventory**: Support for static inventory with dynamic discovery planned
- **Scheduled Jobs**: Automate playbook execution with cron-based scheduling
- **Web Interface**: User-friendly web UI for managing playbooks, inventory, and scheduled jobs

## Why Anthesis?

Anthesis was built to address common pain points in traditional configuration management tools while embracing modern infrastructure practices.

### Performance by Default
Unlike interpreted tools based on Python or Ruby, Anthesis is a **compiled Go binary**. This eliminates startup overhead and dependency hell (no virtualenvs or gemfiles required). It leverages Go's native concurrency to execute tasks across thousands of hosts with minimal resource usage, and uses **Connection Pooling** to reuse SSH/WinRM sessions, drastically reducing latency.

### Safety & Predictability
Anthesis implements a **Linear Barrier** execution strategy. Steps execute in lockstep across all hosts—the system waits for *all* hosts to complete step N before anyone starts step N+1. This guarantees a consistent cluster state at every point in the playbook, preventing race conditions.
Additionally, the **True Plan** command calculates exactly what changes will occur *before* touching your infrastructure, similar to Terraform, giving you confidence before applying.

### Hybrid Architecture
Modern infrastructure isn't just SSH access. Anthesis supports:
- **Push Mode**: Traditional CLI-driven execution via SSH/WinRM.
- **Agent Mode**: A pull-based agent for air-gapped, firewalled, or edge environments.
- **Multi-Protocol**: Seamlessly mix Linux (SSH), Windows (WinRM), and Local execution in a single playbook.

### Developer Experience
We believe tooling should help you, not fight you.
- **Rust-style Error Messages**: Clear, actionable errors with suggestions and documentation links.
- **Strong Typing**: Built-in type safety prevents silent failures.

## Architecture

Anthesis follows a modular architecture with clear separation of concerns. See [Infrastructure](docs/contributing/infrastructure.md) for architecture and implementation details.

## Core Components

### Playbooks

Playbooks define the desired state of your infrastructure using a declarative YAML syntax. See [Syntax Guide](docs/v1/usage/syntax/index.md) for complete syntax reference and examples.

### Modules

Modules are reusable components that encapsulate specific functionality. See [Modules Documentation](docs/v1/usage/modules.md) for built-in modules and how to create custom ones.

### Inventory

Inventory management supports static hosts with multiple connector types (SSH, WinRM, local). See [Multi-Inventory Guide](docs/v1/usage/multi-inventory.md) for advanced inventory management.

### Scheduled Jobs

Automate playbook execution with cron-based scheduling using the gocron library. Schedule playbooks through the web interface with support for cron expressions.

### Web Interface

A comprehensive web UI for managing playbooks, inventory, executions, and scheduled jobs. Includes a dashboard with real-time statistics and RESTful API access. See [Web API Documentation](docs/v1/usage/api.md) for API details.

## Configuration

Anthesis stores all persistent state — configuration (`~/.anthesis/anthesis.yaml`), the SQLite database (`~/.anthesis/anthesis.db`) — under `~/.anthesis/` and can be further configured through environment variables or command-line flags. See [Usage Guide](docs/v1/usage/usage.md) for configuration options.

## Development

For development instructions, including building from source, running tests, and contributing guidelines, please see [CONTRIBUTING.md](CONTRIBUTING.md).

## Documentation

For comprehensive documentation, see the [Documentation Index](docs/index.md).

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.

## Support

- Issues: [GitHub Issues](https://github.com/TWooding/Anthesis/issues)
- Discussions: [GitHub Discussions](https://github.com/TWooding/Anthesis/discussions)