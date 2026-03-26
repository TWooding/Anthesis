# Modules

This document describes the built-in modules available in Anthesis. For general playbook and step syntax, see the [Syntax Guide](syntax-guide.md).

## Available Modules

- `debug` -- display messages and variables
- `file` -- manage files and directories
- `package` -- install/remove software packages
- `service` -- manage system services
- `shell` -- execute shell commands
- `transfer` -- copy files from host to remote machines
- `user` -- manage user accounts
- `group` -- manage user groups
- `cron` -- manage scheduled cron jobs
- `firewall` -- manage cross-platform firewall rules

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
    path: /etc/myapp/config.yml        # Required: File/directory path, supports wide glob patterns (e.g. /tmp/*.log)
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

#### Glob Pattern Support

The `path` field supports standard glob patterns to manage multiple files remotely at once:
- `*` - Matches any sequence of characters (except path separator)
- `?` - Matches any single character
- `[abc]` - Matches any character in the set
- `[a-z]` - Matches any character in the range

**Limitations with certain states:** 
- If using `state: absent` or updating `mode` / `owner`, the pattern matches existing resources gracefully. 
- You cannot define creation tasks (`state: present`, `state: file`, `state: directory`) on target patterns that do not resolve to existing locations (as it lacks an exact name to create). Attempts to "ensure exist" on unmatched glob patterns will just cleanly skip as "didn't match any files".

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

# Remove temporary files using glob patterns
- name: cleanup-temp-all
  module: file
  config:
    path: /tmp/*.tmp
    state: absent

# Update all config file permissions
- name: secure-configs
  module: file
  config:
    path: /etc/myapp/conf.d/*.conf
    mode: "0600"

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
    environment:                         # Optional: Environment variables
      PATH: "/usr/local/bin:$PATH"
    run_as: "www-data"                   # Optional: Run as different user (Unix only)
    changed_when: "stdout contains 'updated'" # Optional: Change reporting rule (always/never/expression)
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

### Group Module (`group`)

The Group module manages local user groups across different operating systems.

#### Configuration

```yaml
- name: ensure-group
  module: group
  config:
    name: "developers"               # Required: Group name
    state: present                   # Optional: present, absent (default: present)
    gid: 1001                        # Optional: Group ID (Unix/macOS only)
    system: false                    # Optional: Create a system group (Linux only)
    members:                         # Optional: List of usernames to manage
      - alice
      - bob
    append: false                    # Optional: Append to existing members (default: false)
```

#### Platform Support

- **Linux**: Full support using `groupadd`, `groupmod`, and `groupdel`.
- **macOS**: Full support using `dscl` and `dseditgroup`.
- **Windows**: Basic support for group creation and membership using `net localgroup`.

#### Examples

```yaml
# Create group (Linux/macOS)
- name: create-app-group
  module: group
  config:
    name: appgroup
    state: present
    gid: 1200

# Ensure group absent
- name: remove-app-group
  module: group
  config:
    name: appgroup
    state: absent

# Add members to existing group (append)
- name: add-interactive-users
  module: group
  config:
    name: developers
    state: present
    members:
      - alice
      - bob
    append: true
```

### Cron Module (`cron`)

The Cron module manages scheduled tasks. It uses native crontab on Unix/macOS and Scheduled Tasks (`schtasks`) on Windows.

#### Configuration

```yaml
- name: weekday-backup
  module: cron
  config:
    name: backup-job                 # Required: Unique name for the task
    state: present                   # Optional: present, absent (default: present)
    user: root                       # Optional: User to run the task as (Unix only)
    schedule: "0 2 * * 1-5"          # Optional: 5-field cron expression
    # Alternatively, specify fields individually:
    minute: "0"                      # Optional: 0-59
    hour: "2"                        # Optional: 0-23
    day: "*"                         # Optional: 1-31
    month: "*"                       # Optional: 1-12
    weekday: "1-5"                   # Optional: 0-6 (0 is Sunday)
    job: "/usr/local/bin/backup.sh"  # Required for state: present
```

#### Idempotency

On Unix systems, Anthesis adds a comment marker `# anthesis-cron-name=` to the crontab. This allows the module to identify, update, or remove its own entries without interfering with other cron jobs.

#### Examples

```yaml
# Add or update cron job
- name: schedule-daily-report
  module: cron
  config:
    name: daily-report
    state: present
    minute: "30"
    hour: "6"
    day: "*"
    month: "*"
    weekday: "*"
    job: "/opt/myapp/report.sh"

# Remove cron job
- name: remove-daily-report
  module: cron
  config:
    name: daily-report
    state: absent
```
### Firewall Module (`firewall`)

The Firewall module manages cross-platform firewall rules. It supports UFW, firewalld, and iptables on Linux, and `netsh advfirewall` on Windows.

#### Configuration

The module requires batch processing via the `rules` list, and optionally allows specifying the firewall backend at the configuration level.

```yaml
- name: manage-firewall
  module: firewall
  config:
    provider: ufw    # Optional: Force specific provider (ufw, firewalld, iptables)
    rules:
      - name: "HTTPS-Inbound"
        state: present
        action: allow
        port: "443"
        protocol: tcp
      - name: "Block-Bad-IP"
        state: present
        action: deny
        source: "1.2.3.4"
```

#### Configuration Parameters

- `provider`: Optional. Explicit provider for Linux (`ufw`, `firewalld`, `iptables`). Overrides automatic detection natively.
- `rules`: Required. List of firewall rules to apply.

#### Rule Parameters

- `name`: Required. Unique name for the rule.
- `state`: `present` (default) or `absent`.
- `action`: `allow`, `deny`, or `reject` (reject falls back to deny on UFW).
- `direction`: `in` (default) or `out`.
- `protocol`: `tcp`, `udp`, `icmp`, or `any` (default).
- `port`: Port number or range (e.g., "80", "1000-2000").
- `source`: Source IP or CIDR.
- `destination`: Destination IP or CIDR.
- `insert`: Boolean (`true` or `false` default). When true on iptables or ufw, forces the rule to be inserted at the top of the chain before other rules.

#### Linux Implementation

The module automatically detects the available firewall tool on Linux (if `provider` is omitted):
1. **UFW**: Preferred on Ubuntu/Debian. Rules are tagged with `anthesis-fw-name=<name>` in comments.
2. **firewalld**: Preferred on RHEL/CentOS/Fedora systems. Uses `--direct` rules mirroring iptables. 
3. **iptables**: Fallback if UFW and firewalld are not found. Rules use the `-m comment` module with the same naming convention.
#### Example: Pre-pending overrides

When using firewalls processing rules sequentially like `iptables` and `ufw`, where you might need to insert an `allow` rule **above** an existing catch-all `deny` or `drop` rule, simply add `insert: true` to the rule. By default, rules are appended at the bottom. Note: The `insert` parameter currently only impacts `iptables` and `ufw`. 
#### Examples

```yaml
# Batch update rules
- name: configure-firewall-baseline
  module: firewall
  config:
    provider: "firewalld"
    rules:
      - name: "Allow-SSH"
        action: allow
        port: "22"
      - name: "Allow-HTTP"
        action: allow
        port: "80"
      - name: "Deny-Telnet"
        action: deny
        port: "23"

# Remove a specific rule
- name: cleanup-firewall
  module: firewall
  config:
    rules:
      - name: "Old-Rule"
        state: absent
```
# Run as different user
- name: run-as-user
  module: shell
  config:
    command: "whoami"
    run_as: "www-data"

# Run command but report no change
- name: read-only-command
  module: shell
  config:
    command: "systemctl is-active nginx"
    changed_when: "never"

# Report changed based on command output
- name: run-migration
  module: shell
  config:
    command: "./migrate-db.sh"
    changed_when: "stdout contains 'applied migration'"
```

## Cross-Platform Notes

- File paths are handled per-OS automatically.
- Permissions: full support on Unix/Linux/macOS; limited on Windows.
- Package names may differ across distributions (e.g., `apache2` on Debian vs `httpd` on RedHat).

## Best Practices

- Use `depends_on` to order steps with real dependencies.
- Use `backup: true` when modifying critical configuration files.
- Set restrictive permissions (`600`) on sensitive files like private keys.
- Use `when` conditions to target platform-specific tasks.
- Only install packages from trusted sources.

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

All modules return detailed error messages on failure. Use `--verbose` for extended diagnostics.  

```bash
anthesis apply playbook.yaml --verbose
```
