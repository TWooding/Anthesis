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

Every registered step variable includes:
- `{{ variable.changed }}` - Boolean indicating if the step made changes
- `{{ variable.success }}` - Boolean (`true` when the step completed and was registered)

In addition, all keys from the module's `Details` map are merged at the top level of the registered variable. For example, the `shell` module adds:
- `{{ variable.stdout }}` - Standard output (`shell` module)
- `{{ variable.stderr }}` - Standard error (`shell` module)
- `{{ variable.exit_code }}` - Command exit code (`shell` module)
- `{{ variable.command }}`, `{{ variable.duration }}`, `{{ variable.reported_change }}` (`shell` module)

Other modules expose module-specific fields (such as `packages_status` on `package` or `is_active` on `service` — see each module's documentation).

## Using Variables

Variables use `{{ variable_name }}` syntax (with optional fallback filter `{{ variable_name | default('fallback') }}`).

For host-scoped values, later sources override earlier ones in this order:
1. Playbook `vars` section
2. Inventory group `vars` (merged in the order the host lists its groups)
3. Inventory host `metadata` (string key/values not starting with `_`)
4. Inventory host `vars`

Additional namespaces and dynamic values:
- Registered step results (`register: <name>`)
- System facts (`{{ facts.<field> }}`)
- Inventory secrets — `{{ secrets.<name> }}`; masked at every output sink (see [Secrets](../security.md#secrets))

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
- `facts.hostname`: Target system's hostname (note: for non-Windows `local` connections / `localhost`, defaults to `"localhost"`)
- `facts.os`: Operating system name (`Linux`, `Windows`, `Darwin`, or Go `GOOS` for local non-Windows targets)
- `facts.os_family`: OS family (`Linux`, `Windows`, `Darwin`, `Unix`)
- `facts.os_version`: OS version string
- `facts.architecture`: System architecture (`x86_64`/`amd64`, `arm64`, etc.)
- `facts.kernel`: Kernel version (collected on remote Linux and Windows targets)
- `facts.distribution`: Linux distribution ID from `/etc/os-release` (lowercase: `ubuntu`, `debian`, `centos`, etc.; remote Linux only)
- `facts.distribution_version`: Distribution version (remote Linux and Windows)
- `facts.cpu_count`: Number of CPU cores
- `facts.memory_total`: Total system memory (remote Linux and Windows)
- `facts.disk_total`: Total disk space on root/system drive (remote Linux and Windows)
- `facts.ip_address`: Primary IP address (remote Linux and Windows)
- `facts.mac_address`: Primary MAC address (remote Linux and Windows)
- `facts.inventory_hostname`: Host ID from inventory
- `facts.connection_type`: Connection protocol used (`ssh`, `winrm`, `local`)
- `facts.user`: Username configured for the connection
- `facts.tags.<key>`: Value of the host's inventory tag `<key>` (see [Host Tags](#host-tags))
- `facts.date_time.<field>`: UTC timestamp captured once when facts are collected:
  - `facts.date_time.iso8601`: RFC3339 timestamp (e.g. `2026-12-29T13:45:12Z`)
  - `facts.date_time.iso8601_basic_short`: compact timestamp for filenames (e.g. `20261229T134512`)
  - `facts.date_time.epoch`: Unix epoch seconds
  - `facts.date_time.date`: UTC date (`YYYY-MM-DD`)
  - `facts.date_time.time`: UTC time (`HH:MM:SS`)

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

Tag values are always strings. When applying, a host that does not have the tag fails `{{ facts.tags.<key> }}` substitution with an error listing the available tags (in `when` expressions, a missing tag fails with a variable-not-found error), rather than substituting an empty value; `plan` logs a warning and shows the `{{ }}` text unsubstituted. Tags remain available when a host's facts could not be collected.

## Nested References

`{{ }}` references can reach into nested values with any number of dots, such as `{{ facts.tags.env }}` or `{{ result.details.key }}`. Every part between the dots must be non-empty. Referencing a missing key reports the keys that exist at that level, and descending into a value that is not a map is a type error.

## Conditional Execution

Use `when` to run steps conditionally.

**Supported Operators:**
- Comparison: `==`, `!=`, `>`, `<`, `>=`, `<=`
- Strings: `contains` (e.g., `facts.os contains 'Lin'`)
- Logic: `&&` or `and` (AND), `||` or `or` (OR), unary `!` or `not` (NOT)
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