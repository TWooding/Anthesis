# Selectors

Selectors in Anthesis provide a powerful way to filter and target hosts based on their attributes, metadata, tags, or group membership. They are fundamentally simple string expressions evaluated against the properties of each host.

## Where to Use Selectors
Selectors are primarily used within an Inventory, particularly when defining **groups**.

## Syntax Overview
A selector is an expression with a `key`, an `operator`, and a `value`.

Supported operators:
- `=` : Equality (e.g. `role=web`)
- `!=` : Inequality (e.g. `environment!=production`)

Supported selector keys include:
- Standard host fields: `id`, `address`, `user`, `auth_method`
  - `id` maps to the host's inventory `hostname` value
- Group membership: `group`
- Host tags: any arbitrary tag key defined under `tags`
- Host metadata: any string key defined under `metadata` (note: host `vars` and group `vars` are not matched by selectors)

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
