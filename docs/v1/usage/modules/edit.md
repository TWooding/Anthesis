# Edit Module (`edit`)

The Edit module makes targeted changes to an existing text file: make sure a line is present, remove lines, or replace text with a regular expression. Use it for files you don't fully own, such as `sshd_config` or `/etc/default/grub`; use the [`file`](file.md) module with `content` when Anthesis manages the whole file.

## Supported Platforms

- Linux and other Unix-like systems (POSIX shell, `base64`, `mktemp`)
- Windows over WinRM or local execution (PowerShell atomic temp-file write, ACL preservation, SHA-256 verification)

## Configuration

```yaml
- name: harden-sshd
  module: edit
  config:
    path: /etc/ssh/sshd_config
    backup: true
    validate: "sshd -t -f %s"
    edits:
      - line: "PermitRootLogin no"
        match: '^#?\s*PermitRootLogin\b'
      - line: "MaxAuthTries 4"
        match: '^#?\s*MaxAuthTries\b'
        after: '^# Authentication'
      - absent: '^\s*X11Forwarding\s+yes'
      - replace: '^APT::Install-(Recommends|Suggests) "1"'
        with: 'APT::Install-${1} "0"'
```

## Parameters

- `path`: Required. Absolute path (e.g. `/etc/...`, `C:\...`) or `~/...` / `~\...` of the file. On Linux systems with `readlink -f`, symlinks are followed so the target file is edited and the link stays in place.
- `edits`: Required. List of edits, applied in order. Each edit sets exactly one of `line`, `absent` or `replace`.
- `create`: Optional (default: `false`). Create the file (mode `0644`) if it does not exist. Without it, a missing file is an error.
- `backup`: Optional (default: `false`). Before replacing the file, keep a copy as `<path>.<UTC timestamp>.bak`.
- `validate`: Optional. Command run against the new file before it replaces the original; must contain `%s`, which is replaced by the temporary file's path. If the command fails, the original is left unchanged.

## Edits

### `line`: make sure exactly one line exists

- `line`: The line that must be present.
- `match`: Optional regular expression that identifies the line to manage. Defaults to the exact `line`. It must match `line` itself, otherwise the line would be added again on every run (rejected at validation).
- `after` / `before`: Optional regular expression. If no line matches `match`, `line` is inserted after (or before) the first line matching it. Without an anchor, or when the anchor is not found, the line is added at the end of the file.

The first line matching `match` is set to `line`; any further matching lines are **removed**, so the file ends up with exactly one. Duplicate settings are a common source of "the config says X but the service does Y" problems.

### `absent`: remove lines

- `absent`: Regular expression; every line matching it is removed.

### `replace`: regular-expression replace

- `replace`: Regular expression, applied to the whole file. `^` and `$` match at line boundaries.
- `with`: Replacement text. Refer to groups as `${1}` or `${name}`. Ansible-style `\1` is rejected with a hint. Prefer `${1}` over `$1`: `$1x` is read as a group named `1x`.

## Regular expressions

Patterns use Go's [RE2 syntax](https://github.com/google/re2/wiki/Syntax). Lookarounds such as `(?!...)` are not supported; the idempotency check below covers what they are usually used for in other tools.

## Line endings

Files using CRLF (`\r\n`) line endings are handled the same as LF files: line endings are normalized before the edits run and restored to the file's dominant ending afterward, so patterns match and inserted lines use the file's own ending. A file that no edit matches is written back byte for byte.

If a file mixes CRLF and LF endings, it is normalized to the dominant ending when an edit changes it.

## Idempotency

Every edit list is checked before anything is written: Anthesis applies the edits, then applies them again to the result. If the second pass would change the file again, the step fails during `plan` and `apply` with an error naming the edit. For example, appending ` audit=1` with `replace: '^(GRUB_CMDLINE_LINUX=".*)"$'` would add it on every run; tighten the pattern so it no longer matches its own result.

A file that is already in the desired state is not touched.

## Safe writes

When the content changes, the file is replaced atomically:

1. The new content is written to a temporary file in the same directory, starting from a copy of the original so mode, owner and group are kept.
2. `validate` runs against the temporary file.
3. The original is re-hashed and compared against the content read at the start of the step. If it changed in the meantime, the write is refused and the original is left unchanged, so a concurrent writer is never clobbered. For `create: true`, the write is refused if the file appeared since it was read.
4. The temporary file is flushed to disk, then renamed over the original.

If any step fails, the temporary file is removed and the original is left as it was. A reader never sees a half-written file.

Files of any size are supported. New content larger than about 48 KiB is uploaded in chunks to a private (mode `0600`) temporary file first, which is removed when the write finishes or fails.

## Limitations

- Mode and ownership of new files (`create: true`) are not configurable; set them with a following [`file`](file.md) step.
