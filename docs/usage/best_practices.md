# Inventory best practices

Short, practical guidance for keeping Anthesis inventories compact, and maintainable.

## Tag-first grouping (recommended)

Prefer assigning small, stable tags (key/value pairs) to hosts and then defining groups using selectors that match those tags. Treat tags as the primary mechanism for identifying hosts; groups should be defined by selectors that query tags/metadata rather than by maintaining long, static host lists.

Benefits:
- Less duplication: connection/profile defaults can live in group defaults instead of repeated per-host.
- Easier migrations: importing hosts only requires tagging; groups automatically pick them up via selectors.

Example (tag-first):

```yaml
hosts:
  - hostname: web-01
    tags:
      role: web

  - hostname: db-01
    tags:
      role: db

  - hostname: machine-01
    tags:
      role: machine

groups:
  webservers:
    selector:
      - "role=web"

  machines:
    selector:
      - "role=machine"

  databases:
    selector:
      - "role=db"
```

## Compact ranges with explicit exceptions

When defining contiguous host sequences, prefer range expressions to avoid long enumerations. For the common case of a contiguous range with a few exceptions, use the `except` keyword to exclude specific hosts from the expansion — this keeps ranges readable while still allowing per-host exceptions.

Example (range with exceptions):

```yaml
hosts:
  - hostname: "machine-[001..110]"
    except: [machine-044, machine-060]
    tags:
      role: machine
```

If an excluded host needs special attributes, define it explicitly below the range.

## Use profiles / defaults for connections

Keep connection details DRY by defining reusable `profiles` (connection templates) and applying them at the group level via `defaults` or `profile` references.

```yaml
profiles:
  default_ssh:
    connector_type: ssh
    user: root
    auth_method: ssh_key
    key_file: "~/.ssh/id_rsa"

groups:
  machines:
    defaults:
      profile: default_ssh
```

## When to create explicit host entries

- Use explicit host entries for true exceptions (unique credentials, non-standard addresses, or per-host metadata that can't be expressed via tags).
- Keep explicit entries minimal; prefer ranges + tags + overrides where possible.
