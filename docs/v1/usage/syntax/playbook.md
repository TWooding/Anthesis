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

parallel: 10                         # Optional: Max concurrent hosts (>0 overrides global max_parallel; 0/omitted uses global max_parallel, default 10)
fail_fast: false                     # Optional: Halt entire playbook at barrier if any host fails
max_fail_percentage: 25              # Optional: Halt playbook when cumulative failed hosts exceed this % (0-100)

as:                                  # Optional: Playbook-wide privilege declaration
  user: deploy                       #   Inherited by steps without their own 'as'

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
  module: module-name                # Required (unless 'playbook' or 'use' is set): see Modules Reference
  targets:
    - specific-host-or-group         # Optional: Narrow this step to the intersection with playbook-level targets
  depends_on:                        # Optional: Dependencies
    - previous-step-name
    - another-step
  when: "condition"                  # Optional: Run only if true
  register: result_variable          # Optional: Save result to variable
  loop:                              # Optional: Iterate over a list of items
    items: [...]                     #   List of scalars or objects
    index: idx                       #   Optional: 0-based index variable name
  fail_fast: true                    # Optional: Step-level override to halt fleet on any failure
  max_fail_percentage: 0             # Optional: Step-level failure threshold % override (0-100)
  as:                                # Optional: Privilege/identity declaration
    user: deploy                     #   Run as this user (needs sudo rights)
    escalate: true                   #   Needs elevation (targets root without user)
  config:                            # Required: Module configuration
    # Module-specific options here
```

**Field explanations:**

- `name`: Human-readable identifier for the step
- `module`: One of: [modules.md](../modules.md).
- `playbook`: Path to a nested playbook or an object with `src` and optional `vars`.
- `targets`: Optional host/group filter for this step — intersected with the playbook's resolved targets (if the intersection is empty, the step is skipped)
- `depends_on`: List of step names that must complete first
- `when`: Condition string (e.g., `"facts.os == 'Linux'"`)
- `register`: Variable name to store the step's result
- `loop`: Optional iteration config (see [Loop Syntax](#loop-syntax) below)
- `fail_fast`: Optional boolean override; when `true`, halts the entire playbook at this step's barrier if any host has failed (see [Failure Policy](#failure-policy-fail_fast-and-max_fail_percentage))
- `max_fail_percentage`: Optional float (`0`–`100`) override; halts the playbook at the barrier when cumulative failed hosts exceed this percentage of total targeted hosts
- `as`: Optional privilege/identity declaration (see [Privilege and Escalation](#privilege-and-escalation-as))
- `config`: Configuration specific to the chosen module

## Privilege and Escalation (`as`)

Steps declare identity and privilege with the `as` block. It applies to every
module — privileged operations in `file`, `package`, `service`, etc. run under
the declared identity — and supersedes per-module user switching.

```yaml
steps:
  - name: rotate-logs
    module: shell
    as:
      user: www-data        # run as this user (needs sudo rights)
      escalate: true        # marks the step as needing elevation
      method: sudo          # sudo (default), su, doas, or runas
    config:
      command: logrotate /etc/logrotate.conf

  - name: read-config
    module: shell
    as: none                # forbid escalation for this step
    config:
      command: cat /etc/app.conf
```

**Fields:**

- `user`: Target identity. Anthesis picks the mechanism — `sudo -u <user>` on
  Unix-like systems; a no-op when the connection already runs as that user.
- `escalate`: Boolean; the step needs elevation. Without `user` it targets `root`.
- `method`: Escalation method (`sudo`, `su`, `doas`, `runas`). On SSH and Unix local connectors, only `sudo` is implemented and other methods fail fast with an error; on WinRM and Windows local execution, commands run under the connected user's session privileges directly.
- `mode`: `none` forbids privilege escalation — any module attempt to escalate
  fails with a clear error — or `inherit` defers to the next layer.

**Shorthands:** `as: <user>` runs the step as that user (e.g. `as: root`);
`as: none` and `as: inherit` replace the map form for their modes.

**Layering:** step `as` > playbook-level `as` > CLI flags (`--become`,
`--become-user` on `anthesis apply` and `anthesis plan`). An explicit `as: none`
in YAML is never overridden by CLI flags.

```yaml
as:
  user: deploy

steps:
  - name: uses-deploy
    module: shell
    config:
      command: whoami
```

Notes:

- The sudo password comes from the host's `sudo_password` (falling back to its
  `password`); it travels over stdin via `sudo -S` and is never placed in module
  config.


## Failure Policy (`fail_fast` and `max_fail_percentage`)

By default, Anthesis uses host-level failure isolation across linear barriers: a host that fails fact gathering or a step is dropped from subsequent steps while healthy hosts continue, and the playbook halts early only when **all** targeted hosts have failed.

For coupled clusters, quorum-sensitive rollouts, or two-phase stage-and-cutover playbooks where fleet skew is unacceptable, configure `fail_fast` or `max_fail_percentage` at the playbook or step level:

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: cluster-cutover
  version: "1.0.0"

fail_fast: true                      # Abort at the barrier if ANY host fails
targets:
  - etcd-cluster

steps:
  - name: stage-and-validate-config
    module: edit
    config:
      path: /etc/etcd/etcd.conf
      validate: "etcd --check-config %s"
      edits:
        - line: "auto-compaction-retention: '1'"
          match: '^auto-compaction-retention:'

  - name: reload-cluster-members
    module: service
    config:
      name: etcd
      state: reloaded
```

**Behavior and precedence:**

- `fail_fast: true`: Equivalent to a `0%` failure budget — if one or more hosts fail during fact gathering, `when` evaluation, or step execution, Anthesis halts at that barrier and no further steps run on any host.
- `max_fail_percentage: <0..100>`: Evaluates cumulative failed hosts across the playbook's full resolved fleet (`failed_hosts / total_hosts * 100 > max_fail_percentage`). For example, on a 4-host target set, `max_fail_percentage: 25` tolerates 1 failed host (`25% <= 25%`) and halts the playbook if a second host fails (`50% > 25%`). `max_fail_percentage: 0` halts on the first failed host.
- **Step overrides:** Setting `fail_fast` or `max_fail_percentage` on an individual step (or macro invocation) overrides the playbook-level policy at that step's barrier. For example, a playbook can tolerate `max_fail_percentage: 20` on routine steps while marking a quorum step `fail_fast: true` (or relax a `fail_fast: true` playbook on a non-critical cleanup step with `fail_fast: false` and `max_fail_percentage: 100`).
- **Nested playbooks:** Child playbooks invoked via `playbook:` inherit the calling step's or parent playbook's failure policy unless the child playbook declares its own.

## Loop Syntax

The `loop` field lets you iterate a single step over a list of items. Each item is substituted into the step's `config` as `{{ item }}` (for scalars) or `{{ item.field }}` (for objects). Loop expansion happens at plan time — `anthesis plan` shows each expanded step individually.

### Loop over scalars

```yaml
steps:
  - name: create-directories
    module: file
    loop:
      items: ["/opt/app", "/opt/logs", "/opt/data"]
    config:
      path: "{{ item }}"
      state: directory
```

Expands to 3 steps, each creating one directory.

### Loop over rich objects

Items can be objects with named fields. Use `{{ item.field }}` to access them:

```yaml
steps:
  - name: create-users
    module: user
    loop:
      items:
        - name: alice
          groups: [admin, docker]
          shell: /bin/bash
        - name: bob
          groups: [docker]
          shell: /bin/false
    config:
      name: "{{ item.name }}"
      groups: "{{ item.groups }}"
      shell: "{{ item.shell }}"
      state: present
```

### Loop with index

Use `index` to access the 0-based iteration count:

```yaml
steps:
  - name: create-numbered-files
    module: file
    loop:
      items: ["alpha", "beta", "gamma"]
      index: idx
    config:
      path: "/tmp/file_{{ idx }}"
      state: file
      content: "{{ item }}"
```

### Loop with `when`, `depends_on`, and `register`

`when` and `depends_on` are inherited by every expanded step. `register` captures the result of the last iteration only — for aggregated results, use a `shell` step after the loop.

```yaml
steps:
  - name: setup
    module: debug
    config:
      message: "Starting setup"

  - name: install-packages
    module: package
    when: "facts.os == 'Linux'"
    depends_on: [setup]
    loop:
      items: [nginx, postgres, redis]
    config:
      packages:
        - name: "{{ item }}"
          state: present
```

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
- Child playbooks may omit top-level `targets` to inherit the active target hosts from the calling step.
- `vars` are merged into the child playbook's variable context.
- Relative paths are resolved relative to the parent playbook file.
- The parent step completes only after the nested playbook finishes.
