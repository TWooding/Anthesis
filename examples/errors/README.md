# Error System Examples

This directory contains example playbooks that demonstrate the error explanation system.

## Examples

### 1. invalid-api-version.yaml
Demonstrates error E004 - Invalid API version

### 2. missing-fields.yaml
Demonstrates error E003 - Missing required fields

### 3. invalid-module.yaml
Demonstrates error E100 - Module not found

### 4. invalid-state.yaml
Demonstrates error E103 - Invalid state value

### 5. malformed-yaml.yaml
Demonstrates error E001 - YAML parse error

### 6. invalid-targets.yaml
Demonstrates error E009 - Invalid targets (all targets are invalid)

### 7. invalid-targets-mixed.yaml
Demonstrates error E009 - Invalid targets (mix of valid and invalid)

## Running Examples

To see the error messages:

```bash
# Invalid API version
anthesis apply examples/errors/invalid-api-version.yaml

# Missing fields
anthesis apply examples/errors/missing-fields.yaml

# Invalid module name
anthesis apply examples/errors/invalid-module.yaml

# Invalid state
anthesis apply examples/errors/invalid-state.yaml

# Malformed YAML
anthesis apply examples/errors/malformed-yaml.yaml

# Invalid targets (all invalid)
anthesis apply examples/errors/invalid-targets.yaml --inventories examples/inventories.yaml

# Invalid targets (mixed valid/invalid)
anthesis apply examples/errors/invalid-targets-mixed.yaml --inventories examples/inventories.yaml
```

Each will display a rich, Rust-like error message with:
- Error code for reference
- File location and line number
- Code snippet showing the issue
- Helpful suggestions on how to fix
- Link to relevant documentation
