# Selectors

Selectors in Anthesis provide a powerful way to filter and target hosts based on their attributes, metadata, or tags. They are fundamentally simple string expressions evaluated against the properties of each host.

## Where to Use Selectors
Selectors are primarily used within an Inventory, particularly when defining **groups**. 

## Syntax Overview
A selector is an expression with a `key`, an `operator`, and a `value`.

Supported operators:
- `=` : Equality (e.g. `role=web`)
- `!=` : Inequality (e.g. `environment!=production`)

### Examples

**Equality Match:**
```yaml
selector: "role=web"
```
This will include any host whose `role` metadata or tag is exactly `web`.

**Inequality Match:**
```yaml
selector: "id!=database"
```
This will include any host whose `id` is not `database`.

Spaces around the operator are automatically trimmed, meaning `role = web` and `role=web` are equivalent.
