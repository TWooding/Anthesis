# Group Module (`group`)

The Group module manages local user groups across different operating systems.

## Configuration

```yaml
- name: ensure-group
  module: group
  config:
    name: "developers"               # Required: Group name
    state: present                   # Optional: present, absent (default: present)
    gid: 1001                        # Optional: Group ID (Unix/macOS only)
    system: false                    # Optional: Create a system group (Linux only)
    members:                         # Optional: List of usernames to manage
      - alice
      - bob
    append: false                    # Optional: Append to existing members (default: false)
```
    gid: 1001                        # Optional: Group ID (Unix/macOS only)
    system: false                    # Optional: Create a system group (Linux only)
    members:                         # Optional: List of usernames to manage
      - alice
      - bob
    append: false                    # Optional: Append to existing members (default: false)
```

## Platform Support

- **Linux**: Full support using `groupadd`, `groupmod`, and `groupdel`.
- **macOS**: Full support using `dscl` and `dseditgroup`.
- **Windows**: Basic support for group creation and membership using `net localgroup`.

## Examples

```yaml
# Create group (Linux/macOS)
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