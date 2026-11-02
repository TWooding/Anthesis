# Macro Syntax

Macros let you define reusable step templates in a playbook and invoke them as ordinary steps. The macro body is expanded at plan-time so the runtime execution engine sees only normal playbook steps.

## Macro Definition

Define macros at the top level of a playbook using `macros:`. Each macro includes a list of named steps and optional parameters.

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: macro-example
  version: "1.0.0"
targets:
  - localhost
macros:
  ensure_package:
    params: [pkg, state]
    steps:
      - name: "Ensure {{ pkg }}"
        module: package
        config:
          name: "{{ pkg }}"
          state: "{{ state | default('present') }}"

steps:
  - use: ensure_package
    args:
      pkg: "vim"
      state: "present"
```

### Macro fields

- `params`: Optional list of parameter names for the macro.
- `steps`: Required list of normal playbook steps that make up the macro body.
- `expose`: Optional list of variable names that can be mapped back to the caller scope (future enhancement).

## Macro Invocation

Use macros inside the main `steps:` list with `use:` and optional `args:`.

```yaml
steps:
  - use: ensure_package
    args:
      pkg: "vim"
      state: "present"
```

The macro invocation expands into the macro body as if the expanded steps were written directly in place.

## Iterating with `with_items`

You can repeat a macro over a list of items using `with_items:`.

```yaml
macros:
  install_package:
    steps:
      - name: "Install {{ item }}"
        module: package
        config:
          name: "{{ item }}"
          state: present

steps:
  - use: install_package
    with_items: ["vim", "htop", "curl"]
```

If `with_items` items are mappings, they are merged into the invocation args.

```yaml
steps:
  - use: ensure_package
    args:
      state: present
    with_items:
      - { pkg: "vim" }
      - { pkg: "nano", state: "absent" }
```

## Supported step structure inside macros

Macro bodies use the normal step syntax. Each macro step may include:

- `name`
- `module`
- `playbook`
- `targets`
- `depends_on`
- `when`
- `register`
- `config`

Invocation-level metadata such as `when`, `depends_on`, and `targets` on the macro call is merged into each expanded macro step.

## Shared Macro Libraries (`import_macros`)

Macros can be defined in external files and shared across multiple playbooks using the `import_macros` array.

Since imported macro files are extracted before strict execution validation, they do not need `steps` or `targets` blocks—a simple standalone `macros:` map is fully valid. Anthesis will map the imported macros directly into the calling playbook.

**`shared-macros.yaml`** (The library file)
```yaml
macros:
  setup_service:
    params: [svc_name]
    steps:
      - name: "Install {{ svc_name }}"
        module: package
        config:
          name: "{{ svc_name }}"
          state: present
```

**`main.yaml`** (The calling playbook)
```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: deployment
  version: "1.0.0"

import_macros:
  - ./shared-macros.yaml

targets:
  - localhost

steps:
  - use: setup_service
    args:
      svc_name: "nginx"
```

## Notes and recommendations

- Macro expansion happens before validation and execution, so macros are best understood as compile-time step templates.
- Keep macro bodies small and focused to maintain readability.
- Use explicit `args:` fields and avoid relying on implicit module-specific shorthand.
- Macros mapped in `import_macros` can be safely overwritten locally if the calling playbook defines a macro with the same name.
- Recursive macro calls are not supported.

## Example: Multi-step service setup

The true power of a macro lies in grouping multiple repetitive steps (like installing a package, writing a configuration file, and restarting a service) into a single reusable call.

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: multi-step-macro-playbook
  version: "1.0.0"
targets:
  - localhost

macros:
  setup_service:
    params: [svc_name, conf_path, conf_content]
    steps:
      - name: "Install {{ svc_name }}"
        module: package
        config:
          name: "{{ svc_name }}"
          state: present

      - name: "Configure {{ svc_name }}"
        module: file
        config:
          path: "{{ conf_path }}"
          state: file
          content: "{{ conf_content }}"

      - name: "Restart {{ svc_name }}"
        module: service
        config:
          name: "{{ svc_name }}"
          state: restarted

steps:
  - use: setup_service
    args:
      svc_name: "nginx"
      conf_path: "/etc/nginx/nginx.conf"
      conf_content: "worker_processes auto;"

  - use: setup_service
    args:
      svc_name: "memcached"
      conf_path: "/etc/memcached.conf"
      conf_content: "-m 64 -p 11211"
```
