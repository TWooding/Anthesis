# Anthesis Usage Guide

This guide provides comprehensive instructions for using Anthesis, a next-generation infrastructure automation tool built with Go.

> **New to Anthesis?** Start with the [Syntax Guide](syntax-guide.md) for a complete syntax reference with examples.

## Table of Contents

- [Installation](#installation)
- [Quick Start](#quick-start)
- [Command Reference](#command-reference)
- [Playbook Structure](#playbook-structure)
- [Inventory Management](#inventory-management)
- [Configuration](#configuration)
- [Examples](#examples)
- [Troubleshooting](#troubleshooting)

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

## Quick Start

1. **Create a simple playbook** (`hello-world.yaml`):

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: hello-world
  version: "1.0.0"
  description: A simple hello world playbook

targets:
  - localhost

steps:
  - name: hello-message
    module: debug
    config:
      message: "Hello, Anthesis World!"
```

2. **Create an inventory file** (`inventory.yaml`):

```yaml
---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: home
  description: "Local home environment"

hosts:
  - hostname: localhost
    address: 127.0.0.1
    port: 22
    user: user
    auth_method: password  # or key
```

3. **Run the playbook**:

```bash
# Show execution plan first
anthesis apply hello-world.yaml --plan

# Apply the playbook
anthesis apply hello-world.yaml --inventories inventory.yaml
```

> **Tip:** You can combine the inventory and playbook into a single file using YAML document separators (`---`). See the [Syntax Guide](syntax-guide.md#example-4-mixed-configuration-file) for details.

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

## Playbook Structure

Anthesis playbooks are written in YAML and define the desired state of your infrastructure.

### Basic Structure

```yaml
apiVersion: anthesis/v1          # Required: API version
kind: Playbook                   # Required: Must be "Playbook"
metadata:                        # Required: Playbook metadata
  name: my-playbook             # Required: Unique playbook name
  version: "1.0.0"              # Required: Semantic version
  description: "Description"    # Optional: Human-readable description

targets:                        # Required: List of target inventories
  - production
  - staging

steps:                          # Required: List of execution steps
  - name: step-name             # Optional: Step name for logging
    module: module-type         # Required: Module to execute (debug, file, package, service, shell)
    target: target-group        # Optional: Override target (defaults to playbook targets)
    depends_on:                 # Optional: List of step dependencies
      - previous-step
    when: condition             # Optional: Conditional execution
    register: variable_name     # Optional: Register result in a variable
    config:                     # Module-specific configuration
      key: value
```

### Step Dependencies

Steps can depend on other steps using `depends_on`:

```yaml
steps:
  - name: install-package
    module: package
    config:
      packages:
        - name: nginx

  - name: configure-service
    module: service
    depends_on:
      - install-package
    config:
      name: nginx
      state: started
```

### Variables

Anthesis supports variable substitution in playbooks:

```yaml
steps:
  - name: show-user
    module: debug
    config:
      message: "Creating user: {{ app_user }}"
  
  - name: create-directory
    module: file
    config:
      path: "/home/{{ app_user }}"
      state: directory
```

Variables can be defined in inventory files or passed via command line.

#### System Facts

Anthesis automatically collects system information (facts) from each host during playbook execution. These facts are available as variables:

```yaml
steps:
  - name: show-system-info
    module: debug
    config:
      message: "Host {{ facts.hostname }} runs {{ facts.os }} {{ facts.os_family }}"
  
  - name: conditional-task
    module: shell
    config:
      command: "apt update"
    when: "facts.os_family == 'Linux'"
```

**Available System Facts:**
- `hostname`: The system's hostname
- `os`: Operating system name (Linux, Windows, Darwin)
- `os_family`: OS family (Linux, Windows, Darwin, Unix)
- `os_version`: OS version string
- `architecture`: System architecture (x86_64, arm64, etc.)
- `kernel`: Kernel version
- `distribution`: Linux distribution name (Ubuntu, CentOS, etc.)
- `distribution_version`: Distribution version
- `cpu_count`: Number of CPU cores
- `memory_total`: Total system memory
- `disk_total`: Total disk space on root filesystem
- `ip_address`: Primary IP address
- `inventory_hostname`: Host ID from inventory
- `connection_type`: Connection protocol used (ssh, winrm, local)
- `user`: Username used for connection

Facts are available under two variable names:
- `facts`: Standard Anthesis variable name
- `host_{hostname}_facts`: Host-specific variable name

Facts collection happens automatically during playbook execution and requires no special configuration.

## Inventory Management

### Static Inventory

Define hosts directly in the inventory file:

```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: production
  description: "Production environment servers"

hosts:
  - hostname: web-01
    address: 192.168.1.10
    port: 22
    user: admin
    auth_method: key
    key_file: ~/.ssh/id_rsa
  - hostname: web-02
    address: 192.168.1.11
    port: 22
    user: admin
    auth_method: password
```

### Groups

Organize hosts into groups:

```yaml
groups:
  webservers:
    selector:
      - "role=web"
    vars:
      nginx_port: 80
  databases:
    selector:
      - "role=db"
    vars:
      db_port: 5432
```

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

### Web Server Setup

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: webserver-setup
  version: "1.0.0"
  description: Complete web server setup

targets:
  - production

steps:
  - name: update-system
    module: package
    config:
      update_cache: true

  - name: install-nginx
    module: package
    config:
      packages:
        - name: nginx
          state: present

  - name: configure-nginx
    module: file
    config:
      path: /etc/nginx/sites-available/default
      state: file
      content: |
        server {
            listen 80;
            server_name _;
            root /var/www/html;
            index index.html;
        }

  - name: enable-site
    module: file
    config:
      path: /etc/nginx/sites-enabled/default
      state: link
      source: /etc/nginx/sites-available/default

  - name: start-nginx
    module: service
    config:
      name: nginx
      state: started
      enabled: true
```

### Multi-Environment Deployment

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: app-deployment
  version: "1.0.0"

targets:
  - "{{ target_env }}"

steps:
  - name: deploy-app
    module: file
    config:
      path: /opt/myapp
      state: directory

  - name: copy-binary
    module: file
    config:
      path: /opt/myapp/myapp
      state: file
      source: ./build/myapp
      mode: "755"

  - name: create-service
    module: service
    config:
      name: myapp
      state: started
      exec: /opt/myapp/myapp
```

## Troubleshooting

### Common Issues

#### SSH Connection Failed

**Symptoms:** `Failed to connect to host`

**Solutions:**
- Verify SSH key permissions: `chmod 600 ~/.ssh/id_rsa`
- Check if SSH agent is running: `ssh-add -l`
- Test manual connection: `ssh user@host`

#### Module Not Found

**Symptoms:** `module 'xyz' not found`

**Solutions:**
- Check module name spelling
- Verify module is registered: `anthesis modules list`
- Update to latest version

#### Permission Denied

**Symptoms:** `Permission denied` during file operations

**Solutions:**
- Use correct user in inventory
- Check sudo requirements
- Verify file permissions

#### Playbook Validation Errors

**Symptoms:** `Invalid playbook structure`

**Solutions:**
- Validate YAML syntax
- Check required fields (apiVersion, kind, metadata.name, etc.)

### Debug Mode

Enable verbose logging for troubleshooting:

```bash
anthesis --verbose apply playbook.yaml
```

### Getting Help

```bash
# General help
anthesis --help

# Command-specific help
anthesis apply --help
anthesis inventories --help
```

### Logs and Debugging

Anthesis logs to stdout by default. For persistent logging:

```bash
anthesis apply playbook.yaml > anthesis.log 2>&1
```

Check the logs for detailed error information and execution flow.

---

For more advanced usage and module documentation, see the [Modules Guide](modules.md) and [API Documentation](api.md).</content>
<parameter name="filePath">USAGE.md