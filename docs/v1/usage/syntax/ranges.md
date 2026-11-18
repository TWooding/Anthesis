# Ranges

In Anthesis inventories, you can expand a sequence of hosts by using range syntax in a single host ID configuration block. This simplifies scaling infrastructure up dynamically.

## Range Syntax

The basic range format wraps the varying numeric identifier in brackets `[` and `]`, with a sequence denoted by `..`.

### `prefix[start..end]`

Ranges are strictly formatted:
- Brackets strictly match the start and end of the varying number.
- `..` must sit between a valid start index and an end index.
- Whenever either the start or end token has more than 1 character (for example `12` or `01`), generated numbers are zero-padded to the width of the longer token (`max(len(start), len(end))`). Single-digit bounds (`[1..9]`) are unpadded.
- A single range expression can expand to at most `10000` hosts.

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

**Automatic Width Padding:**
Single-digit bounds produce unpadded hostnames, while multi-digit or leading-zero bounds zero-pad every generated index to the width of the widest bound:
```yaml
hostname: server-[1..9]
```
Returns `server-1`, `server-2`, ... `server-9`.

```yaml
hostname: server-[1..12]
```
Returns `server-01`, `server-02`, ... `server-12` (padded to width 2 because `12` has 2 digits).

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
- `node-01`
- `node-03`
- `node-05`
- `node-07`
- `node-09`

Explicit leading zeros use the same width rule:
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
