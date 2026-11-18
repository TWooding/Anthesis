# Reboot Module (`reboot`)

The Reboot module issues a reboot command to the target host and polls for the host to return before proceeding.

## Behavior

- Issues a reboot command using the underlying connection (SSH, WinRM, or local connector) with privilege escalation.
- Supports Linux/macOS and Windows command lines.
- The module performs the following sequence:
  1. Attempts to record the host's current boot identifier (`/proc/sys/kernel/random/boot_id` or `uptime -s` on Unix, `LastBootUpTime` on Windows).
  2. Issues the reboot command via the active connection.
  3. Polls the host every 5 seconds using the boot-identifier command until the host responds and (when an initial boot identifier was obtained) the identifier has changed. If the initial boot identifier could not be determined, the first successful probe after shutdown marks the host recovered.
  4. Stops polling after `wait_timeout` seconds (default `300`). If the timeout expires before recovery is observed, the step still completes with `Changed: true` and `details.wait_status: "timed out waiting for host recovery"` rather than returning an error.

## Configuration

```yaml
- name: reboot-server
  module: reboot
  config:
    delay: 1              # optional, minutes until reboot (Linux/macOS)
    timeout: 90           # optional, seconds until reboot (Windows)
    message: "Planned reboot"
    force: true           # optional, true/false
    wait_timeout: 300     # optional; maximum seconds to wait (default 300)
```

## Fields

- `delay` (integer, optional): Minutes to delay the reboot on Unix systems.
- `timeout` (integer, optional): Seconds to wait before reboot on Windows; if `0`, uses `delay*60`.
- `message` (string, optional): Message shown to users (if supported by OS command).
- `force` (boolean, optional): Force immediate reboot where supported (`/f` on Windows, `shutdown -n` on Linux).
- `wait_timeout` (integer, optional): Maximum time in seconds to wait for host recovery (default is 300 seconds).

## Notes

- During recovery polling, the module re-runs the boot-status command directly over the host connection (SSH connections automatically attempt to reconnect closed sockets). Check `details.wait_status` (`"host recovered"` vs `"timed out waiting for host recovery"`) when subsequent steps require guaranteed host readiness.
- Use with caution in playbooks: a reboot in the middle of workflow can interrupt in-flight operations on the same host.
