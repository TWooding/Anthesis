# Variables and Facts

## Playbook Variables

Define variables in the playbook's `vars` section:

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: my-playbook
  version: "1.0.0"
  description: "Example with variables"

vars:
  app_user: "appuser"
  app_port: 8080
  install_path: "/opt/myapp"

targets:
  - production

steps:
  - name: show-variable
    module: debug
    config:
      message: "User is {{ app_user }} on port {{ app_port }}"

  - name: create-user-dir
    module: file
    config:
      path: "{{ install_path }}"
      state: directory
```

## Registered Variables

You can save step results using `register` and access them in subsequent steps:

```yaml
steps:
  - name: get-hostname
    module: shell
    register: hostname_result
    config:
      command: "hostname"

  - name: show-hostname
    module: debug
    config:
      message: "Hostname is {{ hostname_result.stdout }}"
```

**Register Result Structure:**

Registered variables contain the following fields:
- `{{ variable.stdout }}` - Standard output from the command
- `{{ variable.stderr }}` - Standard error output
- `{{ variable.exit_code }}` - Command exit code (0 = success)
- `{{ variable.success }}` - Boolean indicating if step succeeded
- `{{ variable.changed }}` - Boolean indicating if step made changes

## Using Variables

Variables use `{{ variable_name }}` syntax and can come from:
1. Playbook `vars` section
2. Inventory group variables
3. Inventory host variables
4. Registered step results
5. System facts
6. Inventory secrets — `{{ secrets.<name> }}`; masked at every output sink
   (see [Secrets](../security.md#secrets))

## System Facts

Facts are automatically collected from each host:

```yaml
steps:
  - name: show-system-info
    module: debug
    config:
      message: "{{ facts.hostname }} runs {{ facts.os }}"

  - name: linux-only-task
    module: package
    when: "facts.os_family == 'Linux'"
    config:
      packages:
        - name: apt-transport-https
```

**Available facts:**
- `facts.hostname`: The system's hostname
- `facts.os`: Operating system name (Linux, Windows, Darwin)
- `facts.os_family`: OS family (Linux, Windows, Darwin, Unix)
- `facts.os_version`: OS version string
- `facts.architecture`: System architecture (x86_64, arm64, etc.)
- `facts.kernel`: Kernel version
- `facts.distribution`: Linux distribution ID from `/etc/os-release` (lowercase: `ubuntu`, `debian`, `centos`, etc.)
- `facts.distribution_version`: Distribution version
- `facts.cpu_count`: Number of CPU cores
- `facts.memory_total`: Total system memory
- `facts.disk_total`: Total disk space on root filesystem
- `facts.ip_address`: Primary IP address
- `facts.inventory_hostname`: Host ID from inventory
- `facts.connection_type`: Connection protocol used (ssh, winrm, local)
- `facts.user`: Username used for connection
- `facts.tags.<key>`: Value of the host's inventory tag `<key>` (see [Host Tags](#host-tags))

## Host Tags

The `tags` set on a host in the inventory are available per host as `facts.tags.<key>`, both in `{{ }}` substitution and in `when` conditions. This lets one playbook adapt to each machine without separate steps per environment:

```yaml
# inventory
hosts:
  - hostname: web-01
    address: 10.0.1.10
    tags:
      env: prod
  - hostname: web-02
    address: 10.0.1.11
    tags:
      env: dev
```

```yaml
# playbook
steps:
  - name: write-app-image
    module: file
    config:
      path: ~/app/image.txt
      state: file
      content: "registry.example.com/myapp:{{ facts.tags.env }}"   # myapp:prod on web-01, myapp:dev on web-02

  - name: prod-only-hardening
    module: shell
    when: "facts.tags.env == 'prod'"
    config:
      command: "echo hardening"
```

Tag values are always strings. When applying, a host that does not have the tag fails that step with an error listing the tags it does have, rather than substituting an empty value; `plan` logs a warning and shows the `{{ }}` text unsubstituted. Tags remain available when a host's facts could not be collected.

## Nested References

`{{ }}` references can reach into nested values with any number of dots, such as `{{ facts.tags.env }}` or `{{ result.details.key }}`. Every part between the dots must be non-empty. Referencing a missing key reports the keys that exist at that level, and descending into a value that is not a map is a type error.

## Conditional Execution

Use `when` to run steps conditionally.

**Supported Operators:**
- Comparison: `==`, `!=`, `>`, `<`, `>=`, `<=`
- Strings: `contains` (e.g., `facts.os contains 'Lin'`)
- Logic: `&&` or `and` (AND), `||` or `or` (OR)
- Parentheses: `( ... )` for grouping

```yaml
steps:
  # Run only on Linux
  - name: install-apt-package
    module: package
    when: "facts.os == 'Linux'"
    config:
      packages:
        - name: nginx

  # Run only on Ubuntu
  - name: ubuntu-specific
    module: shell
    when: "facts.distribution == 'ubuntu'"
    config:
      command: "apt update"

  # Check multiple conditions
  - name: prod-linux
    module: service
    when: "facts.os == 'Linux' && facts.os_family == 'Linux'"
    config:
      name: nginx
      state: started
```