# Copy Module (`copy`)

The Copy module copies files on the target host (target-to-target). Unlike the `transfer` module which transfers files from the local controller machine to a target host (via SSH/SCP, WinRM, or local copy), `copy` operates entirely on the target filesystem.

## Cross-Platform Support

The module detects the target OS and uses the appropriate commands:

- **Linux/macOS**: `cp`, `chmod`, `chown`, `stat`
- **Windows**: `Copy-Item`, `icacls`, `Get-Acl`

## Idempotency

The module is idempotent by default — it checks if the destination file already exists before copying. If the file exists and `force` is not set, the copy is skipped and the step reports "already exists".

When `mode` or `owner` are specified, the module also checks if the current permissions/ownership match the desired values (`group` is evaluated and applied only when `owner` is also set). If they don't match, only the permission/ownership update is performed (no re-copy).

Use `force: true` to always overwrite the destination, even if it already exists.

## Configuration

```yaml
- name: copy-binary
  module: copy
  config:
    src: "/tmp/extract/bin/myapp"          # Required: Source path or glob pattern
    dest: "/usr/local/bin/myapp"            # Required: Destination path or directory (ending with /)
    mode: "755"                             # Optional: File permissions (octal, Unix only)
    owner: "root"                           # Optional: File owner (Unix only)
    group: "root"                           # Optional: File group (Unix only; requires owner to be set)
    recursive: false                        # Optional: Copy directories recursively
    force: false                            # Optional: Overwrite even if dest exists and matches
```

## Glob Pattern Support

The `src` field supports standard glob patterns, matching the behavior of the `file` and `transfer` modules:

- `*` — Matches any sequence of characters (except path separator)
- `?` — Matches any single character
- `[abc]` — Matches any character in the set

When multiple files match a glob pattern, each file is copied to the destination. If the destination ends with `/`, each file is copied with its original basename.

```yaml
# Copy all RPMs to a directory
- name: copy-rpms
  module: copy
  config:
    src: "/tmp/extract/*.rpm"
    dest: "/opt/packages/"
    mode: "644"
```

## Idempotency in Detail

| Scenario | `force: false` (default) | `force: true` |
|----------|-------------------------|---------------|
| Dest doesn't exist | Copy + set mode/owner | Copy + set mode/owner |
| Dest exists, mode/owner match | Skip (no changes) | Overwrite + set mode/owner |
| Dest exists, mode differs | Set mode only (no re-copy) | Overwrite + set mode/owner |
| Dest exists, owner differs | Set owner only (no re-copy) | Overwrite + set mode/owner |

## Examples

```yaml
# Copy a single binary and set permissions (idempotent — skips if already exists)
- name: install-binary
  module: copy
  config:
    src: "/tmp/build/myapp"
    dest: "/usr/local/bin/myapp"
    mode: "755"
    owner: "root"
    group: "root"

# Copy all binaries from an extracted archive (glob pattern)
- name: copy-binaries
  module: copy
  config:
    src: "/tmp/extract/usr/bin/microshift*"
    dest: "/usr/bin/"
    mode: "755"

# Force overwrite existing files
- name: update-config
  module: copy
  config:
    src: "/tmp/new-configs/app.conf"
    dest: "/etc/myapp/app.conf"
    force: true
    mode: "640"
    owner: "myapp"
    group: "myapp"

# Copy a directory recursively
- name: copy-configs
  module: copy
  config:
    src: "/tmp/templates/nginx"
    dest: "/etc/nginx"
    recursive: true
    force: true

# Copy service files and set permissions
- name: install-service-files
  module: copy
  config:
    src: "/tmp/extract/usr/lib/systemd/system/microshift*.service"
    dest: "/etc/systemd/system/"
    mode: "644"
    owner: "root"
    group: "root"
```

## Related Modules

- [`transfer`](transfer.md) — Copies files from the local controller machine to a target host
- [`file`](file.md) — Manages file state (create, remove, permissions, content)
