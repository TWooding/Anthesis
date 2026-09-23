# Package Module (`package`)

The Package module manages software packages across different package managers and operating systems.

## Supported Package Managers

- **Linux**: apt (Debian/Ubuntu), yum/dnf (RedHat/CentOS/Fedora), pacman (Arch)
- **macOS**: Homebrew (brew)
- **Windows**: Chocolatey (choco), Windows Package Manager (winget)

## Configuration

```yaml
- name: install-packages
  module: package
  targets: "all"
  config:
    packages:                           # Required: List of packages
      - name: "nginx"                   # Required: Package name
        state: "present"                # Required: present, absent, latest, query
        version: "1.18.0"               # Optional: Specific version
        package_manager: "auto"         # Optional per-package override (same valid values as top level)
    update_cache: true                  # Optional: Update package cache before check/install
    allow_restart: false                # Optional: Allow package system-initiated restart (semantically supported)
    package_manager: "auto"             # Optional: Force specific package manager
    options:                            # Optional: Extra command-line flags to pass to the package manager
      - "-o Dpkg::Options::='--force-confdef'"
      - "-o Dpkg::Options::='--force-confold'"
```

Supported package manager values in code:
- auto, apt, yum, dnf, pacman, zypper, brew, chocolatey, winget


## States

- `present`: Install package if not already installed
- `absent`: Remove package if installed
- `latest`: Install or upgrade to latest version
- `query`: Check installation status without changing anything (read-only)

## Registered Variables (Details)

All states return the following fields in the step's registered variable (via `register`):

| Field | Type | Description |
|-------|------|-------------|
| `package_manager` | string | The detected or specified package manager |
| `results` | []string | List of action messages (e.g. "Package nginx present") |
| `packages_status` | map[string]bool | Per-package installation status (`true` = installed, `false` = not installed) |

Use `query` with `register` + `when` for conditional logic:

```yaml
- name: check-prerequisites
  module: package
  register: pkg_check
  config:
    packages:
      - name: nginx
        state: query
      - name: curl
        state: query

- name: install-if-missing
  module: package
  when: "pkg_check.packages_status.nginx != true"
  config:
    packages:
      - name: nginx
        state: present
```

## Advanced Package Management

It is important to remember that certain non-interactive contexts (like APT updates) can get blocked if there are pending configuration file conflict resolution menus. 

You can force `dpkg` to keep old configurations without prompting by appending extra options using the `options` key:

```yaml
- name: Force apt install without prompting
  module: package
  config:
    package_manager: apt
    options:
      - "-o Dpkg::Options::='--force-confdef'"
      - "-o Dpkg::Options::='--force-confold'"
    packages:
      - name: zabbix-agent2
        state: latest
```

## Examples

```yaml
# Install multiple packages
- name: install-dev-tools
  module: package
  config:
    packages:
      - name: git
        state: present
      - name: curl
        state: present
      - name: wget
        state: present
    update_cache: true

# Remove unwanted packages
- name: remove-unnecessary-packages
  module: package
  config:
    packages:
      - name: telnet
        state: absent
      - name: ftp
        state: absent

# Query package status (read-only, no changes)
- name: check-services-installed
  module: package
  register: pkg_status
  config:
    packages:
      - name: nginx
        state: query
      - name: postgresql
        state: query

- name: report-status
  module: debug
  config:
    message: "nginx installed: {{ pkg_status.packages_status.nginx }}"

# Mix query and present in one step
- name: ensure-and-check
  module: package
  register: result
  config:
    packages:
      - name: curl
        state: present
      - name: htop
        state: query
```