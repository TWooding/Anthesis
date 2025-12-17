# Anthesis

[![Go Report Card](https://goreportcard.com/badge/github.com/anthesis/anthesis)](https://goreportcard.com/report/github.com/anthesis/anthesis)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

Anthesis is a next-generation infrastructure automation tool built with Go, designed to improve upon traditional configuration management approaches with better performance, developer experience, and cloud-native architecture.

## Features

- **High Performance**: Built with Go for fast, concurrent execution
- **Strong Typing**: Built-in type system for variables and return values
- **Modern Architecture**: Cloud-native design with Kubernetes integration
- **Developer Experience**: First-class IDE support with LSP
- **Modular Design**: Composable modules for better reusability
- **Declarative State**: Move from imperative tasks to declarative resource definitions
- **Advanced Inventory**: Dynamic inventory with cloud provider integration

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
    module: system/packages
    config:
      packages:
        - name: nginx
          state: present
```

3. **Apply the playbook**:

```bash
anthesis apply webserver.yaml
```

For comprehensive installation instructions, detailed usage, and examples, see the [Usage Guide](USAGE.md).

## Architecture

Anthesis follows a modular architecture with clear separation of concerns:

```
┌─────────────────┐    ┌─────────────────┐    ┌─────────────────┐
│   Policy Engine │    │  State Manager  │    │  Execution      │
│   (Compliance)  │    │  (Desired State)│    │  Engine         │
└─────────────────┘    └─────────────────┘    └─────────────────┘
         │                       │                       │
         └───────────────────────┼───────────────────────┘
                                 │
┌─────────────────────────────────┼─────────────────────────────────┐
│                    API Gateway & Event Bus                        │
└─────────────────────────────────┼─────────────────────────────────┘
                                 │
┌─────────────────┐    ┌─────────────────┐    ┌─────────────────┐
│   Observability │    │     Security    │    │   Integration   │
│   & Monitoring  │    │    & Secrets    │    │    Hub          │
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

modules:
  - name: webserver-setup
    type: registry.anthesis/web/nginx@v1.5.0
    targets: "{{ groups.webservers }}"
    config:
      port: 80
      ssl_enabled: true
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

Dynamic inventory management with support for multiple providers:

```yaml
environments:
  production:
    discovery:
      - type: aws-ec2
        regions: [us-east-1, eu-west-1]
        filters:
          tag:Environment: production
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
timeout: 300

registry:
  default_source: "registry.anthesis"
  cache_dir: "~/.anthesis/cache"

security:
  vault:
    provider: "hashicorp"
    address: "https://vault.example.com"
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

- **[Usage Guide](USAGE.md)**: Comprehensive guide for using and running Anthesis
- **[Modules Documentation](docs/modules.md)**: Detailed module reference
- **[Multi-Inventory Guide](docs/multi-inventory.md)**: Advanced inventory management
- **[SSH Connectivity](docs/ssh-connectivity.md)**: SSH connection and authentication guide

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
