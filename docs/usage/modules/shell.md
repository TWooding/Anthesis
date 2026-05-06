# Shell Module (`shell`)

The Shell module executes shell commands on remote hosts.

## Configuration

```yaml
- name: run-command
  module: shell
  targets: "webservers"
  config:
    command: "echo 'Hello World'"        # Required: Command to execute
    shell: "/bin/bash"                   # Optional: Shell to use for execution
    chdir: "/tmp"                        # Optional: Working directory
    environment:                         # Optional: Environment variables
      PATH: "/usr/local/bin:$PATH"
    run_as: "www-data"                   # Optional: Run as different user (Unix only)
    changed_when: "stdout contains 'updated'" # Optional: Change reporting rule (always/never/expression)
```

## Advanced behavior

- `changed_when`: optional string. Supports `always`, `never`, or condition expressions evaluated against `exit_code`, `stdout`, `stderr`, and `duration_ms`.
- `run_as`: optional string. Uses `sudo -u` on Unix-like systems. Not supported on Windows hosts.
- `chdir`: optional string. When using `run_as` without specifying `chdir`, the command will default to executing in the target user's home directory.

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

# Run as different user
- name: run-as-user
  module: shell
  config:
    command: "whoami"
    run_as: "www-data"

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