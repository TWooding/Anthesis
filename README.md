# Anthesis

[![Go Report Card](https://goreportcard.com/badge/github.com/anthesis/anthesis)](https://goreportcard.com/report/github.com/anthesis/anthesis)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

Anthesis is a next-generation infrastructure automation tool built with Go, designed to improve upon traditional configuration management approaches with better performance, developer experience, and cloud-native architecture.

## Features

- **High Performance**: Built with Go for fast, concurrent execution
- **Strong Typing**: Built-in type system for variables and return values
- **Modern Architecture**: Designed for cloud-native environments
- **Developer Experience**: First-class IDE support with LSP
- **Modular Design**: Composable modules for better reusability
- **Declarative State**: Move from imperative tasks to declarative resource definitions
- **Advanced Inventory**: Support for static inventory with dynamic discovery planned

## Quick Start

1. **Install Anthesis**: Download from releases or build from source (see [Usage Guide](USAGE.md) for details)

2. **Create a playbook** (e.g., `webserver.yaml`):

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
anthesis apply webserver.yaml
```

For comprehensive installation instructions, detailed usage, and examples, see the [Usage Guide](docs/usage.md).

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
│   Inventory     │    │      SSH        │    │    Logger       │
│  Management     │    │  Connections    │    │   (Zap)         │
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

Inventory management with support for static hosts and planned dynamic discovery:

```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: production
  description: "Production environment"

static_hosts:
  - id: web-01
    address: 192.168.1.10
    port: 22
    user: admin
    auth_method: key
    key_file: ~/.ssh/id_rsa

groups:
  webservers:
    selector: "role=web"
    vars:
      nginx_port: 80
```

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

- Go 1.21 or later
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
│   └── playbook/          # Playbook parsing and validation
├── examples/              # Example configurations
├── docs/                  # Documentation
└── README.md
```

## Documentation

For comprehensive documentation, see the [docs/](docs/) directory.

- **[Documentation Index](docs/index.md)**: Centralized documentation hub
- **[Usage Guide](docs/usage.md)**: Comprehensive guide for using and running Anthesis
- **[Modules Documentation](docs/modules.md)**: Detailed module reference
- **[Multi-Inventory Guide](docs/multi-inventory.md)**: Advanced inventory management
- **[SSH Connectivity](docs/ssh-connectivity.md)**: SSH connection and authentication guide
- **[Infrastructure](docs/infrastructure.md)**: Internal architecture and implementation details

### Development Guidelines

1. Follow Go best practices and conventions
2. Write tests for new functionality
3. Update documentation for user-facing changes
4. Use meaningful commit messages

## Roadmap

- [ ] Advanced module system with plugin support
- [ ] Web UI for management and monitoring
- [ ] Integration with popular CI/CD platforms
- [ ] Enhanced cloud provider support
- [ ] Real-time collaboration features
- [ ] Advanced security and compliance features

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.

## Support

- Documentation: [docs.anthesis](https://docs.anthesis)
- Issues: [GitHub Issues](https://github.com/anthesis/anthesis/issues)
- Discussions: [GitHub Discussions](https://github.com/anthesis/anthesis/discussions)
