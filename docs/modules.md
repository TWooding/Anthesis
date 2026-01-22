# Anthesis Modules Documentation

This document describes the built-in modules available in Anthesis for cross-platform infrastructure automation.

> **Quick Reference**: See [Syntax Guide](syntax-guide.md) for beginner-friendly examples and complete syntax reference.

## Module Basics

Every module follows this structure in your playbook:

```yaml
steps:
  - name: descriptive-name          # Optional: For logging
    module: module-name             # Required: Which module to use
    config:                         # Required: Module-specific options
      # Configuration options here
```

**Available modules:**
- `debug` - Display messages and variables
- `file` - Manage files and directories
- `package` - Install/remove software packages
- `service` - Manage system services
- `shell` - Execute shell commands
- `transfer` - Copy files from host to remote machines

## Core Modules

### Debug Module (`debug`)

The Debug module displays messages and configuration data for testing and debugging playbooks.

#### Configuration

```yaml
- name: debug-message
  module: debug
  config:
    message: "Hello World"  # Optional: Message to display
```

#### Examples

```yaml
# Simple debug message
- name: show-debug
  module: debug
  config:
    message: "Starting deployment"

# Debug with configuration data
- name: debug-config
  module: debug
  config:
    message: "Current configuration"
    debug_data: "{{ some_variable }}"
```

### File Module (`file`)

The File module handles file and directory operations across different operating systems.

#### Configuration

```yaml
- name: create-config-file
  module: file
  config:
    path: /etc/myapp/config.yml        # Required: File/directory path
    state: file                        # Required: present, absent, directory, file
    mode: "644"                        # Optional: File permissions (octal)
    owner: root                        # Optional: File owner (Unix only)
    group: root                        # Optional: File group (Unix only)
    content: "# Configuration content" # Optional: File content
    backup: true                       # Optional: Backup existing file
    recursive: true                    # Optional: Create parent directories
    force: false                       # Optional: Force overwrite
```

#### States

- `present` / `file`: Ensure file exists
- `directory`: Ensure directory exists
- `absent`: Remove file or directory

**Note:** To copy files from the local machine to remote machines, use the `transfer` module instead.

#### Examples

```yaml
# Create a directory
- name: create-app-directory
  module: file
  config:
    path: /opt/myapp
    state: directory
    mode: "755"

# Create a configuration file
- name: deploy-config
  module: file
  config:
    path: /etc/myapp/app.conf
    state: file
    mode: "644"
    content: |
      server_port=8080
      debug=false

# Remove temporary files
- name: cleanup-temp
  module: file
  config:
    path: /tmp/installation
    state: absent
    recursive: true
```

### Transfer Module (`transfer`)

The Transfer module copies files from the local host machine to remote target machines using secure protocols. It supports glob patterns for transferring multiple files at once.

#### Configuration

```yaml
- name: deploy-application
  module: transfer
  config:
    src: /local/path/to/file.txt       # Required: Source file path or glob pattern
    dest: /remote/path/to/file.txt     # Required: Destination path on remote
    mode: "644"                        # Optional: File permissions (octal)
    owner: "www-data"                  # Optional: File owner (Unix only)
    group: "www-data"                  # Optional: File group (Unix only)
    recursive: true                    # Optional: Apply permissions/ownership recursively
```

#### Glob Pattern Support

The `src` field supports standard glob patterns for matching multiple files:
- `*` - Matches any sequence of characters (except path separator)
- `?` - Matches any single character
- `[abc]` - Matches any character in the set
- `[a-z]` - Matches any character in the range

**Examples:**
- `src: ./configs/*.yaml` - All YAML files in configs directory
- `src: ./logs/app-*.log` - All log files starting with "app-"
- `src: ./files/data-[0-9].txt` - Files like data-0.txt, data-1.txt, etc.
- `src: ./dir/*` - All files in directory (non-recursive)

When multiple files match a pattern:
- Destination must be a directory (ending with `/`)
- Each file is copied with its original basename
- Permissions and ownership are applied to each file

#### Requirements

- Source files must exist on the host machine
- Currently supports SSH connections (SCP protocol)
- Destination directory must exist on remote machine (will be created if needed)
- For glob patterns with multiple matches, destination must end with `/`

#### Examples

```yaml
# Deploy single configuration file
- name: deploy-app-config
  module: transfer
  config:
    src: ./config/production.yml
    dest: /etc/myapp/config.yml
    mode: "644"

# Copy executable binary
- name: deploy-binary
  module: transfer
  config:
    src: ./build/myapp
    dest: /usr/local/bin/myapp
    mode: "755"

# Transfer file with ownership
- name: deploy-web-config
  module: transfer
  config:
    src: ./nginx.conf
    dest: /etc/nginx/sites-available/myapp
    mode: "644"
    owner: "root"
    group: "root"

# Transfer multiple files using glob pattern
- name: deploy-configs
  module: transfer
  config:
    src: ./configs/*.yaml
    dest: /etc/myapp/
    mode: "644"
    owner: "root"
    group: "root"

# Transfer all log files
- name: backup-logs
  module: transfer
  config:
    src: ./logs/app-*.log
    dest: /backup/logs/
    mode: "644"

# Transfer all files from directory
- name: deploy-static-files
  module: transfer
  config:
    src: ./static/*
    dest: /var/www/html/
    mode: "644"
    owner: "www-data"
    group: "www-data"

# Transfer specific pattern with recursive permissions
- name: deploy-data-files
  module: transfer
  config:
    src: ./data/file-[0-9]*.txt
    dest: /opt/app/data/
    mode: "640"
    recursive: true

```

### Package Module (`package`)

The Package module manages software packages across different package managers and operating systems.

#### Supported Package Managers

- **Linux**: apt (Debian/Ubuntu), yum/dnf (RedHat/CentOS/Fedora), pacman (Arch)
- **macOS**: Homebrew (brew)
- **Windows**: Chocolatey (choco), Windows Package Manager (winget)

#### Configuration

```yaml
- name: install-packages
  module: package
  targets: "all"
  config:
    packages:                           # Required: List of packages
      - name: "nginx"                   # Required: Package name
        state: "present"                # Required: present, absent, latest
        version: "1.18.0"               # Optional: Specific version
    update_cache: true                  # Optional: Update package cache
    allow_restart: false                # Optional: Allow system restart during installation
    package_manager: "auto"             # Optional: Force specific package manager
```

#### States

- `present`: Install package if not already installed
- `absent`: Remove package if installed
- `latest`: Install or upgrade to latest version

#### Examples

```yaml
# Install multiple packages
- name: install-dev-tools
  module: package
  config:
    packages:
      - name: git
        state: present
      - name: curl
        state: present
      - name: wget
        state: present
    update_cache: true

# Remove unwanted packages
- name: remove-unnecessary-packages
  module: package
  config:
    packages:
      - name: telnet
        state: absent
      - name: ftp
        state: absent
```

### Service Module (`service`)

The Service module manages system services across different init systems and operating systems.

#### Supported Service Managers

- **Linux**: systemd (default), SysV init, OpenRC
- **macOS**: launchctl
- **Windows**: Windows Service Control Manager (sc)

**Note**: On Linux, the module defaults to systemd as it's the most common modern init system. You can explicitly specify a different handler if needed.

#### Configuration

```yaml
- name: manage-service
  module: service
  config:
    name: "nginx"                       # Required: Service name
    state: "started"                    # Required: started, stopped, restarted, reloaded
    enabled: true                       # Optional: Enable/disable service at boot
    handler: "systemd"                  # Optional: systemd, sysv, openrc, launchctl, windows (auto-detect if not specified)
```

#### Handler Field

The `handler` field allows you to explicitly specify which service manager to use:

- `systemd`: Use systemd (most modern Linux distributions)
- `sysv`: Use SysV init (older Linux systems)
- `openrc`: Use OpenRC (Gentoo, Alpine Linux)
- `launchctl`: Use launchctl (macOS)
- `windows`: Use Windows Service Control Manager

If the `handler` field is not specified:
- **Linux**: Defaults to systemd, then attempts to auto-detect (sysv, openrc)
- **macOS**: Uses launchctl
- **Windows**: Uses Windows Service Control Manager

#### States

- `started`: Start the service
- `stopped`: Stop the service
- `restarted`: Restart the service
- `reloaded`: Reload service configuration (restart if not supported)

#### SSH and Remote Execution

The Service module executes all commands through the connector system (SSH, WinRM, or local). Commands are executed in a login shell (`bash -l -c`) on Unix systems to ensure proper environment variables (PATH, etc.) are available, which is essential for systemctl and other service management commands to work correctly over SSH.

#### Examples

```yaml
# Start and enable a service (auto-detect handler)
- name: start-web-server
  module: service
  config:
    name: nginx
    state: started
    enabled: true

# Explicitly use systemd
- name: start-web-server-systemd
  module: service
  config:
    name: nginx
    state: started
    enabled: true
    handler: systemd

# Use SysV init on older systems
- name: start-legacy-service
  module: service
  config:
    name: apache2
    state: started
    enabled: true
    handler: sysv

# Stop and disable a service
- name: stop-unnecessary-service
  module: service
  config:
    name: telnet
    state: stopped
    enabled: false

# Restart service to apply configuration
- name: restart-after-config
  module: service
  depends_on: [update-config]
  config:
    name: apache2
    state: restarted
```

### Shell Module (`shell`)

The Shell module executes shell commands on remote hosts.

#### Configuration

```yaml
- name: run-command
  module: shell
  targets: "webservers"
  config:
    command: "echo 'Hello World'"        # Required: Command to execute
    shell: "/bin/bash"                   # Optional: Shell to use for execution
    chdir: "/tmp"                        # Optional: Working directory
    creates: "/tmp/hello.txt"            # Optional: Skip if file exists
    removes: "/tmp/old.txt"              # Optional: Skip if file doesn't exist
    environment:                         # Optional: Environment variables
      PATH: "/usr/local/bin:$PATH"
    run_as: "www-data"                   # Optional: Run as different user (Unix only)
```

#### Examples

```yaml
# Run a simple command
- name: echo-message
  module: shell
  config:
    command: "echo 'Deployment completed'"

# Run command in specific directory
- name: run-in-directory
  module: shell
  config:
    command: "ls -la"
    chdir: "/var/www"

# Set environment variables
- name: run-with-env
  module: shell
  config:
    command: "echo $MY_VAR"
    environment:
      MY_VAR: "Hello from environment"

# Run as different user
- name: run-as-user
  module: shell
  config:
    command: "whoami"
    run_as: "www-data"

# Conditional execution based on file presence
- name: create-file-if-missing
  module: shell
  config:
    command: "touch /tmp/marker"
    creates: "/tmp/marker"
```

## Cross-Platform Considerations

### File Paths

Anthesis automatically handles path differences between operating systems:

```yaml
# Works on both Unix and Windows
- name: create-app-directory
  module: file
  config:
    path: "/opt/myapp"              # Unix: /opt/myapp, Windows: C:\opt\myapp
    state: directory
```

### Permissions

File permissions are handled differently across platforms:

- **Unix/Linux/macOS**: Full permission support (owner, group, mode)
- **Windows**: Limited permission support (basic read/write/execute)

```yaml
# Unix-style permissions
- name: set-unix-permissions
  module: file
  targets: "{{ groups.unix }}"
  config:
    path: "/etc/myapp/secret.key"
    mode: "600"                     # Owner read/write only
    owner: "myapp"
    group: "myapp"

# Cross-platform approach
- name: set-basic-permissions
  module: file
  config:
    path: "/etc/myapp/config.yml"
    mode: "644"                     # Read/write for owner, read for others
```

### Package Names

Package names may differ across distributions:

```yaml
# Distribution-specific packages
- name: install-web-server-debian
  module: package
  targets: "{{ groups.debian }}"
  config:
    name: apache2
    state: present

- name: install-web-server-redhat
  module: package
  targets: "{{ groups.redhat }}"
  config:
    name: httpd
    state: present
```

## Best Practices

### 1. Use Conditional Targeting

Target specific groups or platforms for platform-specific tasks:

```yaml
- name: install-linux-packages
  module: package
  targets: "{{ groups.linux }}"
  config:
    packages:
      - name: htop
        state: present
```

### 2. Handle Dependencies

Use the `depends_on` field to manage module dependencies:

```yaml
- name: install-web-server
  module: package
  config:
    name: nginx
    state: present

- name: configure-web-server
  module: file
  depends_on: [install-web-server]
  config:
    path: "/etc/nginx/nginx.conf"
    state: file
    content: "# Nginx configuration"

- name: start-web-server
  module: service
  depends_on: [configure-web-server]
  config:
    name: nginx
    state: started
    enabled: true
```

### 3. Use Backup for Critical Files

Always backup important configuration files:

```yaml
- name: update-ssh-config
  module: file
  config:
    path: "/etc/ssh/sshd_config"
    state: file
    backup: true
    content: "# Secure SSH configuration"
```

### 4. Validate Service States

Check service states before making changes:

```yaml
- name: restart-if-config-changed
  module: service
  config:
    name: nginx
    state: restarted
  when: "config_changed|bool"
```

## Security Considerations

### File Permissions

Always set appropriate permissions for sensitive files:

```yaml
- name: secure-private-key
  module: file
  config:
    path: "/etc/ssl/private/server.key"
    state: file
    mode: "600"               # Owner read/write only
    owner: "root"
    group: "root"
```

### Service Management

Be cautious when managing critical services:

```yaml
- name: secure-ssh-restart
  module: service
  config:
    name: ssh
    state: restarted
  # Only restart SSH if configuration is valid
  when: "ssh_config_valid|bool"
```

### Package Installation

Only install packages from trusted sources:

```yaml
- name: install-security-tools
  module: package
  config:
    packages:
      - name: fail2ban
        state: present
    update_cache: true
```

### User Module (`user`)

The User module manages user accounts across different operating systems. It can create, modify, and delete user accounts with various attributes.

#### Configuration

```yaml
- name: create-user
  module: user
  config:
    name: johndoe                      # Required: Username
    state: present                     # Optional: present, absent (default: present)
    uid: 1001                          # Optional: User ID
    gid: 1001                          # Optional: Primary group ID
    group: developers                  # Optional: Primary group name
    groups:                            # Optional: Supplementary groups
      - docker
      - sudo
    append: true                       # Optional: Append to groups (default: false)
    comment: "John Doe - Developer"    # Optional: User comment/GECOS field
    home: /home/johndoe                # Optional: Home directory path
    create_home: true                  # Optional: Create home directory
    shell: /bin/bash                   # Optional: Login shell
    password: "$6$..."                 # Optional: Encrypted password hash
    system: false                      # Optional: Create system user
    expires: 1735689600                # Optional: Account expiration (epoch)
    remove: true                       # Optional: Remove home on delete
    force: false                       # Optional: Force operations
    move_home: false                   # Optional: Move home directory
```

#### States

- `present`: Ensure user exists (create or modify)
- `absent`: Ensure user does not exist (delete)

#### Platform Support

- **Linux/Unix**: Full support using `useradd`, `usermod`, `userdel`
- **Windows**: Basic support using `net user` commands
- **Remote Execution**: Full SSH support for remote user management

#### Examples

##### Create a Basic User

```yaml
- name: create-developer
  module: user
  config:
    name: johndoe
    state: present
    comment: "John Doe - Developer"
    shell: /bin/bash
    create_home: true
```

##### Create User with Specific UID/GID

```yaml
- name: create-service-user
  module: user
  config:
    name: appuser
    state: present
    uid: 5000
    gid: 5000
    home: /opt/app
    shell: /bin/sh
    system: true
    create_home: true
```

##### Add User to Groups

```yaml
- name: add-user-to-groups
  module: user
  config:
    name: johndoe
    state: present
    groups:
      - docker
      - sudo
      - developers
    append: true  # Keep existing groups
```

##### Create User with Encrypted Password

```yaml
# Generate password hash:
# mkpasswd -m sha-512
# or: python -c 'import crypt; print(crypt.crypt("password", crypt.mksalt(crypt.METHOD_SHA512)))'

- name: create-user-with-password
  module: user
  config:
    name: webapp
    state: present
    password: "$6$rounds=656000$..."
    create_home: true
    shell: /bin/bash
```

##### Modify Existing User

```yaml
- name: update-user-shell
  module: user
  config:
    name: johndoe
    state: present
    shell: /bin/zsh
    home: /home/johndoe
    move_home: true  # Move existing home to new location
```

##### Remove User Account

```yaml
- name: remove-user
  module: user
  config:
    name: olduser
    state: absent
    remove: true  # Also remove home directory
    force: true   # Force removal even if user is logged in
```

##### Create System User for Application

```yaml
- name: create-app-user
  module: user
  config:
    name: myapp
    state: present
    system: true
    home: /opt/myapp
    shell: /bin/false
    create_home: true
    comment: "My Application Service User"
```

#### Security Considerations

1. **Password Hashes**: Always use pre-hashed passwords, never plain text
2. **System Users**: Set shell to `/bin/false` or `/usr/sbin/nologin` for service users
3. **Permissions**: Be careful with sudo/admin group membership
4. **Force Delete**: Use caution with `force: true` when deleting users

#### Return Values

The user module returns:

- `changed`: Boolean indicating if changes were made
- `user`: The username that was managed
- `state`: The desired state (present/absent)
- `host`: The target host ID

#### Error Handling

The module handles various error conditions:

- **Permission denied**: Insufficient privileges to manage users
- **User already exists**: When creating a user that already exists (skips)
- **User not found**: When modifying/deleting non-existent user (skips)
- **Invalid parameters**: UID conflicts, invalid shell paths, etc.

## Error Handling

Modules handle errors gracefully and provide detailed error messages:

- **File Module**: Reports permission errors, missing directories, invalid paths
- **Package Module**: Reports missing package managers, package not found, dependency conflicts
- **Service Module**: Reports service not found, permission denied, service manager issues
- **User Module**: Reports permission errors, user conflicts, invalid parameters

Use the `--verbose` flag to get detailed error information:

```bash
anthesis apply playbook.yaml --verbose
```
