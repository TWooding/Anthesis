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
- `apiVersion`: Must be `anthesis/v1`
- `kind`: Must be `Playbook`
- `metadata.name`: Unique playbook name
- `metadata.version`: Semantic version string (quoted)
- `metadata.labels`: (Optional) Map of label key-pairs
- `targets`: List of inventory names, hostnames, or group names
- `steps`: List of tasks to execute

## Complete Playbook Structure

```yaml
apiVersion: anthesis/v1              # Always "anthesis/v1"
kind: Playbook                       # Always "Playbook"

metadata:
  name: playbook-name                # Lowercase, hyphens allowed
  version: "1.0.0"                   # Must be quoted
  description: "What this does"      # Required for documentation
  labels:                            # Optional: For querying/organization
    environment: production
    team: devops

vars:                                # Optional: Playbook-level variables
  app_user: "appuser"
  app_port: 8080
  environment: "production"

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
- `module`: One of: `debug`, `file`, `package`, `service`, `shell`, `transfer`
- `targets`: Optional explicit host/group for this step (overrides top-level targets for this step)
- `depends_on`: List of step names that must complete first
- `when`: Condition string (e.g., `"facts.os == 'Linux'"`)
- `register`: Variable name to store the step's result
- `config`: Configuration specific to the chosen module