# Hostname Module

The `hostname` module sets the machine's hostname. It is a cross-platform module that works on both Linux and Windows systems.

## Parameters

| Parameter | Required | Type | Description |
|-----------|----------|------|-------------|
| `name` | Yes | string | The desired hostname to set for the machine. |

## Supported Platforms

- **Linux**: Uses the `hostnamectl set-hostname` command. Escalation (root privileges) is typically required.
- **Windows**: Uses the `Rename-Computer` PowerShell cmdlet. A restart is usually required for the change to take full effect (use the `reboot` module).

## Examples

### Set hostname on Linux

```yaml
- name: Set Linux web server hostname
  module: hostname
  config:
    name: webserver-linux-01
```

### Set hostname on Windows

```yaml
- name: Set Windows database server hostname
  module: hostname
  config:
    name: DB-WIN-02

- name: Reboot Windows to apply hostname
  module: reboot
  config:
    message: "Rebooting to apply new hostname"
```

## Returns

The module returns the following details upon applying:

* `hostname`: The target hostname that was applied or verified.
