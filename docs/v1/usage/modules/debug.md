# Debug Module (`debug`)

The Debug module displays messages and configuration data for testing and debugging playbooks.

## Configuration

```yaml
- name: debug-message
  module: debug
  config:
    message: "Hello World"  # Optional: Message to display
```

## Behavior

- `message` is optional; defaults to "Debug module executed"
- `Plan` always reports no change side effect (for observation)

## Examples

```yaml
# Simple debug message
- name: show-debug
  module: debug
  config:
    message: "Starting deployment"

# Debug with configuration data
- name: debug-config
  module: debug
  config:
    message: "Current configuration"
    debug_data: "{{ some_variable }}"
```