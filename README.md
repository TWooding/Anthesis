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
go build -ldflags="-s -w" -o anthesis cmd/anthesis/main.go

# 2. Create playbook.yaml
cat > playbook.yaml << 'EOF'
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: hello
  version: "1.0.0"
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
  
hosts:
  - hostname: localhost
    address: 127.0.0.1
    connector_type: local
EOF

# 4. Run it
./anthesis apply playbook.yaml --inventories inventory.yaml
```

**Next steps**: Read the [Syntax Guide](docs/syntax-guide.md) to learn all features.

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

## Quick Start

1. **Build from source**:

```bash
go build -ldflags="-s -w" -o anthesis cmd/anthesis/main.go
```

2. **Create a playbook** (`webserver.yaml`):

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: webserver-setup
  version: "1.0.0"
  description: Setup web servers with NGINX

targets:
  - home

steps:
  - name: install-nginx
    module: package
    config:
      packages:
        - name: nginx
          state: present
```

3. **Apply the playbook**:

```bash
# 1. Preview changes (Plan)
anthesis plan webserver.yaml

# 2. Apply changes (Push)
anthesis apply webserver.yaml

# OR: Run as Agent (Pull)
anthesis agent --source ./webserver.yaml --interval 5m
```

4. **Learn the syntax**: See the [Syntax Guide](docs/syntax-guide.md) for complete reference with examples.

For more details, see [Usage Guide](docs/usage.md).

## Architecture

Anthesis follows a modular architecture with clear separation of concerns:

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

## Core Components

### Playbooks

Playbooks define the desired state of your infrastructure using a declarative YAML syntax:

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: web-application
  version: "1.0.0"
  description: Web application deployment

targets:
  - production

steps:
  - name: install-nginx
    module: package
    config:
      packages:
        - name: nginx
          state: present
  
  - name: configure-service
    module: service
    config:
      name: nginx
      state: started
      enabled: true
```

### Modules

Modules are reusable components that encapsulate specific functionality:

```go
type Module interface {
    Name() string
    Version() string
    Apply(ctx context.Context, config interface{}) (*ApplyResult, error)
    Plan(ctx context.Context, config interface{}) (*PlanResult, error)
    Validate(config interface{}) error
}
```

### Inventory

Inventory management with support for static hosts, multiple connector types, and planned dynamic discovery:

```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: production
  description: "Production environment"

hosts:
  - hostname: web-01
    address: 192.168.1.10
    port: 22
    user: admin
    connector_type: ssh  # SSH for Linux
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa
    groups:
      - webservers
  
  - hostname: app-01
    address: 192.168.1.20
    port: 5986
    user: Administrator
    connector_type: winrm  # WinRM for Windows
    password: "SecurePass"
    groups:
      - appservers

groups:
  - name: webservers
    vars:
      nginx_port: 80
  - name: appservers
    vars:
      iis_port: 8080
```

### Scheduled Jobs

Anthesis supports automated playbook execution through a cron-based scheduling system using the modern [gocron](https://github.com/go-co-op/gocron) library. Schedule playbooks to run at specific times or intervals through the web interface.

**Features:**
- Cron expression support with seconds precision
- Enable/disable scheduled jobs
- View execution history and status
- Real-time scheduling with next run times

**Example Cron Expressions:**
- `0 0 * * *` - Daily at midnight
- `0 */2 * * *` - Every 2 hours
- `0 9 * * 1` - Every Monday at 9:00 AM
- `*/30 * * * *` - Every 30 seconds

### Web Interface

Anthesis includes a comprehensive web interface for managing your infrastructure automation:

**Dashboard:**
- Real-time statistics (playbooks, hosts, executions, scheduled jobs)
- Quick access to management sections
- System health monitoring

**Management Sections:**
- **Playbook Management**: Upload, edit, and organize playbooks
- **Inventory Management**: Manage hosts and connection details
- **Execution History**: View past playbook runs and results
- **Scheduled Jobs**: Create and manage automated playbook execution
- **System Settings**: Configure application preferences

**Features:**
- User authentication and session management
- Responsive design for desktop and mobile
- RESTful API for programmatic access
- Real-time updates and status monitoring

## Configuration

Anthesis can be configured through:

1. Configuration files (`.anthesis.yaml`)
2. Environment variables
3. Command-line flags

Example configuration:

```yaml
log_level: info
max_parallel: 10

connection:
  ssh:
    timeout: 30
    keep_alive: true
    default_user: admin
    default_key_file: ~/.ssh/id_rsa
```

## Development

### Prerequisites

- Go 1.24 or later
- Make (optional, for using Makefile)

### Building

```bash
# Build the binary
go build -o anthesis cmd/anthesis/main.go

# Run tests
go test ./...

# Run with coverage
go test -coverprofile=coverage.out ./...
go tool cover -html=coverage.out
```

### Project Structure

```
anthesis/
├── cmd/anthesis/           # Main application entry point
├── internal/
│   ├── cli/               # CLI commands and interface
│   ├── executor/          # Playbook execution engine
│   ├── inventory/         # Inventory management
│   ├── logger/            # Logging utilities
│   ├── module/            # Module system
│   ├── playbook/          # Playbook parsing and validation
│   ├── ssh/               # SSH connection handling
│   └── web/               # Web interface and scheduler
│       ├── templates/     # HTML templates
│       └── scheduler.go   # Scheduled job management
├── examples/              # Example configurations
├── docs/                  # Documentation
└── README.md
```

## Documentation

For comprehensive documentation, see the [docs/](docs/) directory.

- **[Documentation Index](docs/index.md)**: Centralized documentation hub
- **[Syntax Guide](docs/syntax-guide.md)**: Complete syntax reference (start here!)
- **[Usage Guide](docs/usage.md)**: Guide for using and running Anthesis
- **[Error Guide](docs/error-guide.md)**: Understanding and resolving errors
- **[Web API Documentation](docs/api.md)**: RESTful API reference
- **[Modules Documentation](docs/modules.md)**: Module reference
- **[Multi-Inventory Guide](docs/multi-inventory.md)**: Advanced inventory management
- **[Connector Architecture](docs/connector-architecture.md)**: Multi-protocol connector system
- **[Infrastructure](docs/infrastructure.md)**: Architecture and implementation details

### Development Guidelines

1. Follow Go best practices and conventions
2. Write tests for new functionality
3. Update documentation for user-facing changes
4. Use meaningful commit messages

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.

## Support

- Issues: [GitHub Issues](https://github.com/TWooding/Anthesis/issues)
- Discussions: [GitHub Discussions](https://github.com/TWooding/Anthesis/discussions)