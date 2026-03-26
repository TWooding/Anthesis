# Syntax Guide

Complete reference for Anthesis playbook and inventory syntax.

## Playbook Syntax

### Minimal Playbook

The absolute minimum you need for a working playbook:

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: my-first-playbook
  version: "1.0.0"

targets:
  - my-inventory

steps:
  - name: say-hello
    module: debug
    config:
      message: "Hello World!"
```

**Required fields:**
- `apiVersion`: Must be `anthesis/v1`
- `kind`: Must be `Playbook`
- `metadata.name`: Unique playbook name
- `metadata.version`: Semantic version string (quoted)
- `targets`: List of inventory names, hostnames, or group names
- `steps`: List of tasks to execute

### Complete Playbook Structure

```yaml
apiVersion: anthesis/v1              # Always "anthesis/v1"
kind: Playbook                       # Always "Playbook"

metadata:
  name: playbook-name                # Lowercase, hyphens allowed
  version: "1.0.0"                   # Must be quoted
  description: "What this does"      # Required for documentation

vars:                                # Optional: Playbook-level variables
  app_user: "appuser"
  app_port: 8080
  environment: "production"

parallel: 10                         # Optional: Max concurrent hosts (default: 0 = unlimited)

targets:                             # Which inventories, hosts, or groups to target
  - production                       # Can list multiple
  - staging

steps:                               # Tasks to execute
  - name: step-1                     # Descriptive name
    module: file                     # Which module to use
    config:                          # Module-specific settings
      path: /etc/myapp
      state: directory

  - name: step-2
    module: package
    depends_on:                      # Wait for these steps first
      - step-1
    when: "facts.os == 'Linux'"      # Conditional execution
    config:
      packages:
        - name: nginx
          state: present
```

### Step Syntax

Each step in a playbook follows this structure:

```yaml
- name: descriptive-step-name        # Optional: For logging/debugging
  module: module-name                # Required: debug, file, package, service, shell, transfer
  depends_on:                        # Optional: Dependencies
    - previous-step-name
    - another-step
  when: "condition"                  # Optional: Run only if true
  register: result_variable          # Optional: Save result to variable
  config:                            # Required: Module configuration
    # Module-specific options here
```

**Field explanations:**

- `name`: Human-readable identifier for the step
- `module`: One of: `debug`, `file`, `package`, `service`, `shell`, `transfer`
- `depends_on`: List of step names that must complete first
- `when`: Condition string (e.g., `"facts.os == 'Linux'"`)
- `register`: Variable name to store the step's result
- `config`: Configuration specific to the chosen module

## Inventory Syntax

### Minimal Inventory

```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: my-inventory
  description: "My inventory description"

hosts:
  - hostname: server1
    address: 192.168.1.10
    user: admin
```

**Required fields:**
- `apiVersion`: Must be `anthesis/v1`
- `kind`: Must be `Inventory`
- `metadata.name`: Unique name for this inventory
- `metadata.description`: Description of this inventory
- `hosts`: List of hosts
- `hosts[].hostname`: Unique identifier for the host
- `hosts[].address`: IP address or hostname
- `hosts[].user`: SSH/WinRM username

### Complete Inventory Structure

```yaml
apiVersion: anthesis/v1
kind: Inventory

metadata:
  name: production-env               # Inventory name
  description: "Prod servers"        # Required: Description
  version: "1.0.0"                   # Optional
  labels:                            # Optional: For filtering
    environment: production
    team: platform

hosts:
  - hostname: web-01                       # Unique host ID
    address: 192.168.1.10            # IP or hostname
    port: 22                         # SSH port (default: 22)
    user: admin                      # Username for connection
    connector_type: ssh              # ssh, winrm, or local
    auth_method: ssh_key             # ssh_key, password, or agent
    key_file: ~/.ssh/id_rsa          # Path to SSH key
    groups:                          # Optional: Host groups
      - webservers
      - production
    metadata:                        # Optional: Custom data
      datacenter: us-east-1
      role: web

groups:
  webservers:                        # Group name
    selector:                        # Match hosts by criteria (array of strings)
      - "role=web"
    vars:                            # Group variables
      nginx_port: 80
      ssl_enabled: true
```

### Selector Syntax

Selectors allow inventory authors to dynamically include hosts in a group based on
arbitrary host attributes rather than hard‑coding a list of hostnames. The value of
`selector` is always an **array of strings**; a host that matches *any* selector is
added to the group (selectors are ORed).

Each selector string has the form `key=value` or `key!=value` and is trimmed of
whitespace before parsing. Supported keys include:

- `id`, `address`, `user`, `auth_method` – direct comparisons against the corres‑
  ponding `Host` field.
- `group` – tests membership in another group (`group=production` matches hosts
  already assigned to the `production` group).
- Any entry present in the host's `tags` or `metadata` maps. This makes it easy
  to drive grouping from custom fields such as `role`, `datacenter`, `env`, etc.

Examples:
```yaml
groups:
  webservers:
    selector:
      - "role=web"          # match hosts tagged role:web
      - "env!=dev"          # exclude development hosts
      - "group=production"  # also include any hosts manually placed in pro‑
                              # duction
```

> 
> **Note:** only two operators are currently supported (`=` and `!=`). Future
> releases may add `in`, `notin`, or boolean logic, but existing selectors will
> continue to work unchanged.

Selectors are processed during inventory loading (see
`internal/inventory/inventory.go`), so they automatically expand once hosts are
added or when inventories are merged together.

### Host Connection Types

**SSH Connection (Linux/macOS):**
```yaml
hosts:
  - hostname: linux-server
    address: 10.0.1.10
    port: 22
    user: ubuntu
    connector_type: ssh              # Default
    auth_method: ssh_key             # Recommended
    key_file: ~/.ssh/id_rsa
```

**Password Authentication:**
```yaml
hosts:
  - hostname: legacy-server
    address: 10.0.1.20
    user: admin
    connector_type: ssh
    auth_method: password
    password: "your-password"        # Not recommended for production
```

**WinRM Connection (Windows):**
```yaml
hosts:
  - hostname: windows-server
    address: 10.0.1.30
    port: 5986
    user: Administrator
    connector_type: winrm
    password: "windows-password"
    metadata:
      winrm_use_https: "true"
      winrm_insecure: "false"
```

**Local Execution:**
```yaml
hosts:
  - hostname: localhost
    address: 127.0.0.1
    connector_type: local
```

### Host Range Syntax

> **Note:** This is an **Anthesis-specific extension** to YAML. Standard YAML parsers may treat these strings as literals. Anthesis explicitly parses and expands this syntax during the inventory loading process.

Anthesis supports range syntax for defining multiple hosts with sequential IDs. This is useful for managing large numbers of similar servers.

**Basic Range:**
```yaml
hosts:
  - hostname: server-[01..05]
    user: admin
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa
```

This expands to 5 hosts: `server-01`, `server-02`, `server-03`, `server-04`, `server-05`.

```

**Important Notes:**
- Use leading zeros (e.g., `[01..99]`) for proper padding and sorting
- Ranges are expanded at load time, creating individual host entries
- Connection attempts try hostname first, then fallback to address if specified
- Unreachable hosts in a range are skipped with logging, execution continues with available hosts

**Examples:**
```yaml
# Expands to: db-01, db-02, ..., db-99
hosts:
  - hostname: db-[01..99]
    user: admin

# Range with explicit address (useful if DNS resolves hostnames)
hosts:
  - hostname: single-server-[01..05]
    address: 192.168.1.100
    user: admin
```

## Module Configuration

Brief syntax for each module is shown below. See [Modules](modules.md) for full configuration options, platform support, and examples.

### debug Module

Display messages and variables.

```yaml
- name: show-message
  module: debug
  config:
    message: "Hello World!"          # Text to display

- name: show-variable
  module: debug
  config:
    message: "OS is {{ facts.os }}"  # Use variables
```

### file Module

Manage files and directories.

```yaml
# Create a directory
- name: create-dir
  module: file
  config:
    path: /opt/myapp                 # Required: Full path
    state: directory                 # directory, file, absent, link, hard
    mode: "755"                      # Optional: Permissions (quoted)
    owner: root                      # Optional: Owner (Unix only)
    group: root                      # Optional: Group (Unix only)

# Create a file with content
- name: create-config
  module: file
  config:
    path: /etc/myapp/config.ini
    state: file
    mode: "644"
    content: |
      [server]
      port=8080
      debug=false

# Delete a file or directory
- name: cleanup
  module: file
  config:
    path: /tmp/old-files
    state: absent
    recursive: true                  # For directories

# Create a symbolic link
- name: link-config
  module: file
  config:
    path: /etc/myapp/config.yml
    state: link
    src: /etc/myapp/releases/config-v2.yml  # Required for link/hard

# Create a hard link
- name: link-binary
  module: file
  config:
    path: /usr/local/bin/myapp
    state: hard
    src: /opt/myapp/bin/myapp
    force: true
```

**State options:**
- `file`: Ensure file exists
- `directory`: Ensure directory exists
- `absent`: Remove file/directory
- `link`: Ensure symbolic link points to `src`
- `hard`: Ensure hard link points to `src`

### transfer Module

Copy files from local host to remote machines. Supports glob patterns.

```yaml
# Single file
- name: deploy-config
  module: transfer
  config:
    src: ./config/production.yml
    dest: /etc/myapp/config.yml
    mode: "644"

# Multiple files via glob
- name: deploy-all-configs
  module: transfer
  config:
    src: ./configs/*.yaml
    dest: /etc/myapp/               # Must end with / for multiple files
    mode: "644"
    owner: "root"
    group: "root"
```

Glob patterns: `*` (any chars), `?` (single char), `[abc]` (set). When multiple files match, `dest` must end with `/`.

Source files must exist on the host machine. Currently supports SSH (SCP).

### package Module

Install and manage software packages.

```yaml
# Install packages
- name: install-nginx
  module: package
  config:
    packages:
      - name: nginx                  # Package name
        state: present               # present, absent, latest

# Install multiple packages
- name: install-tools
  module: package
  config:
    packages:
      - name: git
        state: present
      - name: curl
        state: present
      - name: vim
        state: latest

# Remove a package
- name: remove-telnet
  module: package
  config:
    packages:
      - name: telnet
        state: absent

# Update package cache first (Linux)
- name: update-system
  module: package
  config:
    update_cache: true               # Update apt/yum cache
    packages: []                     # Empty list = just update cache
```

**State options:**
- `present`: Install if not present
- `absent`: Remove if installed
- `latest`: Install or upgrade to latest version

### service Module

Manage system services.

```yaml
# Start and enable a service
- name: start-nginx
  module: service
  config:
    name: nginx                      # Service name
    state: started                   # started, stopped, restarted
    enabled: true                    # Start on boot

# Stop and disable a service
- name: stop-telnet
  module: service
  config:
    name: telnet
    state: stopped
    enabled: false

# Restart a service
- name: restart-apache
  module: service
  config:
    name: apache2
    state: restarted

# Explicitly specify service handler
- name: manage-service
  module: service
  config:
    name: myapp
    state: started
    handler: systemd                 # systemd, sysv, openrc, launchctl
```

**State options:**
- `started`: Ensure service is running
- `stopped`: Ensure service is stopped
- `restarted`: Restart the service
- `reloaded`: Reload configuration (restart if unavailable)

### shell Module

Execute shell commands.

```yaml
# Run a simple command
- name: check-disk
  module: shell
  config:
    command: "df -h"                 # Command to execute

# Run with specific shell
- name: run-script
  module: shell
  config:
    command: "echo $HOME"
    shell: /bin/bash                 # Optional: Shell to use

# Save command output
- name: get-hostname
  module: shell
  register: hostname_result          # Save result
  config:
    command: "hostname"
```

## Variables and Facts

### Playbook Variables

Define variables in the playbook's `vars` section:

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: my-playbook
  version: "1.0.0"
  description: "Example with variables"

vars:
  app_user: "appuser"
  app_port: 8080
  install_path: "/opt/myapp"

targets:
  - production

steps:
  - name: show-variable
    module: debug
    config:
      message: "User is {{ app_user }} on port {{ app_port }}"

  - name: create-user-dir
    module: file
    config:
      path: "{{ install_path }}"
      state: directory
```

### Registered Variables

You can save step results using `register` and access them in subsequent steps:

```yaml
steps:
  - name: get-hostname
    module: shell
    register: hostname_result
    config:
      command: "hostname"

  - name: show-hostname
    module: debug
    config:
      message: "Hostname is {{ hostname_result.stdout }}"
```

**Register Result Structure:**

Registered variables contain the following fields:
- `{{ variable.stdout }}` - Standard output from the command
- `{{ variable.stderr }}` - Standard error output
- `{{ variable.exit_code }}` - Command exit code (0 = success)
- `{{ variable.changed }}` - Boolean indicating if step made changes

### Using Variables

Variables use `{{ variable_name }}` syntax and can come from:
1. Playbook `vars` section
2. Inventory group variables
3. Inventory host variables
4. Registered step results
5. System facts

### System Facts

Facts are automatically collected from each host:

```yaml
steps:
  - name: show-system-info
    module: debug
    config:
      message: "{{ facts.hostname }} runs {{ facts.os }}"

  - name: linux-only-task
    module: package
    when: "facts.os_family == 'Linux'"
    config:
      packages:
        - name: apt-transport-https
```

**Available facts:**
- `facts.hostname`: The system's hostname
- `facts.os`: Operating system name (Linux, Windows, Darwin)
- `facts.os_family`: OS family (Linux, Windows, Darwin, Unix)
- `facts.os_version`: OS version string
- `facts.architecture`: System architecture (x86_64, arm64, etc.)
- `facts.kernel`: Kernel version
- `facts.distribution`: Linux distribution name (Ubuntu, CentOS, etc.)
- `facts.distribution_version`: Distribution version
- `facts.cpu_count`: Number of CPU cores
- `facts.memory_total`: Total system memory
- `facts.disk_total`: Total disk space on root filesystem
- `facts.ip_address`: Primary IP address
- `facts.inventory_hostname`: Host ID from inventory
- `facts.connection_type`: Connection protocol used (ssh, winrm, local)
- `facts.user`: Username used for connection

### Conditional Execution

Use `when` to run steps conditionally.

**Supported Operators:**
- Comparison: `==`, `!=`, `>`, `<`, `>=`, `<=`
- Strings: `contains` (e.g., `facts.os contains 'Lin'`)
- Logic: `&&` (AND), `||` (OR)
- Parentheses: `( ... )` for grouping

```yaml
steps:
  # Run only on Linux
  - name: install-apt-package
    module: package
    when: "facts.os == 'Linux'"
    config:
      packages:
        - name: nginx

  # Run only on Ubuntu
  - name: ubuntu-specific
    module: shell
    when: "facts.distribution == 'Ubuntu'"
    config:
      command: "apt update"

  # Check multiple conditions
  - name: prod-linux
    module: service
    when: "facts.os == 'Linux' && facts.environment == 'production'"
    config:
      name: nginx
      state: started
```

## Complete Examples

### Example 1: Web Server Setup

**Playbook** (`webserver.yaml`):
```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: webserver-setup
  version: "1.0.0"
  description: Install and configure NGINX web server

targets:
  - production

steps:
  - name: install-nginx
    module: package
    config:
      packages:
        - name: nginx
          state: present

  - name: create-web-root
    module: file
    depends_on:
      - install-nginx
    config:
      path: /var/www/html
      state: directory
      mode: "755"

  - name: deploy-index-page
    module: file
    config:
      path: /var/www/html/index.html
      state: file
      mode: "644"
      content: |
        <html>
        <head><title>Welcome</title></head>
        <body><h1>Hello from Anthesis!</h1></body>
        </html>

  - name: start-nginx
    module: service
    depends_on:
      - install-nginx
    config:
      name: nginx
      state: started
      enabled: true
```

**Inventory** (`inventory.yaml`):
```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: production
  description: "Production web servers"

hosts:
  - hostname: web-01
    address: 192.168.1.10
    user: ubuntu
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa
    groups:
      - webservers

groups:
  webservers:
    vars:
      nginx_port: 80
```

**Run it:**
```bash
# Preview changes
anthesis plan webserver.yaml --inventories inventory.yaml

# Apply
anthesis apply webserver.yaml --inventories inventory.yaml
```

### Example 2: Multi-Server Application

**Playbook** (`app.yaml`):
```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: app-deployment
  version: "1.0.0"

targets:
  - production

steps:
  - name: create-app-directory
    module: file
    config:
      path: /opt/myapp
      state: directory
      mode: "755"

  - name: install-dependencies
    module: package
    config:
      packages:
        - name: python3
          state: present
        - name: python3-pip
          state: present

  - name: create-app-user
    module: user
    config:
      name: myapp
      state: present
      shell: /bin/false

  - name: deploy-app-config
    module: file
    config:
      path: /opt/myapp/config.json
      state: file
      mode: "640"
      owner: myapp
      content: |
        {
          "port": 8080,
          "database": "postgresql://localhost/myapp"
        }

  - name: start-app-service
    module: service
    depends_on:
      - create-app-directory
      - install-dependencies
    config:
      name: myapp
      state: started
      enabled: true
```

### Example 3: Cross-Platform Setup

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: cross-platform
  version: "1.0.0"

targets:
  - mixed-env

steps:
  # Linux-specific tasks
  - name: install-linux-tools
    module: package
    when: "facts.os_family == 'Linux'"
    config:
      packages:
        - name: htop
        - name: vim

  # macOS-specific tasks
  - name: install-macos-tools
    module: package
    when: "facts.os == 'Darwin'"
    config:
      packages:
        - name: wget

  # Windows-specific tasks
  - name: install-windows-tools
    module: package
    when: "facts.os == 'Windows'"
    config:
      packages:
        - name: git

  # Cross-platform task
  - name: create-shared-directory
    module: file
    config:
      path: /opt/shared
      state: directory
```

## Quick Reference

### Command Cheat Sheet

See [Usage Guide](usage.md#command-reference) for the complete command reference.

### File Structure

```
myproject/
├── playbook.yaml        # Your playbook
├── inventory.yaml       # Your inventory
└── files/              # Files to deploy
    └── config.ini
```

### Common Patterns

**Update and install:**
```yaml
- name: update-cache
  module: package
  config:
    update_cache: true
    packages: []

- name: install-package
  module: package
  depends_on: [update-cache]
  config:
    packages:
      - name: nginx
```

**Install, configure, start:**
```yaml
- name: install
  module: package
  config:
    packages:
      - name: nginx

- name: configure
  module: file
  depends_on: [install]
  config:
    path: /etc/nginx/nginx.conf
    state: file
    content: "..."

- name: start
  module: service
  depends_on: [configure]
  config:
    name: nginx
    state: restarted
```

### Example 4: Mixed Configuration File

Anthesis supports defining both inventories and playbooks in a single YAML file using document separators. This is useful for self-contained automation scripts.

**Mixed File** (`deploy.yaml`):
```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: local-inventory
  version: "1.0.0"
  description: "Local test inventory"

hosts:
  - hostname: localhost
    address: 127.0.0.1
    port: 22
    user: test
    connector_type: local
    groups:
     - test

groups:
  test:
    vars:
      env: test_env

---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: deploy-playbook
  version: "1.0.0"
  description: Deploy application

targets:
  - test

parallel: 2

steps:
  - name: debug
    module: debug
    config:
      message: "Deploying to {{ env }}"
```

**Run the mixed file:**
```bash
anthesis apply deploy.yaml
```

This loads the inventory and executes the playbook from the same file.

## Next Steps

- [Modules](modules.md) -- full module reference
- [Usage Guide](usage.md) -- CLI commands
- [examples/](../../examples/) -- sample playbooks
