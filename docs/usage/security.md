# Security Considerations

## General Security Notes

- Use HTTPS in production.
- Upon first startup (or after a database reset), the web interface employs a setup wizard to interactively create the initial administrator account, ensuring no default or hardcoded credentials exist.
- All sensitive endpoints require authentication.
- Playbook YAML and cron expressions are validated before storage.

## Web Interface Security

The web interface includes several built-in security features to protect against common web vulnerabilities and brute-force attacks:

- **Security Headers**: Standard headers are injected to mitigate XSS (`X-XSS-Protection`), clickjacking (`X-Frame-Options: DENY`), MIME sniffing (`X-Content-Type-Options: nosniff`), and missing HTTPS (`Strict-Transport-Security`). A strict `Content-Security-Policy` and `Permissions-Policy` are enforced.
- **Role-Based Access Control (RBAC)**: All endpoints restrict actions based on user roles and specific permissions.
- **Account Lockout**: Failed login attempts are tracked per username *and* client IP. Exceeding the maximum attempts (default: 5) locks that username from that address for 15 minutes, with progressive exponential backoff (up to 1 hour). Other addresses are unaffected, so an attacker cannot lock a real user out. Combined with the per-IP rate limiter this bounds guessing per address; attacks spread over many IPs are limited by bcrypt and password strength.
- **Rate Limiting**: An IP-based sliding window rate limiter prevents API abuse.
- **Request Size Limiting**: Enforces a `MaxBodySize` to prevent denial-of-service (DoS) via excessively large payload submissions.
- **Password Policy**: New passwords must be at least 8 characters long and contain at least one uppercase letter, one lowercase letter, one digit, and one special character.
- **Cache Control**: Caching is strictly disabled (`no-store`, `no-cache`) on all authenticated pages to prevent sensitive data leakage.

## Unsafe Password Option (Web Inventory)

When a host is configured with password-based authentication from the web UI/API (`auth_method: "password"`), Anthesis persists host credentials so jobs can continue to run after restarts.

- Stored fields in `hosts`:
  - `ssh_password_enc` (AES-256-GCM encrypted SSH password)
  - `sudo_password_enc` (AES-256-GCM encrypted sudo password)
  - `ssh_jump` (jump-host passwords inside it are AES-256-GCM encrypted and never returned by the API)
- Encryption key source:
  - Derived from `security.credential_secret` (or `ANTHESIS_CREDENTIAL_SECRET`)
- Runtime behavior:
  - Credentials are decrypted Just-In-Time (JIT) in memory at the exact moment a connection to a host is established, avoiding prolonged in-memory exposure of plain-text secrets.
  - If `sudo_password` is omitted and `password` is set, Anthesis stores sudo as the same value as SSH password.
  - Sudo passwords are passed to `sudo -S` over stdin, never on the command line.
- Update behavior:
  - If a host update omits `password` and `sudo_password`, existing stored credentials are preserved — unless the connection target (ID, address, port, connector type or jump hosts) changed, in which case they are cleared and must be re-entered.
  - A jump host saved without a password keeps its stored one only if its host, port and user are unchanged.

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
