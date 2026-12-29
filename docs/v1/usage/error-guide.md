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
| E009  | Invalid targets                | Malformed `targets` field                |
| E010  | Nested playbook execution failed | Child playbook failed during execution |
| E011  | Unknown playbook field         | Unrecognized YAML key in playbook or step |

### Module Errors (E100-E199)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E100  | Module not found               | Typo in module name                      |
| E101  | Module validation failed       | Missing/invalid module parameter or type |
| E102  | Missing conditional field      | Required dependent field missing (e.g. `src` for `file` `link`/`hard`) |
| E103  | Invalid state                  | Unsupported `state` value (e.g. in `file` module) |
| E105  | Unsupported module fields      | Unknown keys in module configuration     |

### Inventory Errors (E200-E299)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E200  | Inventory not found            | Named inventory not loaded or name omitted |
| E201  | Inventory parse error          | Invalid inventory YAML or host range syntax |
| E202  | Inventory validation failed    | Invalid selector or unsupported `connector_type` |
| E204  | Invalid group                  | Referenced group not found in inventory  |
| E205  | Invalid kind                   | `kind` must be `Inventory`               |

### Connection Errors (E300-E399)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E300  | Host key verification setup failed | Unusable, unreadable, or malformed `known_hosts` file |
| E302  | SSH connection / authentication failed | Bad credentials/key, unreachable SSH port, or server auth rejection |
| E303  | Host key mismatch              | Host's SSH key differs from `known_hosts` (reinstalled host, or interception) |

### Execution Errors (E400-E499)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E400  | Execution failed               | Module or condition execution failed on host |
| E402  | Execution condition error      | Reserved execution-time condition code   |
| E403  | Invalid variable reference     | Malformed `{{ ... }}` expression or unsupported template filter |

### Variable and Condition Errors (E500-E599)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E500  | Variable or field not found    | Undefined variable, missing nested key, or missing host tag |
| E501  | Invalid variable type          | Type mismatch (e.g. indexing into a non-map value) |
| E502  | Invalid condition syntax       | Malformed `when` / `changed_when` expression |
| E503  | Condition evaluation failed    | Runtime error evaluating condition       |

### Configuration, System, and Crypto Errors (E600-E699)

| Code  | Description                    | Common Cause                             |
|-------|--------------------------------|------------------------------------------|
| E600  | Credential cipher init failed  | AES block cipher initialization error    |
| E601  | Configuration / cipher error   | Invalid `anthesis.yaml` setting (e.g. missing inventories file or short secret), or GCM init failure |
| E602  | System / nonce error           | Application startup failure or RNG failure |
| E603  | Credential decode failed       | Corrupted base64 in stored `enc:v1:` credential |
| E604  | Credential payload truncated   | Stored encrypted credential shorter than GCM nonce |
| E605  | Credential decryption failed   | `credential_secret` changed since credential was stored |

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
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md
```

### Module Not Found (E100)

```
error[E100]: module 'packag' not found
   |
  = note: Referenced in step: install-nginx
  = help: Available modules: copy, cron, debug, edit, file, firewall, group, hostname, package, reboot, service, shell, stat, sysctl, transfer, user
         Check the module name for typos.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules.md
```

### Missing Dependent Field (E102)

```
error[E102]: required field 'src' missing in module 'file'
   |
  = note: Step: state 'link'
  = help: Add the 'src' field to the module config.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules/file.md
```

*(General missing required parameters detected via `ParseRequiredStringField`, such as `path` or `state`, are reported as `E101: module '<name>' validation failed`.)*

### Invalid State (E103)

```
error[E103]: invalid state 'present' for module 'file'
   |
  = help: Valid states: [absent directory file link hard]
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules/file.md
```

### Known Hosts Error (E300)

```
error[E300]: cannot verify SSH host key for host 'web-01': cannot use known_hosts file /home/user/.ssh/known_hosts: ...
   |
  = note: SSH host keys are checked against the known_hosts file of the user running Anthesis, and that file could not be located, created, or parsed
  = help: Fix the known_hosts file named in the error (an invalid line or wrong permissions). Hosts that are not listed yet are added to it automatically on first connection.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#host-key-verification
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
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#host-connection-types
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
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/variables.md#using-variables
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

### ANTHESIS_VERBOSE / ANTHESIS_LOG_LEVEL

Enable debug-level logging via environment variables (or pass `-v` / `--verbose`):

```bash
ANTHESIS_VERBOSE=true anthesis apply playbook.yaml
# or
ANTHESIS_LOG_LEVEL=debug anthesis apply playbook.yaml
```

## Programmatic Error Handling

When integrating Anthesis into other tools:

- Check process exit codes: `0` on success, `1` on command/execution failure, `130` on `SIGINT`/`SIGTERM` interruption
- Parse rendered `error[E...]` diagnostic headers from CLI output (formatted diagnostics are written to stdout; structured Zap error logs go to stderr)
- Use the Web API (`/api/v1/...`) to receive structured JSON `DiagnosticData` objects on validation failures
