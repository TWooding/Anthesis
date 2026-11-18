# Transfer Module (`transfer`)

The Transfer module copies files and directories from the local controller machine to target machines over SSH (SCP with streaming fallback), WinRM, or local execution. It supports glob patterns for transferring multiple items at once.

## Configuration

```yaml
- name: deploy-application
  module: transfer
  config:
    src: /local/path/to/file.txt       # Required: Source file path or glob pattern
    dest: /remote/path/to/file.txt     # Required: Destination path on remote
    mode: "644"                        # Optional: File permissions (octal)
    owner: "www-data"                  # Optional: File owner (Unix only)
    group: "www-data"                  # Optional: File group (Unix only)
    recursive: true                    # Optional: Apply permissions/ownership recursively
```

## Glob Pattern Support

The `src` field supports standard glob patterns for matching multiple files:
- `*` - Matches any sequence of characters (except path separator)
- `?` - Matches any single character
- `[abc]` - Matches any character in the set
- `[a-z]` - Matches any character in the range

**Examples:**
- `src: ./configs/*.yaml` - All YAML files in configs directory
- `src: ./logs/app-*.log` - All log files starting with "app-"
- `src: ./files/data-[0-9].txt` - Files like data-0.txt, data-1.txt, etc.
- `src: ./dir/*` - All entries matching inside `dir` (matched subdirectories are copied recursively)

When multiple items match a pattern:
- Destination is treated as a directory (a trailing `/` is appended automatically when multiple matches exist)
- Each matched entry is copied under its basename
- Permissions and ownership are applied to transferred paths on Unix targets

## Requirements

- Source files or directories must exist on the controller machine running Anthesis
- Supports `ssh`, `winrm`, and `local` connectors
- Missing parent/destination directories on the target machine are created automatically

## Examples

```yaml
# Deploy single configuration file
- name: deploy-app-config
  module: transfer
  config:
    src: ./config/production.yml
    dest: /etc/myapp/config.yml
    mode: "644"

# Copy executable binary
- name: deploy-binary
  module: transfer
  config:
    src: ./build/myapp
    dest: /usr/local/bin/myapp
    mode: "755"

# Transfer file with ownership
- name: deploy-web-config
  module: transfer
  config:
    src: ./nginx.conf
    dest: /etc/nginx/sites-available/myapp
    mode: "644"
    owner: "root"
    group: "root"

# Transfer multiple files using glob pattern
- name: deploy-configs
  module: transfer
  config:
    src: ./configs/*.yaml
    dest: /etc/myapp/
    mode: "644"
    owner: "root"
    group: "root"

# Transfer all log files
- name: backup-logs
  module: transfer
  config:
    src: ./logs/app-*.log
    dest: /backup/logs/
    mode: "644"

# Transfer all files from directory
- name: deploy-static-files
  module: transfer
  config:
    src: ./static/*
    dest: /var/www/html/
    mode: "644"
    owner: "www-data"
    group: "www-data"

# Transfer specific pattern with recursive permissions
- name: deploy-data-files
  module: transfer
  config:
    src: ./data/file-[0-9]*.txt
    dest: /opt/app/data/
    mode: "640"
    recursive: true
```