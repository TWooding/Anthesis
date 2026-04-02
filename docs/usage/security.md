# Security Considerations

## General Security Notes

- Use HTTPS in production.
- Change the default credentials (`anthesis:anthesis`).
- All sensitive endpoints require authentication.
- Playbook YAML and cron expressions are validated before storage.

## Unsafe Password Option (Web Inventory)

When a host is configured with password-based authentication from the web UI/API (`auth_method: "password"`), Anthesis persists host credentials so jobs can continue to run after restarts.

- Stored fields in `hosts`:
  - `ssh_password_enc` (AES-256-GCM encrypted SSH password)
  - `ssh_password_hash` (bcrypt hash of SSH password)
  - `sudo_password_enc` (AES-256-GCM encrypted sudo password)
  - `sudo_password_hash` (bcrypt hash of sudo password)
- Encryption key source:
  - Derived from `web.session_secret` (same key material source used by the web service runtime)
- Runtime behavior:
  - Credentials are decrypted Just-In-Time (JIT) in memory at the exact moment a connection to a host is established, avoiding prolonged in-memory exposure of plain-text secrets.
  - If `sudo_password` is omitted and `password` is set, Anthesis stores sudo as the same value as SSH password.
- Update behavior:
  - If a host update omits `password` and `sudo_password`, existing stored credentials are preserved.

Security caveat: this mode is still considered unsafe compared to SSH keys or external secret managers, because the service decrypts credentials at runtime.

## Local Connector Security

- `security.disallow_local` (default: `false`)
  - When set to `true`, prevents any execution path that resolves to the local machine, regardless of connector type.
  - Blocks:
    - target `localhost`
    - target `127.0.0.1` / `::1`
    - host entries whose ID or address resolves to the local hostname or local interface IPs
    - `connector_type: local`
  - Adds a defense-in-depth policy: for remote users attempting `hostname` or local IP targeting via SSH.

## User Module Security Considerations

1. **Password Hashes**: Always use pre-hashed passwords, never plain text
2. **System Users**: Set shell to `/bin/false` or `/usr/sbin/nologin` for service users
3. **Permissions**: Be careful with sudo/admin group membership
4. **Force Delete**: Use caution with `force: true` when deleting users
