# Proposal: Macros (Reusable Step Templates)

Date: 2026-05-06

## Summary

This document proposes `macros`: named, parameterized sequences of steps that can be invoked and iterated from playbooks. Macros reduce repetition, improve readability, and keep runtime semantics explicit by expanding into ordinary steps at plan-time.

## Motivation

Playbooks commonly repeat small multi-step patterns (install + configure + restart, create user + set permissions). Macros provide a way to encapsulate and reuse these patterns without adding new runtime primitives.

## Definition syntax

Define macros at the top-level of a playbook (or in an included playbook):

```yaml
macros:
  ensure_package:
    params: [pkg, state]
    steps:
      - package:
          name: "{{ pkg }}"
          state: "{{ state | default('present') }}"
```

Notes:
- `params` is optional; macros may accept `args` at invocation.
- Macro bodies are ordinary step lists and may include `name`, `when`, `depends_on`, `register`, `tags`.

## Invocation forms

Single call:

```yaml
- use: ensure_package
  args:
    pkg: vim
    state: present
```

Iterative (scalar items):

```yaml
- use: ensure_package
  with_items: [vim, htop]
  args:
    state: present
```

Iterative (per-item mappings):

```yaml
- use: ensure_package
  with_items:
    - { pkg: git, state: present }
    - { pkg: curl }
```

Invocation-level metadata (`when`, `register`, `depends_on`, `tags`) is applied to each expanded step unless overridden inside the macro.

## Registering and aggregation

- Without `with_items`, `register` behaves like a normal register.
- With `with_items`, `register` aggregates per-item results into an ordered list.
- Optional `register.as_map: true` returns a map keyed by the item value or a provided key.

## Scoping and `expose`

- Macro-local registers and variables are local by default; the planner prefixes them to avoid collisions.
- A macro may declare `expose: [var1, var2]` to return selected internal values to the caller scope.

## Semantics

- Macro invocations are expanded at plan-time into ordinary steps. The planner assigns deterministic IDs so logs and diagnostics remain clear.
- Macro templates use the regular template engine; parameter substitution is performed during expansion, while runtime templates (e.g., `{{ inventory.host }}`) are evaluated when executing the step.
- Required parameters are validated at plan-time with helpful error messages quoting the macro name and invocation location.

## Implementation notes

- Add a `macros` registry in the parser and hold it in the plan model.
- Run macro expansion early during planning, before schema/type validation.
- Use the existing template engine to substitute `args` into the macro body; for `with_items` where items are mappings, merge per-item maps into `args`.
- Ensure deterministic unique prefixes for local registers/vars to avoid collisions across macro invocations and hosts.
- Disallow or limit recursion depth to prevent runaway expansion.

## Example

Before:

```yaml
- package:
    name: vim
    state: present
- package:
    name: htop
    state: present
```

After (macro + `with_items`):

```yaml
macros:
  ensure_package:
    params: [pkg]
    steps:
      - package:
          name: "{{ pkg }}"
          state: present

steps:
  - macro: ensure_package
    with_items: [vim, htop]
```

## Tests & Validation

- Unit tests: param binding, `with_items` mapping/scalar handling, register aggregation, scoping, `expose`, missing-param errors.
- Integration tests: expand macros during `plan`, validate step indexes and register outputs against a local connector.

## Docs & Examples

- Add `docs/usage/syntax/macros.md` (user-facing) with before/after examples, guidance on naming and scoping, and migration notes.

## Implementation phases

1. Add docs & proposal.
2. Parser: macros registry + plan-time expansion.
3. Linter checks and helpful warnings.
4. Conversion tooling to assist migration.
5. Tests and integration validation.

## Open questions

- Should macros be exportable across playbooks as libraries?
- Naming restrictions to avoid collisions with module names?
- Recursion policy: limit vs. disallow?

---

If you'd like, I can add parser pseudocode and unit-test skeletons next.
