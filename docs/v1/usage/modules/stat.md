# Stat Module (`stat`)

The Stat module inspects file, directory, device, and symlink metadata on a target host without making changes. Use it with `register` and `when` to make decisions based on whether a path exists, what type it is, or whether a directory has contents.

## Configuration

```yaml
- name: check-app-directory
  module: stat
  register: app_dir
  config:
    path: /opt/myapp          # Required: path to inspect (supports a leading ~)
    follow: false             # Optional: follow symlinks when inspecting (default: false)
```

- `path`: Required. Path to inspect. A leading `~` expands to the home directory of the connecting user.
- `follow`: Optional. Default `false`. When `false`, a symlink is reported as a link rather than its target. When `true`, `exists`, `is_file`, `is_dir`, `size`, `mode`, `owner`, and `group` describe the link target; `is_link` and `target` still describe the link itself.

## Behavior

- Read-only: `Plan` and `Apply` never modify the target, and `Changed` is always `false`.
- Missing paths are not errors. The module returns `exists: false` and the remaining fields use their zero values.
- A directory's `entry_count` includes all immediate entries, including hidden files. `has_contents` is `true` when a directory has at least one entry.
- Permissions and ownership are reported on Unix/Linux/macOS. Windows reports `exists`, type, link target, size, and owner; `mode` and `group` are empty and `entry_count` is available for directories.

## Registered Variables

When used with `register`, the result includes:

| Field | Type | Description |
|-------|------|-------------|
| `path` | string | Inspected path |
| `exists` | bool | Whether the path exists |
| `is_file` | bool | Regular file (according to `follow`) |
| `is_dir` | bool | Directory (according to `follow`) |
| `is_link` | bool | Path itself is a symbolic link |
| `target` | string | Symlink target, if the path is a symlink |
| `mode` | string | Octal permissions on Unix (e.g. `"0644"`) |
| `owner` | string | File owner |
| `group` | string | File group (Unix) |
| `size` | int64 | Size in bytes |
| `entry_count` | int | Number of immediate entries for directories |
| `has_contents` | bool | Directory has at least one entry |

## Examples

```yaml
# Check whether a file exists before acting
- name: check-sudo
  module: stat
  register: sudo_stat
  config:
    path: /usr/bin/sudo

- name: install-sudo
  module: package
  when: "!sudo_stat.exists"
  config:
    packages:
      - name: sudo
        state: present

# Check for a directory and inspect its contents
- name: check-data-directory
  module: stat
  register: data_dir
  config:
    path: /mnt/data/dokuwiki_data

- name: seed-data-directory
  module: shell
  when: "data_dir.is_dir && !data_dir.has_contents"
  config:
    command: "cp -a /var/www/dokuwiki/data/. /mnt/data/dokuwiki_data/"

# Inspect a symlink without following it
- name: check-data-link
  module: stat
  register: data_link
  config:
    path: /var/www/dokuwiki/data
    follow: false

- name: report-symlink
  module: debug
  when: "data_link.is_link"
  config:
    message: "Data link points to {{ data_link.target }}"
```
