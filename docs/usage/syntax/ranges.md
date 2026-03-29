# Ranges

In Anthesis inventories, you can expand a sequence of hosts by using range syntax in a single host ID configuration block. This simplifies scaling infrastructure up dynamically.

## Range Syntax

The basic range format wraps the varying numeric identifier in brackets `[` and `]`, with a sequence denoted by `..`.

### `prefix[start..end]`

Ranges are strictly formatted:
- Brackets strictly match the start and end of the varying number.
- `..` must sit between a valid start index and an end index.
- Padding width is established by the length of the string segment representing the **end** number.

### Examples

**Minimal Range:**
```yaml
hosts:
  - id: machine-[01..09]
```
This is a single block that automatically expands at runtime to an array of independent hosts configurations:
- `machine-01`
- `machine-02`
...
- `machine-09`

**Implicit Zero-Padding:**
Depending on your padding needs, the end string sets the width.
```yaml
id: server-[1..12]
```
Returns `server-1`, `server-2`, ... `server-12`.

```yaml
id: server-[01..12]
```
Returns `server-01`, `server-02`, ... `server-12`.

By using range notation locally within inventories, repeating large arrays manually can be completely bypassed.
