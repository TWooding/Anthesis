# Web Dashboard & Management

Anthesis includes a powerful built-in **Web UI Server** to visualize, manage, and schedule configurations across your infrastructure.

## Starting the Web Server

You can initiate the Web UI by running the `anthesis web` command:

```bash
# Start web server on default port 8080
anthesis web

# Start web server on a custom port 3000
anthesis web --port 3000
```

By default, the web dashboard binds to port `8080` and creates an SQLite database at `~/.anthesis/anthesis.db`. Override with `--db <path>` or the `ANTHESIS_DB` environment variable (e.g., `/var/lib/anthesis/anthesis.db` in systemd setups).

## Features overview

### 1. Dashboard & Monitoring
View an overview of recent operations, hosts connected, applied playbooks, and general system health from a unified GUI console.

### 2. Scheduled Jobs & Automation
Through the web dashboard, you can automate playbook executions leveraging **Cron expressions**. Instead of manually executing `anthesis apply` or relying strictly on [Agent Mode](agent-mode.md), the internal job scheduler centrally coordinates automated pushes across fleets of servers.

### 3. Role-Based Access Control (RBAC)
The built-in SQLite database tracks user authentication and roles to ensure secure operations. Features include:
- **User Management**: Add, remove, and manage valid user sessions.
- **Roles & Permissions**: Fine-grained access control ensuring users only see/act on authorized segments (for example, `inventory.export` restricts YAML inventory backups to `admin` by default and can be granted to custom roles).
- **Inventory YAML Export**: Authorized users (`inventory.export`) can download a password-free `anthesis/v1` YAML backup of database-managed hosts and groups from the Inventory page (`GET /api/v1/inventory/export`) for backup or re-import.
- **Shared Playbooks**: Playbooks can be marked `private`, `shared` (visible in listings/detail views only to selected users or roles), or `global` (visible to all authenticated users). Note: direct `POST /api/v1/playbooks/:id/execute` and `/plan` calls currently block `private` playbooks owned by other users, while `shared` recipient filtering is enforced on playbook listing and detail endpoints.
- **Authentication**: Supports session-based authentication (`anthesis-session`) with CSRF protection, account lockout, and optional OAuth2/SSO login.

### 4. File Templates
The **Templates** page (`/manage/templates`) lets you define reusable file templates so playbooks keep the exact same `content_file` syntax in the Web UI, CLI, and Git Agent Mode:

- Templates have a unique relative name/path (such as `app.conf` or `templates/nginx/site.conf`), description, content, and `private`, `shared`, or `global` visibility with per-user/per-role sharing, mirroring playbook scoping.
- Reference a template from a `file` module step with `content_file: templates/nginx/site.conf` (no special prefix needed). Template content is rendered per host with Anthesis variables and secrets, just like inline `content`.
- Template management reuses playbook permissions (`playbook.read`, `playbook.write`, `playbook.update.*`, `playbook.delete.*`, `playbook.set_visibility`).
- Resolution is enforced per user at validation, plan, execute, and scheduled-job runtime via a read-only `io/fs.FS` snapshot; non-admin runs cannot read the controller OS filesystem even through templated `content_file` expressions.
- Templates are stored in SQLite; avoid embedding secrets directly in template content and use `{{ secrets.<name> }}` instead.
- API endpoints: `GET /api/v1/templates`, `GET/PUT/DELETE /api/v1/templates/:id`, and `POST /api/v1/templates`.

### 5. Encrypted Host Credential Storage
Anthesis encrypts stored host passwords at rest in SQLite using AES-256-GCM derived from `security.credential_secret` (`ANTHESIS_CREDENTIAL_SECRET`): SSH passwords (`ssh_password_enc`), sudo passwords (`sudo_password_enc`), and jump-host passwords inside `ssh_jump` are encrypted before saving and decrypted just-in-time when connecting. SSH private keys are referenced by filesystem path (`key_file`) rather than stored in the database.

- **At configuration time** (API/UI host create/update), Anthesis returns an explicit warning for `auth_method: "password"` so users are aware of unsafe password mode.
- This warning is shown where credentials are defined, not only at runtime behavior checks.

## Integration with Systemd
For production environments, the included `scripts/install-systemd.sh` helper automatically runs Anthesis in **Web Mode**, making it available upon boot using standard Linux service configurations.

For configuring integration with external databases or changing UI port definitions, refer to the `ANTHESIS_` prefix section inside the [Environment Variables Guide](environment-variables.md).
