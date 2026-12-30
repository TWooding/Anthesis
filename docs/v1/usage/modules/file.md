# File Module (`file`)

The File module handles file and directory operations across different operating systems.

## Configuration

```yaml
- name: create-config-file
  module: file
  config:
    path: /etc/myapp/config.yml        # Required: File/directory path, supports glob patterns (e.g. /tmp/*.log) and a leading ~
    state: file                        # Required: file, absent, directory, link, hard
    src: /etc/myapp/config.current     # Required for state: link or hard (a leading ~ is also expanded)
    mode: "644"                        # Optional: File permissions (octal)
    owner: root                        # Optional: File owner (Unix only)
    group: root                        # Optional: File group (Unix only)
    content: "# Configuration content" # Optional: File content
    content_file: templates/app.conf   # Optional: Relative file template (disk, Git source, or Web UI template)
    backup: false                      # Optional: Validated in config (not yet implemented in Apply)
    recursive: true                    # Optional: Apply chmod/chown recursively (-R); on Windows, also required for recursive directory removal
    force: false                       # Optional: Force overwrite for file, link, and hard states
```

## States

- `file`: Ensure file exists (creates parent directories if needed)
- `directory`: Ensure directory exists (creates parent directories if needed)
- `absent`: Remove file or directory (removes directories recursively on Unix; on Windows, set `recursive: true` to remove non-empty directories)
- `link`: Ensure symbolic link exists at `path` and points to `src`; if existing path is non-symlink, set `force: true` to replace
- `hard`: Ensure hard link exists at `path` and points to `src` (must be file); if existing path is non-hardlink, set `force: true` to replace

## Additional options

- `force`: Optional bool. When true, skips content comparison to overwrite `file` targets and replaces conflicting existing paths for `link` and `hard` operations (`directory` and `absent` do not use `force`).
- `backup`: Optional bool. Default false. Not yet implemented in `Apply`, but validated in config.

## Variables in `content`

`content` supports Anthesis variables (`{{ variable }}`), facts (`{{ facts.hostname }}`), registered step results, and `{{ item }}` loop values. Substitution happens per host before the file is written, so one step can render different content for each host:

```yaml
- name: deploy-config
  module: file
  config:
    path: /etc/myapp/app.conf
    state: file
    content: |
      hostname={{ facts.hostname }}
      greeting={{ greeting }}
```

`content` also accepts scalar values (rendered as strings) and lists of lines (joined with newlines), which is useful when a variable resolves to a list of lines:

```yaml
- name: write-variable-content
  module: file
  config:
    path: /etc/myapp/lines.txt
    state: file
    content: "{{ my_lines }}"
```

### Content from a file template (`content_file`)

Use `content_file` to keep file content in a separate template instead of embedding it inline in YAML:

```yaml
- name: deploy-config
  module: file
  config:
    path: /etc/myapp/app.conf
    state: file
    owner: root
    group: root
    mode: "0644"
    content_file: templates/app.conf
```

- Relative paths use the same YAML syntax across every execution mode:
  - **CLI (`anthesis apply` / `plan`)**: resolved relative to the playbook file's directory on disk.
  - **Agent Mode (Git source)**: resolved relative to the playbook's directory inside the fetched Git commit tree.
  - **Web UI**: resolved from the **Templates** page (`/manage/templates`), matching the template name/path (for example `templates/app.conf` or `app.conf`) visible to the executing user or scheduled-job owner.
- Content is rendered per host with the same `{{ }}` variable, fact, and secret substitution as `content`.
- `content` and `content_file` are mutually exclusive.
- Relative `content_file` paths in Git Agent Mode and the Web UI never touch the controller OS filesystem and cannot escape the source root (`..`).
- Absolute `content_file` paths read the controller filesystem directly: they are rejected for remote Agent Mode sources and require the `playbook.local.exec` permission (admin by default) in the Web UI.
- The remaining `file` behavior (`state`, `mode`, `owner`, `group`, and content comparison) is unchanged.

## Home Directory Expansion (`~`)

A leading `~` in `path` and `src` expands to the home directory of the user Anthesis connects to the target as (the SSH, WinRM, or local user), not the home directory of any user the commands are escalated to:

| Path | Connecting user | Resolves to |
|------|-----------------|-------------|
| `~/test.txt` | `userA` on Linux | `/home/userA/test.txt` |
| `~/Library/x` | `userA` on macOS | `/Users/userA/Library/x` |
| `~\test.txt` | `userA` on Windows | `C:\Users\userA\test.txt` |
| `~` | `userA` on Linux | `/home/userA` |

- Only a bare `~` or `~` followed by a path separator is expanded. `~/` works on every platform; `~\` works on Windows only (on Linux and macOS a backslash is an ordinary filename character).
- `~user/...` (another user's home) is **not** expanded and is used literally. Use an absolute path instead.
- A `~` anywhere other than the start of the path is used literally.
- Expansion happens before glob patterns are resolved, so `~/logs/*.log` works.
- The home directory is looked up on the target host, so it is correct for remote hosts, not the machine running Anthesis. If it cannot be determined, the step fails with an error instead of creating a literal `~` path; use an absolute path in that case.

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
    state: file
    mode: "0600"

# Create a file in the connecting user's home directory (e.g. /home/userA/test.txt)
- name: create-home-file
  module: file
  config:
    path: "~/test.txt"
    state: file

# Link a dotfile from the home directory
- name: link-dotfile
  module: file
  config:
    path: "~/.config/myapp/config.yml"
    state: link
    src: "~/dotfiles/myapp/config.yml"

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