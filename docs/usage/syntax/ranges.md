# Ranges

In Anthesis inventories, you can expand a sequence of hosts by using range syntax in a single host ID configuration block. This simplifies scaling infrastructure up dynamically.

## Range Syntax

The basic range format wraps the varying numeric identifier in brackets `[` and `]`, with a sequence denoted by `..`.

### `prefix[start..end]`

Ranges are strictly formatted:
- Brackets strictly match the start and end of the varying number.
- `..` must sit between a valid start index and an end index.
- Padding width is only applied when the start or end token contains leading zeros.

### Examples

**Minimal Range:**
```yaml
hosts:
  - hostname: machine-[01..09]
```
This is a single block that automatically expands at runtime to an array of independent host configurations:
- `machine-01`
- `machine-02`
...
- `machine-09`

**Implicit Zero-Padding:**
If no leading zeros are present, the host names are generated without additional padding.
```yaml
hostname: server-[1..12]
```
Returns `server-1`, `server-2`, ... `server-12`.

```yaml
hostname: server-[01..12]
```
Returns `server-01`, `server-02`, ... `server-12`.

```yaml
hostname: server-[0001..0012]
```
Returns `server-0001`, `server-0002`, ... `server-0012`.

### Optional Step
Ranges can include an optional step value by appending `:step` after the end value.
```yaml
hosts:
  - hostname: node-[1..10:2]
```
This expands to:
- `node-1`
- `node-3`
- `node-5`
- `node-7`
- `node-9`

If you provide leading zeros, the padding is preserved:
```yaml
hosts:
  - hostname: node-[01..10:2]
```
This expands to:
- `node-01`
- `node-03`
- `node-05`
- `node-07`
- `node-09`

### Exclusions
You can exclude specific generated hosts from a range using `except`.
```yaml
hosts:
  - hostname: node-[01..05]
    except: [node-03]
```
This expands to:
- `node-01`
- `node-02`
- `node-04`
- `node-05`

Explicit host entries may still be provided elsewhere in the inventory to override generated host configuration for the same hostname.

By using range notation within inventories, repeating large arrays manually can be bypassed while still allowing fine-grained exceptions and overrides.
