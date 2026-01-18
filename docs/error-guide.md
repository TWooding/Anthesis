# Error Explanation System

Anthesis includes a comprehensive Rust-like error explanation system to help users quickly identify and resolve issues in their playbooks.

## Overview

The error system provides:

- **Rich error messages** with context, code snippets, and suggestions
- **Error codes** for easy reference and searching
- **Actionable help** - every error includes guidance on how to fix it
- **Documentation links** - direct links to relevant documentation
- **Color-coded output** - visually distinct errors, warnings, and hints

## Error Code Categories

### Playbook Errors (E001-E099)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E001  | Playbook parse error           | Invalid YAML syntax                      |
| E002  | Playbook validation failed     | Missing or invalid fields                |
| E003  | Missing required field         | Playbook structure incomplete            |
| E004  | Invalid API version            | Unsupported apiVersion                   |
| E005  | Invalid kind                   | Kind must be 'Playbook'                  |
| E006  | No targets defined             | Missing targets field                    |
| E007  | No steps defined               | Missing steps field                      |
| E008  | Empty target                   | Target name cannot be empty              |

### Module Errors (E100-E199)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E100  | Module not found               | Typo in module name                      |
| E101  | Module validation failed       | Invalid module configuration             |
| E102  | Missing required field         | Required module parameter missing        |
| E103  | Invalid state                  | State value not supported                |
| E104  | Module execution failed        | Runtime error during execution           |
| E105  | Invalid module configuration   | Malformed config structure               |

### Inventory Errors (E200-E299)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E200  | Inventory not found            | File doesn't exist or path incorrect     |
| E201  | Inventory parse error          | Invalid inventory YAML                   |
| E202  | Inventory validation failed    | Invalid inventory structure              |
| E203  | No hosts found                 | Empty inventory                          |
| E204  | Invalid group                  | Group configuration error                |

### Connection Errors (E300-E399)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E300  | Connection failed              | Network/firewall issue                   |
| E301  | Connection timeout             | Host unreachable or slow network         |
| E302  | Authentication failed          | Incorrect credentials or key             |
| E303  | Host key mismatch              | SSH known_hosts conflict                 |
| E304  | Connection closed              | Connection dropped during operation      |
| E305  | Unsupported connection type    | Invalid connector_type value             |

### Execution Errors (E400-E499)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E400  | Execution failed               | Module operation failed                  |
| E401  | Execution timeout              | Operation took too long                  |
| E402  | Condition evaluation error     | Invalid condition syntax                 |
| E403  | Variable not found             | Referenced undefined variable            |
| E404  | Permission denied              | Insufficient privileges                  |

### Variable and Condition Errors (E500-E599)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E500  | Variable not found             | Variable used before definition          |
| E501  | Invalid variable type          | Type mismatch in variable operation      |
| E502  | Invalid condition              | Malformed condition expression           |
| E503  | Condition evaluation failed    | Error evaluating condition               |

## Example Error Messages

### Playbook Parse Error (E001)

```
error[E001]: failed to parse playbook YAML
  --> example.yaml:5:3
   |
 4 |   targets:
 5 |     - web servers
   |     ^ unexpected character in target name
   |
  = note: YAML parsing failed: invalid character ' ' in identifier
  = help: Check your YAML syntax. Common issues include incorrect indentation, missing colons, or invalid values.
  = docs: https://github.com/TWooding/Anthesis/blob/main/docs/syntax-guide.md#yaml-basics
```

### Module Not Found (E100)

```
error[E100]: module 'packag' not found
   |
  = note: Referenced in step: install-nginx
  = help: Available modules: debug, file, package, service, shell, user
         Check the module name for typos.
  = docs: https://github.com/TWooding/Anthesis/blob/main/docs/modules.md
```

### Missing Required Field (E102)

```
error[E102]: required field 'path' missing in module 'file'
   |
  = note: Step: create-directory
  = help: Add the 'path' field to the module config.
  = docs: https://github.com/TWooding/Anthesis/blob/main/docs/modules.md#file
```

### Invalid State (E103)

```
error[E103]: invalid state 'install' for module 'package'
   |
  = help: Valid states: [present absent latest]
  = docs: https://github.com/TWooding/Anthesis/blob/main/docs/modules.md#package
```

### Connection Failed (E300)

```
error[E300]: failed to connect to host 'web-01'
   |
  = note: Connection type: ssh
  = note: Error: dial tcp 192.168.1.10:22: i/o timeout
  = help: Check that:
         - The host is reachable (ping/network)
         - The port is correct (SSH: 22, WinRM: 5985/5986)
         - Firewall rules allow the connection
         - Credentials are correct
  = docs: https://github.com/TWooding/Anthesis/blob/main/docs/connector-architecture.md
```

### Authentication Error (E302)

```
error[E302]: authentication failed for host 'app-server'
   |
  = note: Authentication method: ssh_key
  = help: Check your credentials:
         - For SSH key: Verify key file path and permissions (should be 600)
         - For password: Verify the password is correct
         - Ensure the user has login permissions on the remote host
  = docs: https://github.com/TWooding/Anthesis/blob/main/docs/connector-architecture.md#authentication
```

### Variable Not Found (E500)

```
error[E500]: variable 'result' not found
   |
  = note: Context: conditional execution in step 'check-status'
  = help: Variables must be defined before use. Use the 'register' field to save output from a previous step, or check for typos in the variable name.
  = docs: https://github.com/TWooding/Anthesis/blob/main/docs/syntax-guide.md#variables
```

## Best Practices

### 1. Read the Error Code

Each error has a unique code (e.g., E001, E100). You can search for this code in the documentation or online for more detailed information.

### 2. Check the Location

Errors point to the specific file and line where the problem occurs. Look at the context lines shown in the error message.

### 3. Follow the Help Suggestions

Every error includes a "help" section with specific suggestions on how to fix the issue. Start there.

### 4. Review Documentation

Errors include direct links to relevant documentation. These links provide more context and examples.

### 5. Common Fixes

#### YAML Syntax Errors
- Check indentation (use spaces, not tabs)
- Ensure colons have spaces after them
- Quote strings with special characters
- Verify list items start with `-`

#### Module Configuration Errors
- Review required fields for the module
- Check valid values for enum fields (like `state`)
- Ensure proper data types (strings vs. numbers)

#### Connection Errors
- Test network connectivity with `ping` or `telnet`
- Verify SSH keys with `ssh -i keyfile user@host`
- Check firewall rules and security groups
- Ensure correct port numbers

#### Execution Errors
- Review module-specific requirements
- Check file paths and permissions
- Verify user has necessary privileges
- Consider using `become` for privileged operations

## Environment Variables

### NO_COLOR

Disable colored output:

```bash
NO_COLOR=1 anthesis apply playbook.yaml
```

### DEBUG

Enable verbose diagnostic output:

```bash
DEBUG=1 anthesis apply playbook.yaml
```

## Programmatic Error Handling

When integrating Anthesis into other tools, you can:

1. **Parse error codes** from stderr
2. **Use exit codes** to determine failure type
3. **Check for diagnostic errors** in returned error objects
4. **Log errors** in structured format (JSON available via API)

## Getting Help

If you encounter an error you can't resolve:

1. Check this documentation
2. Search GitHub issues for the error code
3. Review the syntax guide and module documentation
4. Ask in GitHub Discussions
5. File a bug report with the full error output

## Feedback

We continuously improve error messages. If an error message is unclear or unhelpful, please:

1. Open an issue with the error code and context
2. Suggest improvements to the message
3. Provide examples of what would have been more helpful

Your feedback helps make Anthesis better for everyone!
