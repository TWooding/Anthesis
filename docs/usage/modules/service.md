# Service Module (`service`)

The Service module manages system services across different init systems and operating systems.

## Supported Service Managers

- **Linux**: systemd (default), SysV init, OpenRC
- **macOS**: launchctl
- **Windows**: Windows Service Control Manager (sc)

**Note**: On Linux, the module defaults to systemd as it's the most common modern init system. You can explicitly specify a different handler if needed.

## Configuration

```yaml
- name: manage-service
  module: service
  config:
    name: "nginx"                       # Required: Service name
    state: "started"                    # Required: started, stopped, restarted, reloaded
    enabled: true                       # Optional: Enable/disable service at boot
    handler: "systemd"                  # Optional: systemd, sysv, openrc, launchctl, windows (auto-detect if not specified)
    run_as: "username"                  # Optional: Run the service management command under a specific user context (systemd only)
    user: "username"                    # Optional: Alias for run_as
```

## Handler Field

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

## States

- `started`: Start the service
- `stopped`: Stop the service
- `restarted`: Restart the service
- `reloaded`: Reload service configuration (restart if not supported)

## SSH and Remote Execution

The Service module executes all commands through the connector system (SSH, WinRM, or local). Commands are executed in a login shell (`bash -l -c`) on Unix systems to ensure proper environment variables (PATH, etc.) are available, which is essential for systemctl and other service management commands to work correctly over SSH.

## Examples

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

# Manage a user-scoped systemd service
- name: ensure-user-server-service
  module: service
  config:
    name: server
    state: started
    handler: systemd
    run_as: myuser
```