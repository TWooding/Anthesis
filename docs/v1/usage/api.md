# Web API

The Anthesis Web API follows RESTful conventions and uses JSON for request and response payloads. All endpoints are prefixed with `/api/v1`.

## Authentication

Most API endpoints require authentication using session-based authentication. Users must first login through the web interface or the `/login` endpoint.

### Login

**Endpoint:** `POST /login`

**Content-Type:** `application/x-www-form-urlencoded`

**Request Body:**
```
username=anthesis&password=anthesis
```

**Response:** Redirects to dashboard on success, returns to login page with error on failure.

**Default Credentials:**
- Username: `anthesis`
- Password: `anthesis`

### Logout

**Endpoint:** `POST /logout`

**Response:** Redirects to login page.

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
    "Playbooks": 5,
    "Hosts": 12,
    "Executions": 48,
    "Jobs": 3,
    "Health": "Good"
  }
}
```

**Fields:**
- `Playbooks` (integer) - Total number of playbooks
- `Hosts` (integer) - Total number of managed hosts (YAML + Database)
- `Executions` (integer) - Total number of playbook executions
- `Jobs` (integer) - Total number of scheduled jobs
- `Health` (string) - System health status: "Good" or "Degraded"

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
  "id": 1,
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
- `404 Not Found` - Playbook not found
- `500 Internal Server Error` - Failed to start execution

**Note:** This endpoint starts asynchronous execution. Use the `/api/v1/executions` endpoint to monitor execution status.

### Plan Playbook

Perform a dry-run (plan) of a playbook execution to see what changes would be made without actually applying them.

**Endpoint:** `POST /api/v1/playbooks/:id/plan`

**Authentication:** Required

**URL Parameters:**
- `id` (integer) - Playbook ID

**Response:**
```json
{
  "message": "Playbook plan started",
  "playbook_id": "1",
  "execution_id": 43
}
```

**Status Codes:**
- `200 OK` - Playbook plan started
- `400 Bad Request` - Invalid playbook content
- `401 Unauthorized` - Authentication required
- `404 Not Found` - Playbook not found
- `500 Internal Server Error` - Failed to start plan

---

## Inventory

Manage host inventory for infrastructure automation.

### Get Inventory

Retrieve the current inventory of hosts.

**Endpoint:** `GET /api/v1/inventory`

**Authentication:** Required

**Query Parameters:**
- `selector` (string, optional) - Filter hosts using a selector expression. Format is
  `key=value` or `key!=value`; supported keys include `id`, `address`, `user`,
  `auth_method`, `group`, or any host metadata/tag. Whitespace is ignored and
  comparisons are literal. Example: `role=web` or `env!=staging`. Only one
  operator may appear per selector string. This matches the syntax used in the
  inventory `groups.selector` field.

**Response:**
```json
{
  "hosts": [
    {
      "id": "web-01",
      "address": "192.168.1.10",
      "port": 22,
      "user": "admin",
      "key_file": "~/.ssh/id_rsa",
      "auth_method": "key",
      "groups": "webservers,production",
      "metadata": "{\"role\":\"web\",\"tier\":\"frontend\"}",
      "status": "unknown",
      "source": "yaml"
    },
    {
      "id": "db-01",
      "address": "192.168.1.20",
      "port": 22,
      "user": "dbadmin",
      "key_file": "~/.ssh/db_rsa",
      "auth_method": "key",
      "groups": "databases,production",
      "metadata": "{\"role\":\"database\",\"tier\":\"backend\"}",
      "status": "active",
      "source": "db"
    }
  ]
}
```

**Fields:**
- `id` (string) - Unique host identifier
- `address` (string) - Host IP address or hostname
- `port` (integer) - SSH port number
- `user` (string) - SSH user for authentication
- `key_file` (string) - Path to SSH private key
- `auth_method` (string) - Authentication method: "key" or "password"
- `groups` (string) - Comma-separated list of groups
- `metadata` (string) - JSON-encoded metadata
- `status` (string) - Host status: "unknown", "active", etc.
- `source` (string) - Data source: "yaml" or "db"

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
- `metadata` (string) - JSON-encoded metadata
- `connector_type` (string) - Protocol driver (e.g. `ssh`, `winrm`, `local`) (default: `ssh`)
- `ssh_jump` (string) - JSON-encoded array of jump host config objects

**Response:**
```json
{
  "message": "Host added successfully",
  "warnings": [] // Optional array of warning messages (e.g., insecure auth method)
}
```

**Status Codes:**
- `201 Created` - Host added successfully
- `400 Bad Request` - Invalid request body
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error (e.g., duplicate ID)

### Import Inventory

Import multiple hosts from a YAML file content.

**Endpoint:** `POST /api/v1/inventory/import`

**Authentication:** Required

**Content-Type:** `application/json`

**Request Body:**
```json
{
  "content": "apiVersion: anthesis/v1\nkind: Inventory\n..."
}
```

**Required Fields:**
- `content` (string) - YAML inventory content

**Response:**
```json
{
  "message": "Inventory imported successfully"
}
```

**Status Codes:**
- `201 Created` - Inventory imported successfully
- `400 Bad Request` - Invalid YAML content or syntax
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

### Add Host Range

Add a range of hosts using CIDR notation or sequential IDs.

**Endpoint:** `POST /api/v1/inventory/range`

**Authentication:** Required

**Content-Type:** `application/json`

**Request Body:**
```json
{
  "name": "staging-cluster",
  "address_range": "192.168.10.0/24",
  "id_pattern": "staging-server-{{.IP.Last}}",
  "port": 22,
  "user": "admin",
  "auth_method": "key",
  "groups": "staging,linux",
  "connector_type": "ssh",
  "ssh_jump": "[{\"host\": \"bastion.example.com\", \"user\": \"jumpuser\"}]"
}
```

**Required Fields:**
- `name` (string) - Range identifier
- `address_range` (string) - CIDR (e.g., 10.0.0.0/24) or hyphenated range (e.g., 10.0.0.1-10.0.0.50)
- `id_pattern` (string) - Template for host IDs (uses Go template syntax)

**Optional Fields:**
- `port`, `user`, `password`, `key_file`, `auth_method`, `groups`, `connector_type`, `ssh_jump`
- `metadata` (JSON object as string) – arbitrary key/value metadata for each host in the range
- `tags` (JSON object as string) – free‑form tags that can be used for filtering/search

**Response:**
```json
{
  "message": "Host range added successfully",
  "id": 5
}
```

**Status Codes:**
- `201 Created` - Range added successfully
- `400 Bad Request` - Invalid address range or template
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database error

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
- `status` (string) - Execution status: "running", "completed", "failed"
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
- `400 Bad Request` - Invalid execution ID or not running
- `401 Unauthorized` - Authentication required
- `404 Not Found` - Execution not found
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
- `400 Bad Request` - Invalid request body or cron expression
- `401 Unauthorized` - Authentication required
- `500 Internal Server Error` - Database or scheduling error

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
- `400 Bad Request` - Invalid request body or cron expression
- `401 Unauthorized` - Authentication required
- `404 Not Found` - Job not found
- `500 Internal Server Error` - Database or scheduling error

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
  "password": "securepassword",
  "role": "operator"
}
```
*Note: `role` can be "admin", "operator", "viewer", or the name of a custom role.*

**Status Codes:**
- `201 Created` - User created successfully
- `400 Bad Request` - Invalid input or user already exists
- `403 Forbidden` - Insufficient permissions (`users.manage`)

### Update User
`PUT /api/v1/users/:id` - Updates an existing user's details.

**Request Body:**
```json
{
  "username": "updatedname",
  "password": "newpassword",
  "role": "admin"
}
```
*Note: Fields are optional; only provided fields will be updated.*

### Delete User
`DELETE /api/v1/users/:id` - Permanently removes a user account.

---

## Roles and Permissions (Admin Only)

### List Roles
`GET /api/v1/roles` - Lists all available system and custom roles.

### List Permissions
`GET /api/v1/permissions` - Lists all available granular permissions that can be assigned to custom roles.

### List Custom Roles
`GET /api/v1/custom-roles` - Returns all user-defined custom roles.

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
`DELETE /api/v1/custom-roles/:id` - Removes a custom role. Users assigned to this role will lose their associated permissions.

---

## System Administration (Admin Only)

### Update Settings
`POST /api/v1/settings` - Updates global system settings (e.g., sessions, logging).

**Request Body:**
```json
{
  "session_timeout": 60,
  "log_level": "debug"
}
```

### Reset Database
`POST /api/v1/database/reset` - **CRITICAL:** Wipes all data from the database and restores it to the default state (one admin user `anthesis:anthesis`). Use with extreme caution.

### Get SSH Keys
`GET /api/v1/ssh-keys` - Lists all configured SSH public keys.

---

## Performance & Monitoring

### Get Stats
`GET /api/v1/stats` - Returns overall system metrics (counts of playbooks, inventories, jobs, and recent execution statuses).

**Status Codes:**
- `200 OK` - Success
- `403 Forbidden` - Insufficient permissions (`dashboard.read`)

---

## Error Handling

All error responses use a consistent format:

```json
{
  "error": "Error message describing what went wrong"
}
```

Common status codes: `200` success, `201` created, `400` invalid request, `401` authentication required, `404` not found, `500` server error.

---

## Usage Examples (cURL)

```bash
# Login and save session cookie
curl -c cookies.txt -X POST http://localhost:8080/login \
  -d 'username=anthesis&password=anthesis'

# List playbooks
curl -b cookies.txt http://localhost:8080/api/v1/playbooks

# Create a playbook
curl -b cookies.txt -X POST http://localhost:8080/api/v1/playbooks \
  -H "Content-Type: application/json" \
  -d '{"name": "test", "content": "apiVersion: anthesis/v1\nkind: Playbook\n..."}'

# Execute a playbook
curl -b cookies.txt -X POST http://localhost:8080/api/v1/playbooks/1/execute

# Create a scheduled job
curl -b cookies.txt -X POST http://localhost:8080/api/v1/scheduled-jobs \
  -H "Content-Type: application/json" \
  -d '{"name": "Daily Backup", "playbook_id": 2, "cron_expr": "0 0 * * *"}'
```

---

## Security Notes

Please refer to the [Security Considerations](security.md) documentation for all security-related information, including API usage and credential handling.
