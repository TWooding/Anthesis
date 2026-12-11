# Inventory Syntax

## Minimal Inventory

```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: my-inventory
  description: "My inventory description"

hosts:
  - hostname: server1
    address: 192.168.1.10
    user: admin
```

**Required fields:**
- `apiVersion`: Recommended `anthesis/v1` for explicit documents
- `kind`: Must be `Inventory`
- `metadata.name`: Unique name for this inventory
- `metadata.description`: Optional description of this inventory
- `hosts`: List of hosts
- `hosts[].hostname`: Unique identifier for the host (range expansion supported: `host-[01..05]`)
  - this value is also referenced by selectors using the `id` field
- `hosts[].address`: IP address or hostname
- `hosts[].user`: Optional SSH/WinRM username
- `hosts[].connector_type`: ssh, winrm, or local (optional; defaults to `ssh` when omitted)
- `hosts[].auth_method`: `ssh_key` or `password` (note: `agent` is accepted as a string value, but `SSH_AUTH_SOCK` agent forwarding is not currently wired by the executor and falls back to default SSH key lookup)
- `hosts[].key_file`: Path to SSH key file (when not using `password` auth; defaults to standard `~/.ssh/` keys if omitted)
- `hosts[].password`: Optional password for `auth_method: password` (or WinRM)
- `hosts[].sudo_password`: Optional sudo elevation password
- `hosts[].tags`: Optional string key/value tags for selector matching; also available in playbooks as `facts.tags.<key>` (see [Host Tags](variables.md#host-tags))
- `hosts[].metadata`: Optional string key/value host metadata (`map[string]string` — non-string values are ignored; exposed in variables scope and selector matching)
- `hosts[].vars`: Optional arbitrary host variables (`map[string]any` — supports numbers, booleans, lists, and nested maps; overrides group `vars` and host `metadata`)
- `hosts[].groups`: Optional list of group names for explicit grouping

## Complete Inventory Structure

```yaml
apiVersion: anthesis/v1
kind: Inventory

metadata:
  name: production-env               # Inventory name
  description: "Prod servers"        # Optional description
  version: "1.0.0"                   # Optional
  labels:                            # Optional: For filtering
    environment: production
    team: platform

hosts:
  - hostname: web-01                 # Unique host ID
    address: 192.168.1.10            # IP or hostname
    port: 22                         # SSH port (default: 22)
    user: admin                      # Username for connection
    connector_type: ssh              # ssh, winrm, or local
    auth_method: ssh_key             # ssh_key or password
    key_file: ~/.ssh/id_rsa          # Path to SSH key
    password: supersecret            # Optional for password auth
    sudo_password: supersecret       # Optional sudo elevation
    tags:
      role: web
      env: production
    groups:                          # Optional: Host groups
      - webservers
      - production
    metadata:                        # Optional: String key/value metadata
      datacenter: us-east-1
      role: web
    vars:                            # Optional: Typed host variables
      http_port: 8080
    secrets:                        # Optional: resolve to {{ secrets.<name> }};
      ghcr_pat: ghToken...          # masked in ALL plan/apply output — see
                                    # docs/v1/usage/security.md#secrets
    secrets_file: ~/secrets/web.env # Optional: env-format KEY=VALUE file
                                    # (group file < group map < host file
                                    # < host map precedence)

groups:
  webservers:                        # Group name
    selector:                        # Match hosts by criteria (array of strings)
      - "role=web"
    vars:                            # Group variables
      nginx_port: 80
      ssl_enabled: true
    secrets:                        # Optional: shared by group members
      ghcr_user: octocat
    secrets_file: ~/secrets/shared.env # Optional: env-format file
```

## Inventory Secrets

Hosts and groups declare **secrets** — values that resolve into step configs
via `{{ secrets.<name> }}` and are masked everywhere Anthesis prints or
stores results. Declare them inline (`secrets:`) and/or in an env-format
file (`secrets_file:`, `KEY=VALUE` lines, `#` comments, optional quotes).

Merge order per host, later wins: each group's `secrets_file` → its
`secrets:` map (in the order the host lists its groups) → the host's
`secrets_file` → its `secrets:` map. A `~` prefix expands to the home
directory; relative paths resolve against the working directory. Files load
lazily — a missing or malformed file fails the `plan`/`apply` run that
targets the host.

Details and usage rules: [security.md](../security.md#secrets).

## Host Connection Types

**SSH Connection (Linux/macOS):**
```yaml
hosts:
  - hostname: linux-server
    address: 10.0.1.10
    port: 22
    user: ubuntu
    auth_method: ssh_key             # Recommended
    key_file: ~/.ssh/id_rsa
    metadata:
      insecure: "false"              # Set to "true" to skip SSH host key verification (not recommended)
```

See [Host Key Verification](#host-key-verification) for how SSH host keys are checked.

**SSH Hop (Jump Host) Connection:**
```yaml
hosts:
  - hostname: bastion
    address: 10.0.1.5
    port: 2222
    user: jumpuser
    auth_method: ssh_key
    key_file: ~/.ssh/jump_rsa

  # Reference an existing SSH host from inventory (inherits address, port, user, and auth)
  - hostname: internal-db
    address: 10.0.2.50
    user: dbadmin
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa
    ssh_jump:
      - host: bastion

  # Or specify a custom hostname / IP directly
  - hostname: internal-app
    address: 10.0.2.60
    user: appuser
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa
    ssh_jump:
      - host: bastion.example.com
        user: jumpuser
        auth_method: ssh_key
        key_file: ~/.ssh/jump_rsa
```

Jump-host resolution prioritizes **1) inventory host ID** (exact or case-insensitive match against loaded SSH inventory hosts, inheriting address, port, user, and credentials unless overridden on the hop), **2) DNS hostname**, then **3) IP address fallback**.

Anthesis uses ProxyJump-style TCP tunneling: **both** jump-host and target `key_file` paths are read locally from the machine running Anthesis (not from the jump host). When a key-auth jump hop leaves `key_file` blank, Anthesis inherits the inventory jump host's key, then the target host's key, then the default `~/.ssh` key. Setting `auth_method: agent` authenticates via the local `SSH_AUTH_SOCK` agent.

If `connector_type` is omitted, SSH is used by default.

**Password Authentication:**
```yaml
hosts:
  - hostname: legacy-server
    address: 10.0.1.20
    user: admin
    connector_type: ssh
    auth_method: password
    password: "your-password"        # Not recommended for production
```

**WinRM Connection (Windows):**
```yaml
hosts:
  - hostname: windows-server
    address: 10.0.1.30
    port: 5986
    user: Administrator
    connector_type: winrm
    password: "windows-password"
    metadata:
      winrm_use_https: "true"
      insecure: "false"
```

**Local Execution:**
```yaml
hosts:
  - hostname: localhost
    address: 127.0.0.1
    connector_type: local
```

## Host Key Verification

SSH connections verify the host key against the OpenSSH `known_hosts` file of the user running Anthesis (`~/.ssh/known_hosts`, or `%USERPROFILE%\.ssh\known_hosts` on Windows), using **trust on first use** like OpenSSH's `StrictHostKeyChecking=accept-new`:

| Situation | Behavior |
|-----------|----------|
| Host is not listed yet | The key is trusted and appended to `known_hosts`, and a warning with the key's SHA256 fingerprint is logged. |
| Host is listed with the same key | Connects silently. |
| Host is listed with a different key | The connection is rejected with error [E303](../error-guide.md). Nothing is written. |
| `known_hosts` does not exist | It is created (and `~/.ssh` if needed), then the host is trusted on first use. |
| `known_hosts` cannot be created or parsed | The connection fails with an error naming the file. Verification is never silently skipped. |
| `known_hosts` is not writable | The host is trusted for this run and a warning says it could not be recorded. |

Because first contact is trusted, the first connection to a new host is not protected against interception. If you need that guarantee, add the host's key beforehand, for example `ssh-keyscan -H <host> >> ~/.ssh/known_hosts`, and compare its fingerprint with the one shown on the host (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`).

When a host's key has legitimately changed (for example after a reinstall), remove the old entry and run again so the new key is trusted:

```bash
ssh-keygen -R web-01              # the hostname used in the inventory
ssh-keygen -R 10.0.1.10           # and its address, if that is what is used to connect
```

To skip verification for a host entirely, set `insecure: "true"` under its `metadata`. This also skips recording the host and is not recommended.