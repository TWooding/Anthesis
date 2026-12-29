# Modules

This document describes the built-in modules available in Anthesis. For general playbook and step syntax, see the [Syntax Guide](syntax/index.md).

## Available Modules

- [`debug`](modules/debug.md) -- log debug messages (`-v` / `log_level: debug`)
- [`file`](modules/file.md) -- manage files and directories
- [`stat`](modules/stat.md) -- inspect path metadata (read-only)
- [`edit`](modules/edit.md) -- make idempotent line and regex edits to text files
- [`copy`](modules/copy.md) -- copy files on the remote host (remote-to-remote)
- [`package`](modules/package.md) -- install/remove software packages
- [`service`](modules/service.md) -- manage system services
- [`shell`](modules/shell.md) -- execute shell commands
- [`transfer`](modules/transfer.md) -- copy files from host to remote machines
- [`user`](modules/user.md) -- manage user accounts
- [`group`](modules/group.md) -- manage user groups
- [`hostname`](modules/hostname.md) -- set the system hostname
- [`cron`](modules/cron.md) -- manage scheduled cron jobs
- [`firewall`](modules/firewall.md) -- manage cross-platform firewall rules
- [`sysctl`](modules/sysctl.md) -- manage Linux kernel parameters
- [`reboot`](modules/reboot.md) -- reboot a host and poll for recovery

## Cross-Platform Notes

- File paths are handled per-OS automatically.
- Permissions: full support on Unix/Linux/macOS; limited on Windows.
- Package names may differ across distributions (e.g., `apache2` on Debian vs `httpd` on RedHat).

## Best Practices

- Use `depends_on` to order steps with real dependencies.
- Use `backup: true` with the `edit` module when modifying critical configuration files.
- Set restrictive permissions (`600`) on sensitive files like private keys.
- Use `when` conditions to target platform-specific tasks.
- Only install packages from trusted sources.

## Error Handling

All modules return detailed error messages on failure. Use `--verbose` for extended diagnostics.  

```bash
anthesis apply playbook.yaml --verbose
```
