# File Module (`file`)

The File module handles file and directory operations across different operating systems.

## Configuration

```yaml
- name: create-config-file
  module: file
  config:
    path: /etc/myapp/config.yml        # Required: File/directory path, supports wide glob patterns (e.g. /tmp/*.log)
    state: file                        # Required: file, absent, directory, link, hard
    src: /etc/myapp/config.current     # Required for state: link or hard
    mode: "644"                        # Optional: File permissions (octal)
    owner: root                        # Optional: File owner (Unix only)
    group: root                        # Optional: File group (Unix only)
    content: "# Configuration content" # Optional: File content
    backup: true                       # Optional: Backup existing file
    recursive: true                    # Optional: Create parent directories
    force: false                       # Optional: Force overwrite
```

## States

- `file`: Ensure file exists (creates parent directories if needed)
- `directory`: Ensure directory exists (creates parent directories if needed)
- `absent`: Remove file or directory (`recursive` controls directory recursion)
- `link`: Ensure symbolic link exists at `path` and points to `src`; if existing path is non-symlink, set `force: true` to replace
- `hard`: Ensure hard link exists at `path` and points to `src` (must be file); if existing path is non-hardlink, set `force: true` to replace

## Additional options

- `force`: Optional bool. When true, will replace existing conflicting paths for `file`, `link`, `hard`, `directory`, and `absent` operations.
- `backup`: Optional bool. Default false. Not yet implemented in `Apply`, but validated in config.

## Glob Pattern Support

The `path` field supports standard glob patterns to manage multiple files remotely at once:
- `*` - Matches any sequence of characters (except path separator)
- `?` - Matches any single character
- `[abc]` - Matches any character in the set
- `[a-z]` - Matches any character in the range

**Limitations with certain states:** 
- If using `state: absent` or updating `mode` / `owner`, the pattern matches existing resources gracefully. 
- You cannot define creation tasks (`state: file`, `state: directory`, `state: link`, `state: hard`) on target patterns that do not resolve to existing locations (as it lacks an exact name to create). Attempts to "ensure exist" on unmatched glob patterns will just cleanly skip as "didn't match any files".

**Note:** To copy files from the local machine to remote machines, use the `transfer` module instead.

## Examples

```yaml
# Create a directory
- name: create-app-directory
  module: file
  config:
    path: /opt/myapp
    state: directory
    mode: "755"

# Remove temporary files using glob patterns
- name: cleanup-temp-all
  module: file
  config:
    path: /tmp/*.tmp
    state: absent

# Update all config file permissions
- name: secure-configs
  module: file
  config:
    path: /etc/myapp/conf.d/*.conf
    mode: "0600"

# Create a configuration file
- name: deploy-config
  module: file
  config:
    path: /etc/myapp/app.conf
    state: file
    mode: "644"
    content: |
      server_port=8080
      debug=false

# Create or update a symbolic link
- name: activate-current-config
  module: file
  config:
    path: /etc/myapp/config.yml
    state: link
    src: /etc/myapp/releases/config-v2.yml

# Create a hard link
- name: create-hard-link-to-binary
  module: file
  config:
    path: /usr/local/bin/myapp
    state: hard
    src: /opt/myapp/bin/myapp
    force: true

# Remove temporary files
- name: cleanup-temp
  module: file
  config:
    path: /tmp/installation
    state: absent
    recursive: true
```