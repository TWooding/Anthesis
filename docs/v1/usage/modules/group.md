# Group Module (`group`)

The Group module manages local user groups across different operating systems.

## Configuration

```yaml
- name: ensure-group
  module: group
  config:
    name: "developers"               # Required: Group name
    state: present                   # Optional: present, absent (default: present)
    gid: 1001                        # Optional: Group ID (Linux only)
    system: false                    # Optional: Create a system group (Linux only)
    members:                         # Optional: List of usernames to manage
      - alice
      - bob
    append: false                    # Optional: Append to existing members (default: false)
```

## Platform Support

- **Linux**: Full support using `groupadd`, `groupmod`, `groupdel`, `usermod`, and `gpasswd`.
- **macOS**: Partial remote support — group state is read via `dscl` and basic remote group creation uses `dseditgroup -o create` (without `gid`/`system`); group deletion, GID changes, and member sync rely on Linux utilities (`groupdel`/`groupmod`/`usermod`/`gpasswd`).
- **Windows**: Support for local group creation, deletion, and membership via `net localgroup`.

## Examples

```yaml
# Create group with GID (Linux)
- name: create-app-group
  module: group
  config:
    name: appgroup
    state: present
    gid: 1200

# Ensure group absent
- name: remove-app-group
  module: group
  config:
    name: appgroup
    state: absent

# Add members to existing group (append)
- name: add-interactive-users
  module: group
  config:
    name: developers
    state: present
    members:
      - alice
      - bob
    append: true
```