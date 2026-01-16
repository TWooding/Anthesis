# SSH Connectivity and Remote Execution

This document describes how Anthesis handles SSH connectivity for remote infrastructure management.

> **Note**: SSH is one of several connectors supported by Anthesis. See [Connector Architecture](connector-architecture.md) for information about WinRM, local execution, and the overall connector system.

## SSH Connection Manager

Anthesis includes a sophisticated SSH connection manager that provides:

- **Connection Pooling**: Reuse SSH connections across multiple operations within a playbook run
- **Automatic Reconnection**: Handle connection failures gracefully
- **Multiple Authentication Methods**: Support for passwords, SSH keys, and SSH agent
- **Cross-Platform Support**: Works on Windows, macOS, and Linux
- **Security**: Implements best practices for SSH connectivity
- **Protocol Abstraction**: Implements the generic connector interface for seamless integration

## Configuration

### SSH Connection Configuration

```yaml
# In your inventory or connection configuration
connections:
  ssh:
    timeout: 30                    # Connection timeout in seconds
    keep_alive: 300               # Keep connections alive for 5 minutes
    retries: 3                    # Number of connection retries
    host_key_checking: false      # Disable strict host key checking (not recommended for production)
```

### Host Configuration

```yaml
# Individual host SSH configuration
hosts:
  - id: web-server-1
    address: "10.0.1.10"
    port: 22
    user: "ubuntu"
    connector_type: ssh  # Optional - SSH is default
    auth_method: ssh_key
    key_file: "~/.ssh/id_rsa"
```

**New in Connector Architecture**: The `connector_type` field allows you to specify which protocol to use. Set to `ssh` for SSH connectivity (this is the default if omitted).

## Authentication Methods

### 1. SSH Key Authentication (Recommended)

```yaml
hosts:
  - id: production-server
    address: "prod.example.com"
    user: "deploy"
    connector_type: ssh
    auth_method: ssh_key
    key_file: "/path/to/private/key"
```

### 2. SSH Agent Authentication

```yaml
hosts:
  - id: development-server
    address: "dev.example.com"
    user: "developer"
    connector_type: ssh
    auth_method: agent  # Use SSH agent for authentication
```

### 3. Password Authentication

Anthesis supports password authentication for SSH:

```yaml
# Explicitly providing a password (not recommended for production)
hosts:
  - id: legacy-server
    connector_type: ssh
    auth_method: password
    password: "your-password-here"  # Consider using environment variables
    address: "legacy.example.com"
    user: "admin"
    password: "secure_password"  # Not recommended - use vault integration in production
```

```yaml
# Option 2: Interactive password prompt (recommended)
hosts:
  secure-server:
    address: "secure.example.com"
    user: "admin"
    auth_method: "password"  # Will prompt for password at runtime
```

When using the interactive password prompt approach, Anthesis will:
1. Securely prompt for the password at runtime
2. Not store the password in any files
3. Use terminal masking to hide password input

This is the recommended approach for password authentication when SSH keys are not available.

## Connection Features

### Connection Pooling

Anthesis automatically manages SSH connections to improve performance:

```go
// Example: Connection manager reuses connections
conn1, err := connectionManager.Connect(ctx, config)
conn2, err := connectionManager.Connect(ctx, config) // Reuses conn1
```

### Persistent Connections

Connections are kept alive between operations to reduce overhead:

- Connections are pooled and reused for multiple operations
- Automatic cleanup of idle connections after the keep-alive timeout
- Connection health monitoring and automatic reconnection

### File Transfer

Anthesis supports secure file transfer using SCP:

```yaml
- name: deploy-application
  type: anthesis.io/file
  config:
    source: "/local/path/to/app.jar"
    path: "/opt/myapp/app.jar"
    mode: "644"
    # File will be transferred via SCP automatically
```

## Remote Command Execution

### Basic Command Execution

```go
// Internal API for executing commands
result, err := connection.ExecuteCommand(ctx, "systemctl status nginx")
```

### Command Results

Commands return detailed results:

```go
type CommandResult struct {
    ExitCode int           // Command exit code
    Stdout   string        // Standard output
    Stderr   string        // Standard error
    Duration time.Duration // Execution time
}
```

## Security Best Practices

### 1. Host Key Verification

Enable host key checking in production:

```yaml
ssh:
  host_key_checking: true
  known_hosts_file: "~/.ssh/known_hosts"
```

### 2. Use SSH Keys Instead of Passwords

Always prefer SSH key authentication:

```bash
# Generate SSH key pair
ssh-keygen -t ed25519 -C "anthesis@example.com"

# Copy public key to target server
ssh-copy-id -i ~/.ssh/id_ed25519.pub user@server
```

### 3. Limit SSH User Permissions

Create dedicated users for automation:

```bash
# On target server
sudo useradd -m -s /bin/bash anthesis-deploy
sudo usermod -aG sudo anthesis-deploy

# Add to sudoers with NOPASSWD for specific commands
echo "anthesis-deploy ALL=(ALL) NOPASSWD: /usr/bin/systemctl, /usr/bin/apt" | sudo tee /etc/sudoers.d/anthesis
```

### 4. Use SSH Agent Forwarding Carefully

Enable agent forwarding only when necessary:

```yaml
ssh:
  agent_forwarding: false  # Disable by default
```

## Connection Management

### Automatic Connection Cleanup

Anthesis automatically manages connection lifecycle:

```go
// Connections are automatically cleaned up
defer connectionManager.CloseAll()

// Or clean up idle connections periodically
go func() {
    ticker := time.NewTicker(5 * time.Minute)
    for range ticker.C {
        connectionManager.CleanupConnections()
    }
}()
```

### Connection Monitoring

Monitor connection health and retry failed operations:

```yaml
# Connection retry configuration
ssh:
  retries: 3
  retry_delay: 5s
  exponential_backoff: true
```

## Platform-Specific Considerations

### Linux/Unix Targets

Standard SSH configuration works for most Unix-like systems:

```yaml
hosts:
  linux-server:
    address: "linux.example.com"
    port: 22
    user: "ubuntu"
    ssh:
      private_key_path: "~/.ssh/id_rsa"
```

### macOS Targets

macOS systems work like Linux but may have different package managers:

```yaml
hosts:
  macos-server:
    address: "mac.example.com"
    port: 22
    user: "admin"
    ssh:
      private_key_path: "~/.ssh/id_rsa"
    metadata:
      platform: "darwin"
      package_manager: "brew"
```

## Troubleshooting

### Common SSH Issues

1. **Connection Refused**
   ```bash
   # Check if SSH service is running
   sudo systemctl status ssh
   
   # Check firewall rules
   sudo ufw status
   ```

2. **Permission Denied**
   ```bash
   # Check SSH key permissions
   chmod 600 ~/.ssh/id_rsa
   chmod 644 ~/.ssh/id_rsa.pub
   
   # Check authorized_keys on target
   chmod 700 ~/.ssh
   chmod 600 ~/.ssh/authorized_keys
   ```

3. **Host Key Verification Failed**
   ```bash
   # Remove old host key
   ssh-keygen -R hostname
   
   # Or disable host key checking (not recommended)
   ssh -o StrictHostKeyChecking=no user@hostname
   ```

### Debug Mode

Enable verbose SSH logging:

```bash
anthesis apply playbook.yaml --verbose
```

This will show detailed SSH connection information and command execution logs.

## Examples

### Basic SSH Playbook

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: ssh-example
  version: "1.0.0"

steps:
  - name: check-system-info
    module: debug
    targets: "{{ groups.linux }}"
    config:
      message: "Connecting via SSH to check system information"

  - name: update-package-cache
    module: package
    targets: "{{ groups.linux }}"
    config:
      packages: []
      update_cache: true

  - name: create-deployment-directory
    module: file
    targets: "{{ groups.linux }}"
    config:
      path: "/opt/deployment"
      state: directory
```
      state: directory
      mode: "755"
```

### Multi-Platform Playbook

```yaml
apiVersion: anthesis.io/v1
kind: Playbook
metadata:
  name: multi-platform-ssh
  version: "1.0.0"

steps:
  # Linux targets via SSH
  - name: setup-linux-servers
    module: package
    targets: "{{ groups.linux }}"
    config:
      packages:
        - name: htop
          state: present

  # macOS targets via SSH
  - name: setup-macos-servers
    module: package
    targets: "{{ groups.macos }}"
    config:
      packages:
        - name: wget
          state: present
```

This SSH connectivity system enables Anthesis to manage infrastructure across diverse environments securely and efficiently.
