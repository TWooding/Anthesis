# Best practices

Short, practical guidance for keeping Anthesis playbooks and inventories compact and maintainable.

## Keep reusable macros in a macro library

Put reusable macros in a separate macro library file and import them with `import_macros` instead of declaring large `macros:` blocks inside the playbook. Inline macro definitions bury the playbook's actual orchestration in `steps:` and make it hard to read; a separate library also lets multiple playbooks share the same macros.

```text
.
├── playbook.yml
└── macros/
    └── dokuwiki.yaml
```

`macros/dokuwiki.yaml`:

```yaml
macros:
  migrate_dokuwiki_dir:
    params: [kind, src, dest, src_rel]
    steps:
      - name: "Check if {{ kind }} directory is a symlink"
        module: stat
        register: migrate_dir_stat
        config:
          path: "{{ src }}"
      # ...
```

`playbook.yml`:

```yaml
import_macros:
  - ./macros/dokuwiki.yaml

steps:
  - use: migrate_dokuwiki_dir
    args:
      kind: data
      src: /var/www/dokuwiki/data
      dest: /mnt/data/dokuwiki_data
      src_rel: data
```

Guidance:

- Prefer a library under `macros/` for reusable macros; keep the playbook focused on vars, targeting, and `steps`.
- `import_macros` paths are resolved relative to the playbook file.
- A locally defined macro overrides an imported macro with the same name; reserve inline `macros:` for small, playbook-specific helpers or intentional overrides.

## Tag-first grouping (recommended)

Prefer assigning small, stable tags (key/value pairs) to hosts and then defining groups using selectors that match those tags. Treat tags as the primary mechanism for identifying hosts; groups should be defined by selectors that query tags/metadata rather than by maintaining long, static host lists.

Benefits:
- Less duplication: shared configuration values can live in group `vars` and `secrets` instead of being repeated per-host.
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

## Share configuration and secrets at the group level

Keep host definitions lean by placing shared parameters and credentials in `groups.<name>.vars` and `groups.<name>.secrets` (or `secrets_file`), and using host-level `vars` only for per-host overrides:

```yaml
hosts:
  - hostname: "machine-[01..10]"
    address: "10.0.1.10"
    user: deploy
    auth_method: ssh_key
    key_file: "~/.ssh/id_ed25519"
    tags:
      role: machine

groups:
  machines:
    selector:
      - "role=machine"
    vars:
      app_port: 8080
      log_dir: /var/log/myapp
    secrets_file: ~/secrets/machines.env
```

## When to create explicit host entries

- Use explicit host entries for true exceptions (unique credentials, non-standard addresses, or per-host metadata that can't be expressed via tags).
- Keep explicit entries minimal; prefer ranges + tags + overrides where possible.
