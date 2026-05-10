# Playbook Syntax

## Minimal Playbook

The absolute minimum you need for a working playbook:

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: my-first-playbook
  version: "1.0.0"

targets:
  - my-inventory

steps:
  - name: say-hello
    module: debug
    config:
      message: "Hello World!"
```

**Required fields:**
- `apiVersion`: Recommended `anthesis/v1` for explicit validation, but optional when the document structure is unambiguous.
- `kind`: Recommended `Playbook` for explicit documents; playbooks may omit `kind` if the document otherwise matches structure.
- `metadata.name`: Unique playbook name
- `metadata.version`: Semantic version string
- `metadata.labels`: (Optional) Map of label key-pairs
- `targets`: List of inventory names, hostnames, or group names
- `steps`: List of tasks to execute

## Complete Playbook Structure

```yaml
apiVersion: anthesis/v1              # Recommended "anthesis/v1"
kind: Playbook                       # Recommended "Playbook"

metadata:
  name: playbook-name                # Lowercase, hyphens allowed
  version: "1.0.0"                   # Recommended to use a semantic version string
  description: "What this does"      # Optional, but useful for documentation
  labels:                            # Optional: For querying/organization
    environment: production
    team: devops

vars:                                # Optional: Playbook-level variables
  app_user: "appuser"
  app_port: 8080
  environment: "production"

import_macros:                       # Optional: Import shared macros from external files
  - ./shared_macros.yaml

macros:                              # Optional: Define reusable step templates locally
  setup_app:
    params: [app_name]
    steps:
      - name: "Install {{ app_name }}"
        module: package
        config:
          name: "{{ app_name }}"
          state: present

parallel: 10                         # Optional: Max concurrent hosts (default: 0 = unlimited)

targets:                             # Which inventories, hosts, or groups to target
  - production                       # Can list multiple
  - staging

steps:                               # Tasks to execute
  - name: step-1                     # Descriptive name
    module: file                     # Which module to use
    config:                          # Module-specific settings
      path: /etc/myapp
      state: directory

  - name: step-2
    module: package
    depends_on:                      # Wait for these steps first
      - step-1
    when: "facts.os == 'Linux'"      # Conditional execution
    config:
      packages:
        - name: nginx
          state: present
```

## Step Syntax

Each step in a playbook follows this structure:

```yaml
- name: descriptive-step-name        # Optional: For logging/debugging
  module: module-name                # Required: debug, file, package, service, shell, transfer
  targets:
    - specific-host-or-group     # Optional: Restrict step explicitly to a specific target within context
  depends_on:                        # Optional: Dependencies
    - previous-step-name
    - another-step
  when: "condition"                  # Optional: Run only if true
  register: result_variable          # Optional: Save result to variable
  config:                            # Required: Module configuration
    # Module-specific options here
```

**Field explanations:**

- `name`: Human-readable identifier for the step
- `module`: One of: [modules.md](../modules.md).
- `playbook`: Path to a nested playbook or an object with `src` and optional `vars`.
- `targets`: Optional explicit host/group for this step (overrides top-level targets for this step)
- `depends_on`: List of step names that must complete first
- `when`: Condition string (e.g., `"facts.os == 'Linux'"`)
- `register`: Variable name to store the step's result
- `config`: Configuration specific to the chosen module

## Nested Playbook Calls

Each step may invoke another playbook via the `playbook` field instead of using a module.
This is useful for composing reusable flows across multiple files.

```yaml
- name: deploy webapp
  playbook:
    src: ./webapp-deploy.yaml
    vars:
      environment: production
      install_tools: true

- name: deploy common services
  playbook: ./common-services.yaml
```

Rules for `playbook` steps:

- `playbook` replaces `module` and `config` in that step.
- A step must specify exactly one of `module` or `playbook`.
- If `playbook` is an object, it must include `src` and may include `vars`.
- `vars` are merged into the child playbook's variable context.
- Relative paths are resolved relative to the parent playbook file.
- The parent step completes only after the nested playbook finishes.
