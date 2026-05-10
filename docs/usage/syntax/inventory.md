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
- `hosts[].auth_method`: ssh_key, password, or agent
- `hosts[].key_file`: Path to SSH key file (if ssh_key auth)
- `hosts[].password`: Optional password for auth_method password
- `hosts[].sudo_password`: Optional sudo elevation password
- `hosts[].tags`: Optional key/value tags for selector matching
- `hosts[].metadata` / `hosts[].vars`: Optional custom host metadata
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
    auth_method: ssh_key             # ssh_key, password, or agent
    key_file: ~/.ssh/id_rsa          # Path to SSH key
    password: supersecret            # Optional for password auth
    sudo_password: supersecret       # Optional sudo elevation
    tags:
      role: web
      env: production
    groups:                          # Optional: Host groups
      - webservers
      - production
    metadata:                        # Optional: Custom data
      datacenter: us-east-1
      role: web

groups:
  webservers:                        # Group name
    selector:                        # Match hosts by criteria (array of strings)
      - "role=web"
    vars:                            # Group variables
      nginx_port: 80
      ssl_enabled: true
```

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
      insecure: "false"              # Must be set to true to ignore unknown host keys
```

**SSH Hop (Jump Host) Connection:**
```yaml
hosts:
  - hostname: internal-db
    address: 10.0.2.50
    user: dbadmin
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa
    ssh_jump:
      - host: bastion.example.com
        user: jumpuser
        auth_method: ssh_key
        key_file: ~/.ssh/jump_rsa
```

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