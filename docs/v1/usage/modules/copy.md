# Copy Module (`copy`)

The Copy module copies files on the target host (target-to-target). Unlike the `transfer` module which transfers files from the local controller machine to a target host (via SSH/SCP, WinRM, or local copy), `copy` operates entirely on the target filesystem.

## Cross-Platform Support

The module detects the target OS and uses the appropriate commands:

- **Linux/macOS**: `cp`, `chmod`, `chown`, `stat`, `find`, `cmp`
- **Windows**: `Copy-Item`, `icacls`, `Get-Acl`, `Get-ChildItem`, `Get-FileHash`

## Idempotency

The module is idempotent:

- Existing destination files are not overwritten unless `force: true` is set.
- With `force: true`, a file is only overwritten when its content differs from the source; identical files are skipped.
- Recursive directory copies merge into an existing destination: missing entries are copied, existing entries are preserved unless changed and `force: true`, and destination-only files are never deleted.
- When `mode` or `owner` are specified, the module checks whether the current permissions/ownership match the desired values (`group` is evaluated and applied only when `owner` is also set). If they don't match, only the permission/ownership update is performed.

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
    recursive: false                        # Optional: Copy/merge directories recursively
    force: false                            # Optional: Overwrite differing files when true
    include_hidden: false                   # Optional: Include dot-prefixed entries in glob matches
```

## Glob Pattern Support

The `src` field supports standard glob patterns, matching the behavior of the `file` and `transfer` modules:

- `*` — Matches any sequence of characters (except path separator)
- `?` — Matches any single character
- `[abc]` — Matches any character in the set

By default, glob wildcards do not match names beginning with `.` (such as `.htaccess`). Set `include_hidden: true` to include them. Explicit dot paths such as `.env` or `.env*` always match regardless of `include_hidden`, and `.`/`..` are never returned.

```yaml
# Copy all .conf files, including hidden ones
- name: copy-configs
  module: copy
  config:
    src: "/tmp/config/*.conf"
    dest: "/etc/myapp/"
    include_hidden: true
```

When multiple files match a glob pattern, each file is copied to the destination. If the destination ends with `/`, each file is copied with its original basename.

## Copying Directory Contents

Use a trailing `/*` on a directory source with `recursive: true` and `include_hidden: true` to merge a directory's contents into a destination directory:

```yaml
- name: seed DokuWiki data directory
  module: copy
  config:
    src: /var/www/dokuwiki/data/*
    dest: /mnt/data/dokuwiki_data/
    recursive: true
    include_hidden: true
```

Behavior:

- Copies all top-level entries including dotfiles, preserving nested directories and nested dotfiles
- Merges into an existing destination directory; destination-only files are preserved
- Preserves symlinks as symlinks without following them
- Copies an empty directory if `src` is the directory itself; if a glob matches nothing, the step is a no-op

## Idempotency in Detail

| Scenario | `force: false` (default) | `force: true` |
|----------|-------------------------|---------------|
| Dest doesn't exist | Copy + set mode/owner | Copy + set mode/owner |
| Dest exists, content identical | Skip copy; reconcile mode/owner if needed | Skip copy; reconcile mode/owner if needed |
| Dest exists, content differs | Keep destination; reconcile mode/owner if configured | Overwrite + set mode/owner |
| Recursive destination directory exists | Copy missing entries only; reconcile metadata if needed | Copy missing entries and overwrite differing files; reconcile metadata if needed |
| Destination-only files | Preserved | Preserved |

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

# Update changed files; identical files are skipped
- name: update-config
  module: copy
  config:
    src: "/tmp/new-configs/app.conf"
    dest: "/etc/myapp/app.conf"
    force: true
    mode: "640"
    owner: "myapp"
    group: "myapp"

# Recursively merge a directory tree into an existing destination
- name: sync-templates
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
