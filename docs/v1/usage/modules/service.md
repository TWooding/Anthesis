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
    state: "started"                    # Required: started, stopped, restarted, reloaded, query
    enabled: true                       # Optional: Enable/disable service at boot
    handler: "systemd"                  # Optional: systemd, sysv, openrc, launchctl, windows (auto-detect if not specified)
    run_as: "username"                  # Optional: Run the service management command under a specific user context (systemd only)

```

Note: `run_as` here is specific to the service module — it targets
[systemd user units](https://wiki.archlinux.org/title/Systemd/User) for a
given user. For general identity/privilege on a step, use the
[`as` block](../syntax/playbook.md#privilege-and-escalation-as) instead.

## Handler Field

The `handler` field allows you to explicitly specify which service manager to use:

- `systemd`: Use systemd (most modern Linux distributions)
- `sysv`: Use SysV init (older Linux systems)
- `openrc`: Use OpenRC (Gentoo, Alpine Linux)
- `launchctl`: Use launchctl (macOS)
- `windows`: Use Windows Service Control Manager

If the `handler` field is not specified:
- **Linux**: Auto-detects in order `systemd` (`systemctl`), `sysv` (`service`), `openrc` (`rc-service`), falling back to `systemd` if none are detected
- **macOS**: Uses launchctl
- **Windows**: Uses Windows Service Control Manager

## States

- `started`: Start the service
- `stopped`: Stop the service
- `restarted`: Restart the service
- `reloaded`: Reload service configuration (restart if not supported)
- `query`: Check service status without changing anything (read-only)

## Registered Variables (Details)

Registered variables (via `register`) include the following fields:

| Field | Type | Description |
|-------|------|-------------|
| `service` | string | Service name |
| `state` | string | The requested state |
| `is_active` | bool | For `query`: current active state. For other states: whether the service was running **before** changes |
| `is_active_after` | bool | Whether the service is running **after** the state action (returned for non-`query` states only) |
| `is_enabled` | bool | For `query`: current enabled state. For other states: whether the service was enabled at boot **before** changes |
| `enabled` | *bool | The requested enabled state (`nil` if not specified) |
| `service_manager` | string | The detected or configured service manager (`systemd`, `sysv`, etc.) |

Use these with `register` + `when` for conditional logic:

```yaml
- name: check-if-running
  module: service
  register: svc_status
  config:
    name: myapp
    state: query

- name: wait-for-api
  module: shell
  when: "svc_status.is_active == true"
  config:
    command: "curl -sk https://localhost:6443/healthz"
```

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

# Query service status (read-only, no changes)
- name: check-if-running
  module: service
  register: svc_status
  config:
    name: myapp
    state: query

- name: start-if-not-running
  module: service
  when: "svc_status.is_active != true"
  config:
    name: myapp
    state: started

# Use query result to conditionally deploy
- name: deploy-only-if-running
  module: shell
  when: "svc_status.is_active == true"
  config:
    command: "kubectl apply -f /opt/myapp/deployment.yaml"
```