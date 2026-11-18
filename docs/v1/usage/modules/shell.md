# Shell Module (`shell`)

The Shell module executes shell commands on remote hosts.

## Configuration

```yaml
- name: run-command
  module: shell
  targets:
    - webservers
  as:                                   # Optional: Identity/privilege for this step
    user: "www-data"                    #   Run as this user (needs sudo rights)
    escalate: true                      #   Mark the step as needing elevation
  config:
    command: "echo 'Hello World'"        # Required: Command to execute
    shell: "/bin/bash"                   # Optional: Shell to use for execution
    chdir: "/tmp"                        # Optional: Working directory
    environment:                         # Optional: Literal environment variables (passed via stdin; no $VAR expansion)
      APP_ENV: "production"
    changed_when: "stdout contains 'updated'" # Optional: Change reporting rule (always/never/expression)
```

User switching and privilege escalation are declared on the step with the
[`as` block](../syntax/playbook.md#privilege-and-escalation-as), not in the
shell config.

## Advanced behavior

- `changed_when`: optional string. Supports `always`, `never`, or condition expressions evaluated against `exit_code`, `stdout`, `stderr`, and `duration_ms`.
- `as.user`: target identity for the step. Anthesis picks the mechanism — `sudo -u <user>` on Unix-like systems, a no-op when already connected as that user; not supported on Windows hosts.
- `chdir`: optional string. When switching users via `as.user` without specifying `chdir`, the command will default to executing in the target user's home directory.
- `environment`: optional map of `KEY: VALUE` pairs read literally from standard input into exported variables before running `command`. Shell parameter expansion (such as `$PATH`) is **not** evaluated inside `environment` values.
- Registered output (`register`) provides `command`, `exit_code`, `stdout`, `stderr`, `duration`, `changed_when`, and `reported_change` (plus `changed` and `success`).

## Examples

```yaml
# Run a simple command
- name: echo-message
  module: shell
  config:
    command: "echo 'Deployment completed'"

# Run command in specific directory
- name: run-in-directory
  module: shell
  config:
    command: "ls -la"
    chdir: "/var/www"

# Set environment variables
- name: run-with-env
  module: shell
  config:
    command: "echo $MY_VAR"
    environment:
      MY_VAR: "Hello from environment"

# Run as different user (shorthand)
- name: run-as-user
  module: shell
  as: "www-data"
  config:
    command: "whoami"

# Run command but report no change
- name: read-only-command
  module: shell
  config:
    command: "systemctl is-active nginx"
    changed_when: "never"

# Report changed based on command output
- name: run-migration
  module: shell
  config:
    command: "./migrate-db.sh"
    changed_when: "stdout contains 'applied migration'"
```