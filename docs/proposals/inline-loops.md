# Proposal: Inline Loops (List-to-Steps)

Date: 2026-05-06

## Summary

This document proposes `inline loops` (list-to-steps): a concise syntax for expanding a single module call across a list of items. Inline loops are syntactic sugar that expand into ordinary steps during the planning phase, keeping execution behavior unchanged while reducing boilerplate.

## Motivation

Common operations such as installing multiple packages or running a set of shell commands are often repetitive. `with_items` handles many cases, but a short, readable inline form simplifies authoring and reviewing straightforward repetitions.

## Syntax

Explicit `items` form (recommended):

```yaml
- package:
    package_manager: apt
    update_cache: true
    items:
      - name: ca-certificates
        state: present
      - name: docker-compose
        state: present
```

Scalar/list shorthand for single-arg modules:

```yaml
- package:
    items: [ca-certificates, docker-compose]
- shell: ["echo one", "echo two"]
- hostname: myhost.example.local
```

When a scalar list is used, each scalar is mapped to the module's primary argument (convention: `name`).

## Semantics

- If a module mapping contains `items` or a list as its direct value, the planner expands it into one ordered step per item.
- Invocation-level metadata (`when`, `register`, `depends_on`, `tags`) applies to each expanded step.
- `register` for expansions yields an ordered list. `register.as_map` optionally produces a keyed map.

## Disambiguation & heuristics

- If a module schema explicitly expects a list under a named config field, treat it as config (no expansion).
- If no schema exists or ambiguity remains, emit a warning and prefer explicit `items:`.
- Provide `--strict-syntax` to refuse ambiguous shorthand; `--legacy-syntax` disables shorthand expansion for testing/migration.

## Examples

Shell shorthand:

```yaml
- shell: ["echo one", "echo two"]
```

Package shorthand with `module_defaults`:

```yaml
module_defaults:
  package:
    package_manager: apt
    update_cache: true

steps:
  - package:
      items: [curl, git, htop]
```

## Implementation notes

- Use module schema registry to decide whether to expand or treat a list as configuration.
- Expansion occurs in the planning phase and preserves step ordering and indexes for clear diagnostics.
- Provide linter warnings for ambiguous usages and an opt-in strict mode to reject shorthand in ambiguous contexts.

## Tests & Validation

- Unit tests: expansion behavior for scalar lists, mapping lists, `register` aggregation, interaction with `module_defaults`.
- Integration tests: run `plan`/`apply` on local connector to validate expanded steps behave like equivalent `with_items` constructs.

## Docs & Examples

- Add `docs/usage/syntax/inline-loops.md` with before/after examples and best-practices recommending `module_defaults` for compact declarations.

## Implementation phases

1. Document proposal.
2. Implement parser heuristics + planner expansion.
3. Linter warnings + CLI flags `--strict-syntax` and `--legacy-syntax`.
4. Tests and integration validation.

## Open questions

- Should `items` support additional per-item metadata (e.g., `when`/`vars`) that apply only to that expansion?
- What should the canonical `primary argument` mapping rules be for modules lacking explicit schemas?

---

Conversion example (compact form for an existing playbook):

```yaml
module_defaults:
  package:
    package_manager: apt
    update_cache: true
    options:
      - "-o Dpkg::Options::='--force-confdef'"
      - "-o Dpkg::Options::='--force-confold'"

steps:
  - package:
      items: [ca-certificates, docker-compose, docker-cli, docker.io]
    register: pkg_result
```

If you'd like, I can add parser pseudocode or a small conversion prototype next.
