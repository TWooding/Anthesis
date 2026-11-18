# Debug Module (`debug`)

The Debug module logs diagnostic messages during playbook execution.

## Configuration

```yaml
- name: debug-message
  module: debug
  config:
    message: "Hello World"  # Optional: Message to display
```

## Behavior

- `message` is optional; defaults to `"Debug module executed"`
- Messages are emitted at `DEBUG` log level — pass `-v` / `--verbose` (or set `log_level: debug`) to display them in CLI output
- `Plan` always reports no change side effect (for observation)
- Any extra keys placed in `config` are not printed by the module, though the config map is preserved in the step result `Details`

## Examples

```yaml
# Simple debug message
- name: show-debug
  module: debug
  config:
    message: "Starting deployment"

# Interpolate a variable or fact in the debug message
- name: debug-config
  module: debug
  config:
    message: "Deploying to {{ facts.hostname }} ({{ facts.os }})"
```