# Copy Module (`copy`)

The Copy module copies files on the remote host (remote-to-remote). Unlike the `transfer` module which copies from the local machine to a remote host via SCP, `copy` operates entirely on the target filesystem.

## Configuration

```yaml
- name: copy-binary
  module: copy
  config:
    src: "/tmp/extract/bin/myapp"          # Required: Source path or glob pattern
    dest: "/usr/local/bin/myapp"            # Required: Destination path
    mode: "755"                             # Optional: File permissions (octal)
    owner: "root"                           # Optional: File owner (Unix only)
    group: "root"                           # Optional: File group (Unix only)
    recursive: false                        # Optional: Copy directories recursively
    force: false                            # Optional: Overwrite existing files
```

## Glob Pattern Support

The `src` field supports standard glob patterns, matching the behavior of the `file` and `transfer` modules:

- `*` — Matches any sequence of characters (except path separator)
- `?` — Matches any single character
- `[abc]` — Matches any character in the set

When multiple files match a glob pattern, each file is copied to the destination. If the destination is a directory (ending with `/`), each file is copied with its original basename.

```yaml
# Copy all RPMs to a directory
- name: copy-rpms
  module: copy
  config:
    src: "/tmp/extract/*.rpm"
    dest: "/opt/packages/"
    mode: "644"
```

## Examples

```yaml
# Copy a single binary and set permissions
- name: install-binary
  module: copy
  config:
    src: "/tmp/build/myapp"
    dest: "/usr/local/bin/myapp"
    mode: "755"
    owner: "root"
    group: "root"

# Copy all binaries from an extracted archive
- name: copy-binaries
  module: copy
  config:
    src: "/tmp/extract/usr/bin/microshift*"
    dest: "/usr/bin/"
    mode: "755"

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

- [`transfer`](transfer.md) — Copies files from the local machine to a remote host via SCP
- [`file`](file.md) — Manages file state (create, remove, permissions, content)
