# Multi-Inventory Support

Anthesis supports defining multiple inventories in a single YAML file using document separators (`---`). This replaces the need for separate inventory files per environment.

## File Structure

```yaml
---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: production-inventory
  description: "Production environment inventory"
  version: "1.0.0"
  labels:
    environment: production
    team: platform

hosts:
  - hostname: web-01
    address: 192.168.1.10
    port: 22
    user: admin
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa

groups:
  webservers:
    # Selector syntax works exactly the same as in a standalone inventory.  It
    # accepts an array of strings where each entry is `key=value` or
    # `key!=value`. Hosts matching any of the selectors are added to the group.
    # Keys may be core host fields (id, address, user, auth_method), the literal
    # word `group` to test membership in another group, or any custom metadata or
    # tags attached to the host.
    selector:
      - "role=web"      # bring in hosts tagged with role:web
    scaling:
      min: 2
      max: 10
      auto: true

---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: staging-inventory
  description: "Staging environment inventory"
  # ... additional configuration
```

Each inventory section includes its own metadata, hosts, groups, and environment-specific settings. Labels can be used to filter and categorize inventories.

## CLI Usage

```bash
# List all inventories
anthesis --inventories inventory.yaml inventories list-all

# List hosts in a specific inventory
anthesis --inventories inventory.yaml inventories list production-inventory

# Show groups
anthesis --inventories inventory.yaml inventories groups production-inventory

# Apply a playbook whose targets: field selects 'production-inventory' (or a group/host within it)
anthesis --inventories inventory.yaml apply webserver.yaml
```

## Mixed Configuration Files

Inventories and playbooks can be combined in a single file:

```yaml
---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: production
  description: "Production inventory"
  # ... inventory config

---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: deploy
  version: "1.0.0"
  description: "Deployment playbook"
  # ... targets and steps
```

```bash
anthesis apply mixed-config.yaml
```

This loads the inventory and executes the playbook from the same file.

## Advanced Features

### Label-Based Filtering

Inventories carry `metadata.labels` that can be queried in Go via `MultiInventoryManager.GetInventoriesByLabel` (and inspected via `anthesis inventories list-all`). Playbooks target inventories by `metadata.name`, group name, or host ID in `targets:`.

### Group Scaling Metadata

Groups can store advisory `scaling` metadata (displayed by `anthesis inventories groups <inventory-name>`; not enforced by the runtime executor):

```yaml
groups:
  webservers:
    selector: "role=web"
    scaling:
      min: 2
      max: 10
      auto: true
```
