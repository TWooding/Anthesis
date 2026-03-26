# Reboot Module (`reboot`)

The Reboot module issues a reboot command to the target host and **always** waits for the host to fully reboot before proceeding.

## Behavior

- Issues a reboot command using the underlying connection (SSH, WinRM, or local connector) with privilege escalation.
- Supports Linux/macOS and Windows command lines.
- The module **always** performs the following:
  1. Records the host's current boot status (e.g., `/proc/sys/kernel/random/boot_id` on Linux, or `LastBootUpTime` on Windows).
  2. Issues the reboot command.
  3. Polls the host until it is reachable **and** the boot status has changed (ensuring it actually rebooted and isn't just a leftover connection).
  4. Times out after `wait_timeout` seconds (default 300).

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
- `force` (boolean, optional): Force immediate reboot where supported (`/f` on Windows, `systemctl reboot --force` on Linux).
- `wait_timeout` (integer, optional): Maximum time in seconds to wait for host recovery (default is 300 seconds).

## Notes

- The module does not guarantee recovered connection if the connector manager cannot re-establish the session after reboot, but it will attempt to verify readiness with a simple echo command.
- Use with caution in playbooks: a reboot in the middle of workflow can interrupt in-flight operations on the same host.
