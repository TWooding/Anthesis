# Package Module (`package`)

The Package module manages software packages across different package managers and operating systems.

## Supported Package Managers

- **Linux**: apt (Debian/Ubuntu), yum/dnf (RedHat/CentOS/Fedora), pacman (Arch), zypper (openSUSE/SLES)
- **macOS**: Homebrew (brew)
- **Windows**: Chocolatey (choco), Windows Package Manager (winget)

## Configuration

```yaml
- name: install-packages
  module: package
  targets:
    - all
  config:
    state: "present"                   # Optional: top-level default state for all packages (default: present)
    batch: true                        # Optional: batch checks and actions by state (fewer SSH round trips)
    packages:                           # Required (unless single-package top-level 'name' shorthand is used)
      - name: "nginx"                   # Required: Package name
        state: "present"                # Optional: present, absent, latest, query (overrides top-level state)
        options:                        # Optional: Per-package CLI flag tokens (non-batch mode only)
          - "--no-install-recommends"
    update_cache: true                  # Optional: Update package cache before check/install
    package_manager: "auto"             # Optional: Force specific package manager (auto, apt, yum, dnf, pacman, zypper, brew, chocolatey, winget)
    options:                            # Optional: Extra single-token CLI flags (no whitespace or shell quotes/metacharacters)
      - "--force-confdef"
      - "--force-confold"
```

> **Note:** Config fields `version`, `allow_restart`, and per-package `package_manager` are accepted by schema validation for forward compatibility, but are not currently acted upon during `plan` or `apply`. Single-package shorthand (`name: nginx` directly under `config:`) is also supported when `packages:` is omitted.

Supported package manager values in code:
- auto, apt, yum, dnf, pacman, zypper, brew, chocolatey, winget


## States

- `present`: Install package if not already installed
- `absent`: Remove package if installed
- `latest`: Install or upgrade to latest version
- `query`: Check installation status without changing anything (read-only)

## Registered Variables (Details)

The step's registered variable (via `register`) exposes the following fields:

| Field | Type | Description |
|-------|------|-------------|
| `package_manager` | string | The detected or specified package manager |
| `results` | []string | List of action messages |
| `packages_status` | map[string]bool | Per-package installation status (`true` = installed, `false` = not installed). Populated for `query` items in default mode, and for **all** packages when `batch: true`. |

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

## Top-Level State Default

Set `state` at the config level to avoid repeating it on every package. Per-package `state` overrides the top-level default when present:

```yaml
- name: manage-packages
  module: package
  config:
    state: present                      # default for all packages
    packages:
      - name: nginx                     # inherits present
      - name: curl                      # inherits present
      - name: telnet
        state: absent                   # overrides to absent
      - name: htop
        state: latest                   # overrides to latest
    update_cache: true
```

## Batch Mode

Set `batch: true` to group packages by state and run one command per group instead of one per package. This reduces SSH round trips significantly for large package lists:

- **Without batch** (default): N checks + up to N actions = up to 2N round trips
- **With batch**: 1 batched check (for managers with batch listing: `apt`, `yum`, `dnf`, `pacman`, `zypper`; falls back to per-package checks on `brew`, `chocolatey`, `winget`) + 1 batched install/remove per state group (`latest` batches missing installs and upgrades already-installed packages individually)

```yaml
- name: install-prerequisites
  module: package
  config:
    state: present
    batch: true
    packages:
      - name: rpm2cpio
      - name: cpio
      - name: curl
      - name: wget
      - name: ufw
      - name: conntrack
    update_cache: true
```

With `batch: true`, all 6 packages are checked in a single `dpkg-query` command and installed in a single `apt-get install -y pkg1 pkg2 pkg3...` command — 2 round trips instead of 12. Batched checks match package names exactly (a plan for `nginx` is not satisfied by an installed `nginx-light`), and `plan` lists an entry for every package in the list, matching what `apply` reports.

## Advanced Package Management

It is important to remember that certain non-interactive contexts (like APT updates) can get blocked if there are pending configuration file conflict resolution menus. 

You can pass extra single-token flags to the underlying package manager via `options` (each entry must be a single safe token without whitespace, quotes, or shell metacharacters):

```yaml
- name: Install minimal package set without recommended extras
  module: package
  config:
    package_manager: apt
    options:
      - "--no-install-recommends"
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