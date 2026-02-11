# Anthesis Error System Showcase

This document demonstrates the new Rust-like error explanation system in action.

## Running the Examples

All examples are in the `examples/errors/` directory. Each demonstrates a different error type.

### 1. Invalid API Version (Error E004)

**File**: `examples/errors/invalid-api-version.yaml`

```bash
anthesis apply examples/errors/invalid-api-version.yaml --inventories examples/inventories.yaml
```

**Output**:
```
error[E004]: unsupported apiVersion: anthesis/v2
  --> playbook.yaml:1:1
   |
  1 | apiVersion: anthesis/v2
    | ^
  2 | kind: Playbook
   |
  = note: Currently, only 'anthesis/v1' is supported.
  = help: Change 'apiVersion: anthesis/v2' to 'apiVersion: anthesis/v1'
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax-guide.md#api-version
```

**What it shows**: Clear indication of the wrong value, what's expected, and exactly how to fix it.

---

### 2. Missing Required Field (Error E003)

**File**: `examples/errors/missing-fields.yaml`

```bash
anthesis apply examples/errors/missing-fields.yaml --inventories examples/inventories.yaml
```

**Output**:
```
error[E003]: required field 'metadata.version' is missing
  --> playbook.yaml:1:1
   |
  1 | apiVersion: anthesis/v1
    | ^
  2 | kind: Playbook
   |
  = help: Add the required field 'metadata.version' to your playbook.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax-guide.md#playbook-structure
```

**What it shows**: Identifies the exact missing field and tells you where to add it.

---

### 3. Invalid Module Name (Error E100)

**File**: `examples/errors/invalid-module.yaml`

```bash
anthesis apply examples/errors/invalid-module.yaml --inventories examples/inventories.yaml
```

**Output**:
```
error[E100]: module 'packag' not found
   |
  = note: Referenced in step: install-package
  = help: Available modules: debug, file, package, service, shell, user
         Check the module name for typos.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md
```

**What it shows**: Lists all available modules so you can spot the typo instantly.

---

### 4. Invalid State Value (Error E103)

**File**: `examples/errors/invalid-state.yaml`

```bash
anthesis apply examples/errors/invalid-state.yaml --inventories examples/inventories.yaml
```

**Output**:
```
error[E103]: invalid state 'installed' for module 'file'
   |
  = help: Valid states: [present absent directory file]
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#file
```

**What it shows**: Shows exactly which states are valid for the module.

---

### 5. Malformed YAML (Error E001)

**File**: `examples/errors/malformed-yaml.yaml`

```bash
anthesis apply examples/errors/malformed-yaml.yaml --inventories examples/inventories.yaml
```

**Output**:
```
error[E001]: failed to parse playbook YAML
  --> playbook.yaml:1:1
   |
  1 | apiVersion: anthesis/v1
    | ^
  2 | kind: Playbook
   |
  = note: YAML parsing failed: yaml: line 14: found unexpected end of stream
  = help: Check your YAML syntax. Common issues include incorrect indentation, 
         missing colons, or invalid values.
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax-guide.md#yaml-basics
```

**What it shows**: Pinpoints the YAML parsing issue and suggests common causes.

---

## Key Features Demonstrated

### 1. **Error Codes**
Every error has a unique code (E001-E599) for easy reference and searching.

### 2. **File Location**
Errors show the exact file, line, and column where the problem occurs.

### 3. **Context Lines**
Display surrounding lines of code to provide context.

### 4. **Visual Indicators**
The `^` caret points to the exact location of the error.

### 5. **Helpful Notes**
Additional information about what caused the error.

### 6. **Actionable Help**
Specific suggestions on how to fix the issue.

### 7. **Documentation Links**
Direct links to relevant documentation for more information.

### 8. **Color Coding**
Errors in red, notes in blue, help in cyan for easy scanning.

---

## Comparison: Before vs After

### Before (Generic Go Error)
```
Error: unsupported apiVersion: anthesis/v2
```

### After (Rust-like Diagnostic)
```
error[E004]: unsupported apiVersion: anthesis/v2
  --> playbook.yaml:1:1
   |
  1 | apiVersion: anthesis/v2
    | ^
  2 | kind: Playbook
   |
  = note: Currently, only 'anthesis/v1' is supported.
  = help: Change 'apiVersion: anthesis/v2' to 'apiVersion: anthesis/v1'
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax-guide.md#api-version
```

**Benefits**:
- 🎯 **Precise location**: Know exactly where to look
- 📚 **Context**: See what's around the error
- 💡 **Suggestions**: Get specific fix instructions
- 🔗 **Documentation**: Direct link to learn more
- 🎨 **Visual clarity**: Color-coded for quick scanning

---

## Environment Configuration

### Disable Colors

If colors don't render correctly in your terminal:

```bash
NO_COLOR=1 anthesis apply playbook.yaml
```

### Enable Debug Output

For more detailed information:

```bash
anthesis apply playbook.yaml -v
```

---

## Integration with IDEs

The error format is designed to work with IDE error parsers. Most IDEs can:
- Parse the file location (file:line:column)
- Jump directly to the error
- Display inline annotations
- Show suggestions in hover tooltips

---

## Learning Path

1. **Start with examples**: Try running all error examples to see the system in action
2. **Read the error guide**: Review `docs/usage/error-guide.md` for complete reference
3. **Check error codes**: When you see an error, note the code and look it up
4. **Follow the help**: The help text is specifically crafted to guide you to the solution
5. **Use documentation links**: Each error links to relevant documentation sections

---

## Feedback Welcome

The error system is designed to help you be productive quickly. If you encounter:
- An unclear error message
- A missing suggestion
- Incorrect documentation link
- Any other improvement opportunity

Please open an issue! We continuously improve error messages based on user feedback.

---

## Quick Reference

| Error Code Range | Category | Examples |
|-----------------|----------|----------|
| E001-E099 | Playbook | Parse errors, validation, structure |
| E100-E199 | Module | Not found, validation, configuration |
| E200-E299 | Inventory | Parse errors, no hosts, invalid groups |
| E300-E399 | Connection | Failed, timeout, authentication |
| E400-E499 | Execution | Failed, timeout, permissions |
| E500-E599 | Variables | Not found, type errors, conditions |

For the complete error code reference, see [`docs/usage/error-guide.md`](../../docs/usage/error-guide.md).

---

## 8. Invalid Targets (Error E009)

**File**: `examples/errors/invalid-targets.yaml`

```bash
anthesis apply examples/errors/invalid-targets.yaml --inventories examples/inventories.yaml
```

**Expected Output**:
```
error[E009]: target 'nonexistent-inventory' not found in any inventory
  --> playbook.yaml:1:1
   |
  = help: Targets can be:
           - Inventory names (to target all hosts in an inventory)
           - Group names (to target all hosts in a group)
           - Host IDs (to target specific hosts)
           - 'localhost' (to target the local machine)

         Available inventories: production, staging
         Available groups: webservers, databases, appservers
         Available hosts: web01, web02, db01, db02, db03, ... and 5 more
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax-guide.md#targets
```

**What it shows**: Shows which target is invalid in the error message and lists all available options (inventories, groups, hosts) to help you choose the correct ones. For single invalid targets, avoids repetition.

---

## 9. Mixed Valid/Invalid Targets (Error E009)

**File**: `examples/errors/invalid-targets-mixed.yaml`

```bash
anthesis apply examples/errors/invalid-targets-mixed.yaml --inventories examples/inventories.yaml
```

**Expected Output**:
```
error[E009]: 2 targets not found in any inventory
  --> playbook.yaml:1:1
   |
  = note: Invalid targets: nonexistent-group, fake-inventory
  = help: Targets can be:
           - Inventory names (to target all hosts in an inventory)
           - Group names (to target all hosts in a group)
           - Host IDs (to target specific hosts)
           - 'localhost' (to target the local machine)

         Available inventories: production, staging
         Available groups: webservers, databases, appservers
         Available hosts: web01, web02, db01, db02, db03, ... and 5 more
  = docs: https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax-guide.md#targets
```

**What it shows**: When you have multiple invalid targets, the error shows the count in the message and lists which specific targets are invalid in the notes. Valid targets (like 'localhost') don't appear in the error.

