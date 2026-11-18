# Syntax Guide

Complete reference for Anthesis playbook and inventory syntax.

This section covers the syntax requirements and capabilities for playbooks, inventories, variables, and common workflows.

*   [Playbook Syntax](playbook.md) - Learn how to define tasks and structure playbooks.
*   [Macro Syntax](macros.md) - Reuse step templates with parameterized macro invocations.
*   [Inventory Syntax](inventory.md) - Learn how to set up targeting and hosts.
*   [Host Range Syntax](ranges.md) - Manage multiple hosts efficiently with numeric ranges.
*   [Selector Syntax](selectors.md) - Organize hosts dynamically.
*   [Variables and Facts](variables.md) - Understanding runtime facts, register conditions, and conditional execution.
*   [Examples](examples.md) - Ready-to-go snippets and examples spanning multi-server deployments and mixed environments.

## Step Fields Summary

- `targets`: Optionally narrow execution for a step to the intersection of the playbook's targets and the listed hosts or groups
- `depends_on`: List of step names that must complete first
- `when`: Condition string (e.g., `"facts.os == 'Linux'"`)
- `register`: Variable name to store the step's result
- `fail_fast` / `max_fail_percentage`: Optional failure policy overrides to halt the playbook at the step barrier when host failures breach a threshold (see [Playbook Syntax](playbook.md#failure-policy-fail_fast-and-max_fail_percentage))
- `as`: Optional privilege declaration — `user`, `escalate`, `method`, a user shorthand like `as: deploy`, or the mode shorthands `none`/`inherit` (see [Playbook Syntax](playbook.md#privilege-and-escalation-as))
- `config`: Configuration specific to the chosen module

## Inventory Syntax

### Minimal Inventory

```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: my-inventory
  description: "My inventory description"

hosts:
  - hostname: server1
    address: 192.168.1.10
    user: admin
```

**Required fields:**
- `apiVersion`: Recommended `anthesis/v1` for explicit documents
- `kind`: Must be `Inventory`
- `metadata.name`: Unique inventory name
- `metadata.description`: Optional description of this inventory
- `hosts`: List of hosts
- `hosts[].hostname`: Unique identifier for the host (can use range syntax `[start..end]`)
- `hosts[].address`: IP address or hostname
- `hosts[].user`: (Optional) SSH/WinRM username
- `hosts[].password`: (Optional) Login password or SSH passphrase
- `hosts[].sudo_password`: (Optional) User's sudo authorization password
- `hosts[].tags`: (Optional) Key-value pairs for quick filtering
- `hosts[].groups`: (Optional) Static list of groups this host belongs to

### Complete Inventory Structure

```yaml
apiVersion: anthesis/v1
kind: Inventory

metadata:
  name: production-env               # Inventory name
  description: "Prod servers"        # Optional description
  version: "1.0.0"                   # Optional
  labels:                            # Optional: For filtering
    environment: production
    team: platform

hosts:
  - hostname: web-01                 # Unique host ID (can contain ranges)
    address: 192.168.1.10            # IP or hostname
    port: 22                         # SSH port (default: 22)
    user: admin                      # Username for connection
    password: Password123!           # SSH or WinRM Password
    sudo_password: adminpassword     # Password required for elevation
    connector_type: ssh              # ssh, winrm, or local
    auth_method: ssh_key             # ssh_key or password
    key_file: ~/.ssh/id_rsa          # Path to SSH private key
    tags:                            # Tags array mostly used for selectors 
      role: web
    groups:                          # Optional: Host groups (static layout)
      - webservers
      - production
    metadata:                        # Optional: Custom string key/value metadata
      datacenter: us-east-1
    vars:                            # Optional: Host-level variables (any YAML type)
      max_workers: 4

groups:
  webservers:                        # Group name
    selector:                        # Match hosts by criteria (array of strings)
      - "role=web"
    vars:                            # Group variables
      nginx_port: 80
      ssl_enabled: true
    scaling:                         # Optional: Advisory scaling metadata (stored/displayed by CLI; not enforced at runtime)
      min: 1
      max: 10
      auto: true
    constraints:                     # Optional: Advisory constraint annotations (stored/displayed by CLI; not evaluated at runtime)
      - "memory > 4gb"
```

## Module Configuration

See `docs/v1/usage/modules.md` for module-level details. Core playbook structure is:

- `module`: debug, file, package, service, shell, transfer, etc.
- `config`: module-specific option map.
- `when`: condition expressions using facts and variables.
- `depends_on`: step ordering.
- `register`: capture output metadata.

### Playbook Lifecycle

- `anthesis plan <playbook> --inventories <inventory>` preview changes
- `anthesis apply <playbook> --inventories <inventory>` apply changes

### Conditional Execution

Use `when` for branch selection:

```yaml
- name: only-linux
  module: shell
  when: "facts.os == 'Linux'"
  config:
    command: "echo linux"
```

### Variables

Use `vars` at playbook-level, group-level (`groups.<name>.vars`), or host-level (`hosts[].vars`). Variables are referenced with `{{ ... }}` placeholders:

```text
{{ app_user }}
{{ facts.os }}
{{ step_var.stdout }}
```

## See Also
- [Selectors](selectors.md)
- [Ranges](ranges.md)

### Basics Checklist

- Prefer `apiVersion: anthesis/v1` and `kind: Playbook` for explicit documents.
- Use valid `module` values and their `config` blocks.
- Use `targets` to select inventories/groups/hosts.
- Use glob patterns in `file` module paths for multi-target operations.

## Next Steps

- [Modules](../modules.md)
- [Usage](../usage.md)
- [Error Guide](../error-guide.md)

