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
        state: "present"                # Required: present, absent, latest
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
```