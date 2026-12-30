# Web API

The Anthesis Web API follows RESTful conventions and uses JSON for request and response payloads. All endpoints are prefixed with `/api/v1`.

## Authentication & CSRF Protection

Most API endpoints require session-based authentication (`anthesis-session` cookie), and **every state-changing request** (`POST`, `PUT`, `DELETE`) requires a valid CSRF token:

- HTML form posts include `_csrf=<token>` (rendered as `<input type="hidden" name="_csrf" value="...">` on `/setup`, `/login`, and management pages).
- JSON and multipart API calls send the token in the `X-CSRF-TOKEN` request header (or `?\_csrf=` query / `_csrf` form field). Missing or mismatched tokens fail with plain-text `400 Bad Request` (`CSRF token mismatch`).

### Initial Setup

No default user accounts exist on a fresh database (or after `/api/v1/database/reset`). Until at least one `admin` user exists, requests redirect to `GET /setup`. Submit `POST /setup` (`application/x-www-form-urlencoded` with `username`, `password`, `confirm_password`, and `_csrf`) to create the initial administrator account.

### Login

**Endpoint:** `POST /login`

**Content-Type:** `application/x-www-form-urlencoded`

**Request Body:**
```
username=<admin-user>&password=<password>&_csrf=<csrf-token>
```

**Response:** Redirects to `/` on success, or re-renders `/login` with an error message on failure. Rate-limited per IP (10 requests per 15 minutes) with progressive per-username+IP lockout.

### Logout

**Endpoint:** `POST /logout` (requires `_csrf` or `X-CSRF-TOKEN`)

**Response:** Clears the session and redirects to `/login`.

---

## API Base URL

All API endpoints are prefixed with `/api/v1` (e.g., `http://localhost:8080/api/v1/playbooks`).

---

## API Endpoints

### Health Check

Check the health status of the Anthesis web service.

**Endpoint:** `GET /api/v1/health`

**Authentication:** None required

**Response:**
```json
{
  "status": "healthy",
  "service": "anthesis-web"
}
```

**Status Codes:**
- `200 OK` - Service is healthy

---

### Dashboard Statistics

Retrieve system-wide statistics for the dashboard.

**Endpoint:** `GET /api/v1/stats`

**Authentication:** Required

**Response:**
```json
{
  "stats": {
    "playbooks": 5,
    "hosts": 12,
    "executions": 48,
    "jobs": 3,
    "health": "Good"
  }
}
```

**Fields:**
- `playbooks` (integer) - Total number of playbooks
- `hosts` (integer) - Total number of managed hosts (YAML + Database)
- `executions` (integer) - Total number of playbook executions
- `jobs` (integer) - Total number of scheduled jobs
- `health` (string) - System health status: `"Good"`, `"Degraded"`, `"Down"`, `"Checking..."`, `"No Hosts"`, `"Unknown"`, or `"Critical"`

**Status Codes:**
- `200 OK` - Statistics retrieved successfully
- `401 Unauthorized` - Authentication required

---

## Playbooks

Manage infrastructure automation playbooks.

### List Playbooks

Retrieve a list of all playbooks.

**Endpoint:** `GET /api/v1/playbooks`

**Authentication:** Required

**Response:**
```json
[
  {
    "id": 1,
    "name": "webserver-setup",
    "description": "Setup web servers with NGINX",
    "visibility": "global",
    "owner_name": "admin"
  },
  {
    "id": 2,
    "name": "database-backup",
    "description": "Automated database backup",
    "visibility": "shared",
    "owner_name": "operator"
  }
]
```

**Status Codes:**
- `200 OK` - Playbooks retrieved successfully
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

---

### Get Playbook

Retrieve a specific playbook by ID.

**Endpoint:** `GET /api/v1/playbooks/:id`

**Authentication:** Required

**URL Parameters:**
- `id` (integer) - Playbook ID

**Response:**
```json
{
  "id": "1",
  "name": "webserver-setup",
  "description": "Setup web servers with NGINX",
  "content": "apiVersion: anthesis/v1\nkind: Playbook\nmetadata:\n  name: webserver-setup\n...",
  "visibility": "shared",
  "owner_id": 3,
  "owner_name": "admin",
  "shared_users": ["alice", "bob"],
  "shared_roles": ["operator"],
  "created_at": "2026-01-10 10:30:00",
  "updated_at": "2026-01-12 15:45:00"
}
```

**Status Codes:**
- `200 OK` - Playbook retrieved successfully
- `401 Unauthorized` - Authentication required
- `403 Forbidden` - Insufficient permissions or playbook is `private`/`shared` without access
- `404 Not Found` - Playbook not found
- `500 Internal Server Error` - Database error

---

### Create Playbook

Create a new playbook.

**Endpoint:** `POST /api/v1/playbooks`

**Authentication:** Required

**Content-Type:** `application/json`

**Request Body:**
```json
{
  "name": "webserver-setup",
  "description": "Setup web servers with NGINX",
  "content": "apiVersion: anthesis/v1\nkind: Playbook\nmetadata:\n  name: webserver-setup\n...",
  "visibility": "shared",
  "shared_users": ["alice","bob"],
  "shared_roles": ["operator"]
}
```

**Required Fields:**
- `name` (string) - Playbook name
- `content` (string) - Playbook YAML content

**Optional Fields:**
- `description` (string) - Playbook description
- `visibility` (string) - Playbook visibility, one of `private`, `shared`, or `global` (default: `private`)
- `shared_users` (array of strings) - Specific usernames allowed when `visibility` is `shared`
- `shared_roles` (array of strings) - Specific roles allowed when `visibility` is `shared`

> When `visibility` is `shared`, at least one of `shared_users` or `shared_roles` must be provided.

**Response:**
```json
{
  "id": 3
}
```

**Status Codes:**
- `201 Created` - Playbook created successfully
- `400 Bad Request` - Invalid request body or YAML content
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error


---

### Import Playbook

Import or update a playbook from an uploaded YAML file (up to 1 MB).

**Endpoint:** `POST /api/v1/playbooks/import`

**Authentication:** Required (`playbook.write`)

**Content-Type:** `multipart/form-data`

**Form Fields:**
- `file` (required) - `.yaml` or `.yml` playbook file

**Status Codes:**
- `201 Created` - New playbook imported (`{"id": 3, "name": "...", "message": "Playbook imported successfully"}`)
- `200 OK` - Existing playbook updated or already identical
- `400 Bad Request` - Missing/invalid file, invalid playbook YAML, or unresolved targets
- `403 Forbidden` - Existing playbook with the same name belongs to another user

---

### Update Playbook

Update an existing playbook.

**Endpoint:** `PUT /api/v1/playbooks/:id`

**Authentication:** Required

**Content-Type:** `application/json`

**URL Parameters:**
- `id` (integer) - Playbook ID

**Request Body:**
```json
{
  "name": "webserver-setup-v2",
  "description": "Updated web server setup",
  "content": "apiVersion: anthesis/v1\nkind: Playbook\n...",
  "visibility": "shared",
  "shared_users": ["alice"],
  "shared_roles": ["operator"]
}
```

**Required Fields:**
- `name` (string) - Playbook name
- `content` (string) - Playbook YAML content

**Optional Fields:**
- `description` (string) - Playbook description
- `visibility` (string) - Playbook visibility, one of `private`, `shared`, or `global`
- `shared_users` (array of strings) - Specific usernames allowed when `visibility` is `shared`
- `shared_roles` (array of strings) - Specific roles allowed when `visibility` is `shared`

> When `visibility` is `shared`, at least one of `shared_users` or `shared_roles` must be provided.

**Response:**
```json
{
  "message": "Playbook updated successfully"
}
```

**Status Codes:**
- `200 OK` - Playbook updated successfully
- `400 Bad Request` - Invalid request body or YAML content
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

---

### Delete Playbook

Delete a playbook.

**Endpoint:** `DELETE /api/v1/playbooks/:id`

**Authentication:** Required

**URL Parameters:**
- `id` (integer) - Playbook ID

**Response:**
```json
{
  "message": "Playbook deleted successfully"
}
```

**Status Codes:**
- `200 OK` - Playbook deleted successfully
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

---

### Execute Playbook

Execute a playbook asynchronously.

**Endpoint:** `POST /api/v1/playbooks/:id/execute`

**Authentication:** Required

**URL Parameters:**
- `id` (integer) - Playbook ID

**Response:**
```json
{
  "message": "Playbook execution started",
  "playbook_id": "1",
  "execution_id": 42
}
```

**Status Codes:**
- `200 OK` - Playbook execution started
- `400 Bad Request` - Invalid playbook content
- `401 Unauthorized` - Authentication required
- `403 Forbidden` - Private playbook owned by another user, or targets `local` connector without `playbook.local_exec`
- `404 Not Found` - Playbook not found
- `500 Internal Server Error` - Failed to start execution

**Note:** This endpoint starts asynchronous execution (and returns the existing `execution_id` with `"Playbook is already running"` if the playbook already has a running execution). Note that `ExecutePlaybook` and `PlanPlaybook` enforce `private` ownership checks, whereas `shared` recipient checks are currently enforced on `GET /api/v1/playbooks` and `GET /api/v1/playbooks/:id`.

### Plan Playbook

Synchronously generate a dry-run execution plan for a playbook without applying changes.

**Endpoint:** `POST /api/v1/playbooks/:id/plan`

**Authentication:** Required (`playbook.execute`; `playbook.local_exec` required if any target uses `local` connector)

**URL Parameters:**
- `id` (integer) - Playbook ID

**Response:**
```json
{
  "message": "Plan generated successfully",
  "plan": "Execution Plan for webserver-setup..."
}
```

**Status Codes:**
- `200 OK` - Plan generated synchronously
- `400 Bad Request` - Invalid playbook content or target resolution error
- `401 Unauthorized` - Authentication required
- `403 Forbidden` - Private playbook owned by another user, or unauthorized `local` target
- `404 Not Found` - Playbook not found
- `500 Internal Server Error` - Failed to generate plan

---

## Inventory

Manage host inventory for infrastructure automation.

### Get Inventory

Retrieve the current inventory of hosts.

**Endpoint:** `GET /api/v1/inventory`

**Authentication:** Required

**Query Parameters:**
- `selector` (string, optional) - Filter hosts using a selector expression (`key=value` or `key!=value`; keys: `id`, `address`, `user`, `auth_method`, `group`, or any host metadata/tag).
- `group` (string, optional) - Filter items belonging to a specific group name.
- `status` (string, optional) - Filter by reachability status (`reachable`, `unreachable`, `unknown`).
- `source` (string, optional) - Filter by source (`yaml` or `database`).

**Response:**
```json
{
  "hosts": [
    {
      "type": "host",
      "id": "web-01",
      "address": "192.168.1.10",
      "port": 22,
      "user": "admin",
      "key_file": "~/.ssh/id_rsa",
      "auth_method": "ssh_key",
      "has_password": false,
      "groups": "webservers,production",
      "metadata": "{\"role\":\"web\",\"tier\":\"frontend\"}",
      "tags": "{\"env\":\"prod\"}",
      "connector_type": "ssh",
      "ssh_jump": "",
      "status": "reachable",
      "source": "yaml"
    },
    {
      "type": "host",
      "id": "db-01",
      "address": "192.168.1.20",
      "port": 22,
      "user": "dbadmin",
      "key_file": "~/.ssh/db_rsa",
      "auth_method": "ssh_key",
      "has_password": false,
      "groups": "databases,production",
      "metadata": "{\"role\":\"database\",\"tier\":\"backend\"}",
      "tags": "{}",
      "connector_type": "ssh",
      "ssh_jump": "",
      "status": "unknown",
      "source": "database"
    }
  ],
  "groups": [
    {
      "id": 1,
      "name": "webservers",
      "host_count": 1,
      "source": "database"
    }
  ]
}
```

**Host / Range Item Fields:**
- `type` (string) - `"host"` or `"range"` (range items also include `prefix`, `start`, `end`, `step`, `padding`, `count`)
- `id` (string) - Unique host identifier or range expression (e.g. `node-[01..05]`)
- `address` (string) - Host IP/hostname or detected address pattern
- `port` (integer) - Connection port number
- `user` (string) - Connection username
- `key_file` (string) - Path to SSH private key
- `auth_method` (string) - Authentication method (`ssh_key`, `password`, etc.)
- `has_password` (boolean) - Whether an encrypted password is stored for this host
- `groups` (string) - Comma-separated list of groups
- `metadata` (string) - JSON-encoded metadata map
- `tags` (string) - JSON-encoded tags map
- `connector_type` (string) - `"ssh"`, `"winrm"`, or `"local"`
- `ssh_jump` (string) - Redacted JSON array of jump hosts (passwords stripped)
- `status` (string) - Reachability status: `"reachable"`, `"unreachable"`, or `"unknown"`
- `source` (string) - Data source: `"yaml"` or `"database"`

**Status Codes:**
- `200 OK` - Inventory retrieved successfully
- `400 Bad Request` - Invalid selector syntax
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

---

### Add Host

Add a new host to the inventory.

**Endpoint:** `POST /api/v1/inventory`

**Authentication:** Required

**Content-Type:** `application/json`

**Request Body:**
```json
{
  "id": "web-03",
  "address": "192.168.1.30",
  "port": 22,
  "user": "admin",
  "key_file": "~/.ssh/id_rsa",
  "auth_method": "key",
  "groups": "webservers,staging",
  "metadata": "{\"role\":\"web\",\"tier\":\"frontend\"}"
}
```

**Required Fields:**
- `id` (string) - Unique host identifier
- `address` (string) - Host IP address or hostname

**Optional Fields:**
- `port` (integer) - SSH port (default: 22)
- `user` (string) - SSH user
- `password` (string) - SSH password (for password auth)
- `sudo_password` (string) - Optional sudo password. If omitted while `password` is provided, Anthesis stores sudo as the same value as SSH password.
- `key_file` (string) - Path to SSH private key
- `auth_method` (string) - Authentication method
- `groups` (string) - Comma-separated groups
- `metadata` (string) - JSON-encoded metadata object
- `tags` (string) - JSON-encoded tags object
- `connector_type` (string) - Protocol driver (`ssh`, `winrm`, `local`) (default: `ssh`)
- `ssh_jump` (string) - JSON-encoded array of jump host config objects

**Response:**
```json
{
  "message": "Host added successfully",
  "warnings": [] // Optional array of warning messages (e.g., insecure auth method)
}
```

**Status Codes:**
- `201 Created` - New database host added successfully
- `200 OK` - Existing database host updated idempotently (`"Host updated successfully"`)
- `400 Bad Request` - Invalid request body
- `401 Unauthorized` - Authentication required
- `409 Conflict` - Host ID already exists in a loaded YAML inventory file
- `500 Internal Server Error` - Database error

### Import Inventory

Import hosts and groups from an uploaded YAML inventory file into the database (up to 5 MB; `secrets_file` entries are rejected on upload).

**Endpoint:** `POST /api/v1/inventory/import`

**Authentication:** Required (`inventory.write`)

**Content-Type:** `multipart/form-data`

**Form Fields:**
- `file` (required) - `.yaml` or `.yml` inventory file

**Response:**
```json
{
  "message": "Inventory import complete: 4 imported, 1 updated, 0 skipped",
  "imported": 4,
  "updated": 1,
  "skipped": 0,
  "credentials_cleared": []
}
```

**Status Codes:**
- `200 OK` - Inventory imported/updated
- `400 Bad Request` - Missing/unsupported file, invalid YAML inventory, or `secrets_file` present
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

### Export Inventory

Download a YAML backup (`anthesis/v1` `Inventory`, `metadata.name: inventory-backup`) of all database-managed hosts and groups. All host, sudo, and jump-host passwords are excluded, and internal metadata keys (`_*`) are stripped. The downloaded file can be used directly with `anthesis apply -i` or re-imported via `POST /api/v1/inventory/import`.

**Endpoint:** `GET /api/v1/inventory/export`

**Authentication:** Required (`inventory.export` — granted to `admin` by default; assignable to custom roles)

**Response:**
- `Content-Type: application/x-yaml; charset=utf-8`
- `Content-Disposition: attachment; filename="anthesis-inventory-YYYY-MM-DD.yaml"`

**Status Codes:**
- `200 OK` - YAML backup generated
- `401 Unauthorized` - Authentication required
- `403 Forbidden` - Insufficient permissions (`inventory.export`)
- `500 Internal Server Error` - Database or YAML serialization error

### Add Host Range

Create a numeric sequence of hosts in the database (up to 1,000 hosts per range).

**Endpoint:** `POST /api/v1/inventory/range`

**Authentication:** Required (`inventory.write`)

**Content-Type:** `application/json`

**Request Body:**
```json
{
  "prefix": "staging-server-",
  "start": "01",
  "end": "10",
  "step": 1,
  "port": 22,
  "user": "admin",
  "auth_method": "ssh_key",
  "key_file": "~/.ssh/id_rsa",
  "groups": "staging,linux",
  "connector_type": "ssh",
  "metadata": "{\"env\":\"staging\"}",
  "tags": "{\"role\":\"app\"}"
}
```

**Required Fields:**
- `prefix` (string) - Host ID prefix before the numeric index
- `start` (string) - Starting integer (leading zeros set zero-padding width)
- `end` (string) - Ending integer (`>= start`)

**Optional Fields:**
- `step` (integer) - Increment step (default `1`)
- `port`, `user`, `password`, `sudo_password`, `key_file`, `auth_method`, `groups`, `connector_type`
- `ssh_jump` (string) - JSON-encoded array of jump host config objects (hop passwords encrypted at rest)
- `metadata` (string) - JSON object string of key/value metadata
- `tags` (string) - JSON object string of key/value tags

**Response:**
```json
{
  "message": "Host range created: 10 hosts added, 0 skipped (already exist)",
  "created": 10,
  "skipped": 0
}
```

**Status Codes:**
- `201 Created` - Range created
- `400 Bad Request` - Invalid bounds, step, or range exceeds 1,000 hosts
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

### Update & Delete Host Range

- `PUT /api/v1/inventory/range/:id` — Updates an existing range identified by its range expression (e.g. `staging-server-[01..10]`). Accepts optional `start`, `end`, `step` (prefix cannot change) plus host fields (`port`, `user`, `password`, `sudo_password`, `key_file`, `auth_method`, `groups`, `metadata`, `tags`, `connector_type`, `ssh_jump`). Omitting `ssh_jump` preserves existing jump hosts; changing it clears stored host passwords unless re-supplied. Returns `200 OK` with `{"message": "...", "updated": N}`.
- `DELETE /api/v1/inventory/range/:id` — Deletes all database hosts expanded from range `:id`. Returns `200 OK` with `{"message": "...", "deleted": N}`.

### Inventory Groups

Manage database-backed dynamic inventory groups (`inventory.write`):

- `POST /api/v1/inventory/groups` — Body: `{"name": "web", "selector": "[\"role=web\"]", "vars": "{\"http_port\":80}"}`. Returns `200 OK` (`409 Conflict` if group name exists).
- `PUT /api/v1/inventory/groups/:id` — Updates group `:id` with `name`, `selector`, `vars`. Returns `200 OK`.
- `DELETE /api/v1/inventory/groups/:id` — Deletes group `:id`. Returns `200 OK`.

---

### Update Host

Update an existing host.

**Endpoint:** `PUT /api/v1/inventory/:id`

**Authentication:** Required

**Content-Type:** `application/json`

**URL Parameters:**
- `id` (string) - Host ID

**Request Body:**
```json
{
  "address": "192.168.1.31",
  "port": 22,
  "user": "admin",
  "key_file": "~/.ssh/id_rsa",
  "auth_method": "key",
  "groups": "webservers,production",
  "metadata": "{\"role\":\"web\",\"tier\":\"frontend\"}",
  "status": "active"
}
```

**Required Fields:**
- `address` (string) - Host IP address or hostname

**Optional Fields:**
- `port` (integer) - SSH port (default: 22)
- `user` (string) - SSH user
- `password` (string) - SSH password
- `sudo_password` (string) - Optional sudo password. If omitted while `password` is provided, Anthesis stores sudo as the same value as SSH password.
- `key_file` (string) - Path to SSH private key
- `auth_method` (string) - Authentication method
- `groups` (string) - Comma-separated groups
- `metadata` (string) - JSON-encoded metadata
- `tags` (string) - JSON-encoded tags
- `connector_type` (string) - `"ssh"`, `"winrm"`, or `"local"`
- `ssh_jump` (string) - JSON-encoded jump host array
- `status` (string) - Host status

**Response:**
```json
{
  "message": "Host updated successfully",
  "warnings": [] // Optional array of warning messages (e.g., insecure auth method)
}
```

**Status Codes:**
- `200 OK` - Host updated successfully
- `400 Bad Request` - Invalid request body
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

---

### Delete Host

Delete a host from the inventory.

**Endpoint:** `DELETE /api/v1/inventory/:id`

**Authentication:** Required

**URL Parameters:**
- `id` (string) - Host ID

**Response:**
```json
{
  "message": "Host deleted successfully"
}
```

**Status Codes:**
- `200 OK` - Host deleted successfully
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

**Note:** Only hosts stored in the database can be deleted. YAML-defined hosts must be removed from the inventory file.

---

## Executions

View and manage playbook execution history.

### Get Executions

Retrieve playbook execution history.

**Endpoint:** `GET /api/v1/executions`

**Authentication:** Required

**Response:**
```json
{
  "executions": [
    {
      "id": 42,
      "playbook_id": 1,
      "playbook_name": "webserver-setup",
      "status": "completed",
      "started_at": "2026-01-14 10:00:00",
      "finished_at": "2026-01-14 10:05:23",
      "results": "{\"success\":true,\"steps\":[...]}"
    },
    {
      "id": 41,
      "playbook_id": 2,
      "playbook_name": "database-backup",
      "status": "failed",
      "started_at": "2026-01-14 09:00:00",
      "finished_at": "2026-01-14 09:02:15",
      "results": "{\"success\":false,\"error\":\"Connection timeout\"}"
    }
  ]
}
```

**Fields:**
- `id` (integer) - Execution ID
- `playbook_id` (integer) - Associated playbook ID
- `playbook_name` (string) - Playbook name
- `status` (string) - Execution status: `"running"`, `"completed"`, `"failed"`, or `"stopped"`
- `started_at` (string) - Execution start timestamp
- `finished_at` (string) - Execution finish timestamp
- `results` (string) - JSON-encoded execution results

**Status Codes:**
- `200 OK` - Executions retrieved successfully
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

---

### Stop Execution

Stop a running playbook execution.

**Endpoint:** `POST /api/v1/executions/:id/stop`

**Authentication:** Required

**URL Parameters:**
- `id` (integer) - Execution ID

**Response:**
```json
{
  "message": "Execution stopped successfully"
}
```

**Status Codes:**
- `200 OK` - Execution stopped successfully
- `400 Bad Request` - Invalid (non-numeric) execution ID
- `401 Unauthorized` - Authentication required
- `404 Not Found` - Execution not found or not currently running
- `500 Internal Server Error` - Database error

---

### Clear Executions

Delete all execution history records.

**Endpoint:** `DELETE /api/v1/executions`

**Authentication:** Required

**Response:**
```json
{
  "message": "Execution history cleared successfully"
}
```

**Status Codes:**
- `200 OK` - Execution history cleared successfully
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

**Warning:** This action is irreversible and will delete all execution history.

---

## Scheduled Jobs

Manage automated playbook execution with cron-based scheduling.

### List Scheduled Jobs

Retrieve all scheduled jobs.

**Endpoint:** `GET /api/v1/scheduled-jobs`

**Authentication:** Required

**Response:**
```json
{
  "jobs": [
    {
      "id": 1,
      "name": "Daily Backup",
      "description": "Automated daily database backup",
      "playbook_id": 2,
      "cron_expr": "0 0 * * *",
      "enabled": true,
      "next_run": "2026-01-15T00:00:00Z",
      "last_run": "2026-01-14T00:00:00Z",
      "last_status": "completed",
      "created_at": "2026-01-10T10:00:00Z",
      "updated_at": "2026-01-14T00:05:00Z"
    }
  ]
}
```

**Fields:**
- `id` (integer) - Job ID
- `name` (string) - Job name
- `description` (string) - Job description
- `playbook_id` (integer) - Associated playbook ID
- `cron_expr` (string) - Cron expression (format: `minute hour day month weekday`)
- `enabled` (boolean) - Whether the job is enabled
- `next_run` (string) - Next scheduled execution time (ISO 8601)
- `last_run` (string, nullable) - Last execution time (ISO 8601)
- `last_status` (string, nullable) - Last execution status: "completed" or "failed"
- `created_at` (string) - Job creation timestamp (ISO 8601)
- `updated_at` (string) - Job last update timestamp (ISO 8601)

**Status Codes:**
- `200 OK` - Jobs retrieved successfully
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

---

### Get Scheduled Job

Retrieve a specific scheduled job by ID.

**Endpoint:** `GET /api/v1/scheduled-jobs/:id`

**Authentication:** Required

**URL Parameters:**
- `id` (integer) - Job ID

**Response:**
```json
{
  "id": 1,
  "name": "Daily Backup",
  "description": "Automated daily database backup",
  "playbook_id": 2,
  "cron_expr": "0 0 * * *",
  "enabled": true,
  "next_run": "2026-01-15T00:00:00Z",
  "last_run": "2026-01-14T00:00:00Z",
  "last_status": "completed",
  "created_at": "2026-01-10T10:00:00Z",
  "updated_at": "2026-01-14T00:05:00Z"
}
```

**Status Codes:**
- `200 OK` - Job retrieved successfully
- `400 Bad Request` - Invalid job ID
- `401 Unauthorized` - Authentication required
- `404 Not Found` - Job not found
- `500 Internal Server Error` - Database error

---

### Create Scheduled Job

Create a new scheduled job.

**Endpoint:** `POST /api/v1/scheduled-jobs`

**Authentication:** Required

**Content-Type:** `application/json`

**Request Body:**
```json
{
  "name": "Weekly Report",
  "description": "Generate weekly system report",
  "playbook_id": 5,
  "cron_expr": "0 9 * * 1"
}
```

**Required Fields:**
- `name` (string) - Job name
- `playbook_id` (integer) - Playbook ID to execute
- `cron_expr` (string) - Cron expression (format: `minute hour day month weekday`)

**Optional Fields:**
- `description` (string) - Job description

**Cron Expression Examples:**
- `0 0 * * *` - Daily at midnight (00:00)
- `0 */2 * * *` - Every 2 hours
- `0 9 * * 1` - Every Monday at 9:00 AM
- `0 0 1 * *` - First day of every month at midnight
- `*/30 * * * *` - Every 30 minutes

**Response:**
```json
{
  "id": 3,
  "name": "Weekly Report",
  "description": "Generate weekly system report",
  "playbook_id": 5,
  "cron_expr": "0 9 * * 1",
  "enabled": true,
  "next_run": "2026-01-20T09:00:00Z",
  "last_run": null,
  "last_status": null,
  "created_at": "2026-01-14T15:30:00Z",
  "updated_at": "2026-01-14T15:30:00Z"
}
```

**Status Codes:**
- `201 Created` - Job created successfully
- `400 Bad Request` - Invalid request body or playbook not found
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database or cron scheduling error (including invalid cron expressions)

---

### Update Scheduled Job

Update an existing scheduled job.

**Endpoint:** `PUT /api/v1/scheduled-jobs/:id`

**Authentication:** Required

**Content-Type:** `application/json`

**URL Parameters:**
- `id` (integer) - Job ID

**Request Body:**
```json
{
  "name": "Weekly Report Updated",
  "description": "Updated weekly system report",
  "playbook_id": 5,
  "cron_expr": "0 10 * * 1",
  "enabled": false
}
```

**Optional Fields:**
- `name` (string) - Job name
- `description` (string) - Job description
- `playbook_id` (integer) - Playbook ID
- `cron_expr` (string) - Cron expression
- `enabled` (boolean) - Enable/disable the job

**Note:** All fields are optional. Omitted fields will retain their current values.

**Response:**
```json
{
  "id": 3,
  "name": "Weekly Report Updated",
  "description": "Updated weekly system report",
  "playbook_id": 5,
  "cron_expr": "0 10 * * 1",
  "enabled": false,
  "next_run": "2026-01-20T10:00:00Z",
  "last_run": null,
  "last_status": null,
  "created_at": "2026-01-14T15:30:00Z",
  "updated_at": "2026-01-14T16:00:00Z"
}
```

**Status Codes:**
- `200 OK` - Job updated successfully
- `400 Bad Request` - Invalid job ID, request body, or playbook not found
- `401 Unauthorized` - Authentication required
- `404 Not Found` - Job not found
- `500 Internal Server Error` - Database or cron scheduling error (including invalid cron expressions)

**Use Case: Toggle Enable/Disable**

To quickly enable or disable a job without changing other settings:
```json
{
  "enabled": false
}
```

---

### Delete Scheduled Job

Delete a scheduled job.

**Endpoint:** `DELETE /api/v1/scheduled-jobs/:id`

**Authentication:** Required

**URL Parameters:**
- `id` (integer) - Job ID

**Response:**
```json
{
  "message": "Scheduled job deleted successfully"
}
```

**Status Codes:**
- `200 OK` - Job deleted successfully
- `400 Bad Request` - Invalid job ID
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database or scheduling error

---

## User Management (Admin Only)

### List Users
`GET /api/v1/users` - Retrieves a list of all users.

**Status Codes:**
- `200 OK` - Success
- `401 Unauthorized` - Authentication required
- `403 Forbidden` - Insufficient permissions (`users.manage`)

### Create User
`POST /api/v1/users` - Creates a new user account.

**Request Body:**
```json
{
  "username": "newuser",
  "password": "SecurePassword1!",
  "role": "operator"
}
```
*Note: `role` can be `"admin"`, `"operator"`, `"viewer"`, or the name of a custom role. Passwords must satisfy the password policy (at least 8 characters including uppercase, lowercase, digit, and special character).*

**Status Codes:**
- `201 Created` - User created successfully
- `400 Bad Request` - Invalid input or password policy violation
- `403 Forbidden` - Insufficient permissions (`users.manage`)
- `409 Conflict` - A user with that username already exists

### Update User
`PUT /api/v1/users/:id` - Updates an existing user's password and/or role (`username` cannot be changed).

**Request Body:**
```json
{
  "password": "NewSecurePassword1!",
  "role": "admin"
}
```
*Note: Both `password` and `role` are optional; at least one must be provided.*

### Delete User
`DELETE /api/v1/users/:id` - Permanently removes a user account.

---

## Roles and Permissions (Admin Only)

### List Roles
`GET /api/v1/roles` - Lists all available system and custom roles.

### List Permissions
`GET /api/v1/permissions` - Lists all available granular permissions that can be assigned to custom roles.

### List Roles With Metadata
`GET /api/v1/custom-roles` - Returns all roles in the role store (built-in `admin`, `operator`, `viewer` first, followed by user-defined custom roles) with their descriptions and permission lists.

### Create Custom Role
`POST /api/v1/custom-roles` - Creates a new custom role with specific permissions.

**Request Body:**
```json
{
  "name": "developer",
  "permissions": ["playbook.read", "playbook.write", "inventory.read"]
}
```

### Update Custom Role
`PUT /api/v1/custom-roles/:id` - Updates the permissions assigned to a custom role.

### Delete Custom Role
`DELETE /api/v1/custom-roles/:id` - Removes a custom role. Fails with `400 Bad Request` if any users are still assigned to the role (reassign them first).

---

## System Administration

### Update Settings (Admin Only)
`POST /api/v1/settings` - Updates global system configuration (`settings.manage`) and persists it to `anthesis.yaml`.

**Request Body** (binds directly to `config.Config` struct field names; always send full boolean/timeout state as omitted boolean/timeout fields bind as zero/`false`):
```json
{
  "LogLevel": "debug",
  "Verbose": true,
  "MaxParallel": 10,
  "SSHTimeout": 30,
  "SSHKeepAlive": false,
  "KeepAliveDuration": 300,
  "HealthCheckInterval": 120,
  "SessionTimeout": 480,
  "InactivityTimeout": 30,
  "SecureCookies": true,
  "DisallowLocal": false
}
```

### Discover OIDC / SSO Endpoints (Admin Only)
`POST /api/v1/sso/discover` - Fetches `<issuer>/.well-known/openid-configuration` (or an explicit `url`) and returns `auth_url`, `token_url`, `userinfo_url`, and comma-separated `scopes` (`settings.manage`).

### Reset Database (Admin Only)
`POST /api/v1/database/reset` - **CRITICAL:** Deletes and re-initializes the SQLite database (`database.reset`). Requires JSON body `{"confirmation": "RESET DATABASE"}`. No default users are created; subsequent requests redirect to `/setup` to create a new administrator account.

### List Local SSH Private Keys (Admin + Operator)
`GET /api/v1/ssh-keys` - Lists portable `~/.ssh/<name>` paths for regular SSH private key files (verified by PEM/OpenSSH private key header) in the server user's `~/.ssh` directory. Requires `inventory.write` permission (granted to `admin` and `operator`).

---

## Performance & Monitoring

### Get Stats
`GET /api/v1/stats` - Returns overall system metrics (counts of playbooks, inventories, jobs, and recent execution statuses).

**Status Codes:**
- `200 OK` - Success
- `403 Forbidden` - Insufficient permissions (`dashboard.read`)

---

## Error Handling

Most JSON API errors return an `"error"` key containing either a message string or, for playbook/target validation failures, a structured diagnostic object:

```json
{
  "error": "Error message describing what went wrong"
}
```

CSRF validation failures return HTTP `400` with plain-text body `CSRF token mismatch`.

Common status codes: `200` success, `201` created, `400` invalid request, `401` authentication required, `403` forbidden, `404` not found, `409` conflict, `500` server error.

---

## Usage Examples (cURL)

```bash
# 1. Fetch login page to obtain session cookie + CSRF token
CSRF=$(curl -s -c cookies.txt http://localhost:8080/login \
  | sed -n 's/.*name="_csrf" value="\([^"]*\)".*/\1/p')

# 2. Authenticate with username, password, and _csrf
curl -s -b cookies.txt -c cookies.txt -X POST http://localhost:8080/login \
  --data-urlencode "username=admin" \
  --data-urlencode "password=YourStrongPassword1!" \
  --data-urlencode "_csrf=$CSRF"

# 3. Refresh CSRF token from an authenticated page for API mutations
API_CSRF=$(curl -s -b cookies.txt http://localhost:8080/ \
  | sed -n 's/.*name="_csrf" value="\([^"]*\)".*/\1/p')

# 4. List playbooks (GET does not require X-CSRF-TOKEN)
curl -b cookies.txt http://localhost:8080/api/v1/playbooks

# 5. Create a playbook
curl -b cookies.txt -X POST http://localhost:8080/api/v1/playbooks \
  -H "Content-Type: application/json" \
  -H "X-CSRF-TOKEN: $API_CSRF" \
  -d '{"name": "test", "content": "apiVersion: anthesis/v1\nkind: Playbook\n..."}'

# 6. Execute a playbook
curl -b cookies.txt -X POST http://localhost:8080/api/v1/playbooks/1/execute \
  -H "X-CSRF-TOKEN: $API_CSRF"

# 7. Create a scheduled job
curl -b cookies.txt -X POST http://localhost:8080/api/v1/scheduled-jobs \
  -H "Content-Type: application/json" \
  -H "X-CSRF-TOKEN: $API_CSRF" \
  -d '{"name": "Daily Backup", "playbook_id": 2, "cron_expr": "0 0 * * *"}'
```

---

## Security Notes

Please refer to the [Security Considerations](security.md) documentation for all security-related information, including API usage and credential handling.
