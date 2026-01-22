# Multi-Inventory Support in Anthesis

Anthesis supports managing multiple inventories in a single file, each with its own configuration, metadata, and environment-specific settings. This document explains how to use this feature effectively.

## Overview

Instead of managing separate inventory files for different environments (like Ansible does), Anthesis allows you to define multiple inventories in a single YAML file using document separators (`---`).

## File Structure

The multi-inventory file uses YAML document separators to define multiple inventory configurations:

```yaml
# Multi-Inventory Configuration File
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
    auth_method: key
    key_file: ~/.ssh/id_rsa

groups:
  webservers:
    selector:
      - "role=web"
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

## Key Features

### 1. **Single File Management**
- All environments in one file
- Easy to version control
- Consistent configuration across environments
- Reduced file sprawl

### 2. **Rich Metadata**
- Name and description for each inventory
- Version tracking
- Labels for categorization and filtering
- Team assignment

### 3. **Environment-Specific Configuration**
- Different scaling parameters per environment
- Environment-specific discovery rules
- Isolated groups and variables
- **Range syntax support** (Anthesis extension) for defining sequential hosts (e.g., `web-[01..100]`)

### 4. **Label-Based Selection**
- Filter inventories by labels
- Team-based inventory management
- Environment-based filtering

## CLI Usage

### Inventories Flag (Recommended)
The easiest way to work with inventories is using the `--inventories` flag:

```bash
# List all inventories
anthesis --inventories examples/inventory.yaml inventories list-all

# List hosts in a specific inventory
anthesis --inventories examples/inventory.yaml inventories list production-inventory

# Show groups for a specific inventory
anthesis --inventories examples/inventory.yaml inventories groups production-inventory

# Run discovery on a specific inventory
anthesis --inventories examples/inventory.yaml inventories discover production-inventory

# Apply playbooks to a specific inventory
anthesis --inventories examples/inventory.yaml apply webserver.yaml --inventory production-inventory
```

## Benefits Over Ansible

### **Ansible Approach (Problems)**
```
inventories/
├── production/
│   ├── hosts.yml
│   └── group_vars/
├── staging/
│   ├── hosts.yml
│   └── group_vars/
└── development/
    ├── hosts.yml
    └── group_vars/
```

**Issues:**
- Multiple files to maintain
- Configuration drift between environments
- Difficult to compare environments
- Complex directory structure
- Version control challenges

### **Anthesis Approach (Solutions)**
```
inventories.yaml  # Single file for all environments
```

**Benefits:**
- Single source of truth
- Easy environment comparison
- Consistent structure
- Simple version control
- Reduced configuration drift

## Advanced Features

### Label-Based Filtering
```go
// Get all production inventories
prodInventories := manager.GetInventoriesByLabel(map[string]string{
    "environment": "production",
})

// Get all team-specific inventories
teamInventories := manager.GetInventoriesByLabel(map[string]string{
    "team": "platform",
})
```

### Dynamic Discovery Integration
Each inventory can have its own discovery configuration:

```yaml
environments:
  production:
    discovery:
      - type: aws-ec2
        regions: [us-east-1, eu-west-1]
      - type: kubernetes
        clusters: [prod-cluster-1, prod-cluster-2]
  
  development:
    discovery:
      - type: docker
        containers:
          filters:
            label:env: development
```

### Scaling Configuration
Environment-specific scaling parameters:

```yaml
groups:
  webservers:
    selector: "role=web"
    scaling:
      min: 2    # Production minimum
      max: 10   # Production maximum
      auto: true

# vs

groups:
  webservers:
    selector: "role=web"
    scaling:
      min: 1    # Development minimum
      max: 1    # Development maximum
      auto: false
```

## Migration from Ansible

### Step 1: Consolidate Inventory Files
Convert multiple Ansible inventory files into a single Anthesis inventory file:

```bash
# Before (Ansible)
ansible-inventory -i inventories/production/ --list
ansible-inventory -i inventories/staging/ --list

# After (Anthesis)
anthesis inventory load inventory.yaml
anthesis inventory select production-inventory
```

### Step 2: Update Command Usage
```bash
# Before (Ansible - multiple commands for different environments)
ansible-playbook -i inventories/production/hosts.yml playbook.yml
ansible-playbook -i inventories/staging/hosts.yml playbook.yml
ansible-playbook -i inventories/development/hosts.yml playbook.yml

# After (Anthesis - single file, multiple environments)
anthesis --inventories inventory.yaml apply playbook.yml --inventory production-inventory
anthesis --inventories inventory.yaml apply playbook.yml --inventory staging-inventory  
anthesis --inventories inventory.yaml apply playbook.yml --inventory development-inventory
```

## Example Usage

1. **Load the multi-inventory file:**
   ```bash
   anthesis inventory load examples/inventory.yaml
   ```

2. **List all available inventories:**
   ```bash
   anthesis inventory list-all
   ```

3. **Work with a specific inventory:**
   ```bash
   anthesis inventory select production-inventory
   ```

4. **Apply playbooks to specific inventory:**
   ```bash
   anthesis apply webserver.yaml --inventory production-inventory
   ```

This approach significantly simplifies inventory management while providing more flexibility and better organization than traditional Ansible inventory structures.

## Practical Example

Here's a complete workflow showing how the new multi-inventory approach improves upon Ansible:

### Before (Ansible - Multiple Files)
```
# Directory structure
inventories/
├── production/
│   ├── hosts.yml
│   └── group_vars/all.yml
├── staging/
│   ├── hosts.yml  
│   └── group_vars/all.yml
└── development/
    ├── hosts.yml
    └── group_vars/all.yml

# Commands needed
ansible-inventory -i inventories/production/hosts.yml --list
ansible-inventory -i inventories/staging/hosts.yml --list  
ansible-inventory -i inventories/development/hosts.yml --list
ansible-playbook -i inventories/production/hosts.yml deploy.yml
```

### After (Anthesis - Single File)
```
# Single file structure
inventories.yaml  # Contains all environments

# Single command for all operations
anthesis --inventories inventories.yaml inventories list-all
anthesis --inventories inventories.yaml inventories list production-inventory
anthesis --inventories inventories.yaml inventories list staging-inventory
anthesis --inventories inventories.yaml inventories list development-inventory
anthesis --inventories inventories.yaml apply deploy.yml --inventory production-inventory
```

### Mixed Configuration Files

Anthesis also supports mixing inventories and playbooks in the same file. This allows for completely self-contained automation scripts.

```yaml
# Mixed file: inventories + playbook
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
  description: "Deployment playbook"
  # ... playbook config
```

**Usage:**
```bash
anthesis apply mixed-config.yaml
```

This loads the inventory and executes the playbook from the same file.

### Key Benefits Demonstrated

1. **Single Source of Truth**: All inventory configurations in one file
2. **Consistent Interface**: Same command structure for all environments  
3. **Easy Comparison**: Can see differences between environments in one place
4. **Simplified CI/CD**: One file to manage in version control
5. **Reduced Errors**: No need to remember different paths for different environments
