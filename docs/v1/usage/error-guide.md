# Error Guide

Anthesis provides structured error messages with error codes, context, and suggestions for resolution.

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
| E010  | Nested playbook execution failed | Child playbook failed during execution   |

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
| E300  | Connection failed              | Network/firewall issue, or unusable known_hosts file |
| E301  | Connection timeout             | Host unreachable or slow network         |
| E302  | Authentication failed          | Incorrect credentials or key             |
| E303  | Host key mismatch              | Host's SSH key differs from known_hosts (reinstalled host, or interception) |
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
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/index.md#yaml-basics
```

### Module Not Found (E100)

```
error[E100]: module 'packag' not found
   |
  = note: Referenced in step: install-nginx
  = help: Available modules: debug, file, package, service, shell, user
         Check the module name for typos.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules.md
```

### Missing Required Field (E102)

```
error[E102]: required field 'path' missing in module 'file'
   |
  = note: Step: create-directory
  = help: Add the 'path' field to the module config.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules.md#file
```

### Invalid State (E103)

```
error[E103]: invalid state 'install' for module 'package'
   |
  = help: Valid states: [present absent latest]
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules.md#package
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
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/contributing/connector-architecture.md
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
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/contributing/connector-architecture.md#authentication
```

### Host Key Mismatch (E303)

Hosts that are not in `known_hosts` yet are trusted and recorded on first connection (see [Host Key Verification](syntax/inventory.md#host-key-verification)). E303 means a host *is* listed but presented a different key.

```
error[E303]: host key verification failed for host 'School-Server-02': failed to create SSH connection: failed to dial SSH: ssh: handshake failed: knownhosts: key mismatch
  = note: The key presented by the host differs from the one recorded in known_hosts, or the recorded key was revoked
  = help: This happens when the host was reinstalled or its SSH keys were regenerated, but it can also mean the connection is being intercepted. Confirm the change is expected, then remove the old entry so the new key is trusted on the next run.
  = suggested fixes: Remove the stale entry: ssh-keygen -R School-Server-02
                  If the host connects by address, remove that entry too: ssh-keygen -R <address>
                  To skip host key verification for this host (not recommended): set metadata `insecure: "true"` in the inventory
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#host-key-verification
```

If the `known_hosts` file itself cannot be created or parsed, the error is reported as E300 and names the file to fix.

### Variable Not Found (E500)

```
error[E500]: variable 'result' not found
   |
  = note: Context: conditional execution in step 'check-status'
  = help: Variables must be defined before use. Use the 'register' field to save output from a previous step, or check for typos in the variable name.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/index.md#variables
```

## Common Fixes

**YAML Syntax Errors** -- Check indentation (spaces, not tabs), ensure colons have trailing spaces, quote strings with special characters, and verify list items start with `-`.

**Module Configuration Errors** -- Review required fields for the module, check valid values for enum fields (like `state`), and ensure correct data types.

**Connection Errors** -- Test connectivity with `ping` or `telnet`, verify SSH keys with `ssh -i keyfile user@host`, check firewall rules, and confirm port numbers.

**Execution Errors** -- Check file paths and permissions, verify the user has necessary privileges, and review module-specific requirements. Use `--verbose` for more detailed error output.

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

When integrating Anthesis into other tools:

- Parse error codes from stderr
- Use exit codes to determine failure type
- Use structured JSON format via the API for machine-readable errors
