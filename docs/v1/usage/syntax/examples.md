# Complete Examples

## Example 1: Web Server Setup

**Playbook** (`webserver.yaml`):
```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: webserver-setup
  version: "1.0.0"
  description: Install and configure NGINX web server

targets:
  - production

steps:
  - name: install-nginx
    module: package
    config:
      packages:
        - name: nginx
          state: present

  - name: create-web-root
    module: file
    depends_on:
      - install-nginx
    config:
      path: /var/www/html
      state: directory
      mode: "755"

  - name: deploy-index-page
    module: file
    config:
      path: /var/www/html/index.html
      state: file
      mode: "644"
      content: |
        <html>
        <head><title>Welcome</title></head>
        <body><h1>Hello from Anthesis!</h1></body>
        </html>

  - name: start-nginx
    module: service
    depends_on:
      - install-nginx
    config:
      name: nginx
      state: started
      enabled: true
```

**Inventory** (`inventory.yaml`):
```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: production
  description: "Production web servers"

hosts:
  - hostname: web-01
    address: 192.168.1.10
    user: ubuntu
    auth_method: ssh_key
    key_file: ~/.ssh/id_rsa
    groups:
      - webservers

groups:
  webservers:
    vars:
      nginx_port: 80
```

**Run it:**
```bash
# Preview changes
anthesis plan webserver.yaml --inventories inventory.yaml

# Apply
anthesis apply webserver.yaml --inventories inventory.yaml
```

## Example 2: Multi-Server Application

**Playbook** (`app.yaml`):
```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: app-deployment
  version: "1.0.0"

targets:
  - production

steps:
  - name: create-app-directory
    module: file
    config:
      path: /opt/myapp
      state: directory
      mode: "755"

  - name: install-dependencies
    module: package
    config:
      packages:
        - name: python3
          state: present
        - name: python3-pip
          state: present

  - name: create-app-user
    module: user
    config:
      name: myapp
      state: present
      shell: /bin/false

  - name: deploy-app-config
    module: file
    config:
      path: /opt/myapp/config.json
      state: file
      mode: "640"
      owner: myapp
      content: |
        {
          "port": 8080,
          "database": "postgresql://localhost/myapp"
        }

  - name: start-app-service
    module: service
    depends_on:
      - create-app-directory
      - install-dependencies
    config:
      name: myapp
      state: started
      enabled: true
```

## Example 3: Cross-Platform Setup

```yaml
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: cross-platform
  version: "1.0.0"

targets:
  - mixed-env

steps:
  # Linux-specific tasks
  - name: install-linux-tools
    module: package
    when: "facts.os_family == 'Linux'"
    config:
      packages:
        - name: htop
        - name: vim

  # macOS-specific tasks
  - name: install-macos-tools
    module: package
    when: "facts.os == 'Darwin'"
    config:
      packages:
        - name: wget

  # Windows-specific tasks
  - name: install-windows-tools
    module: package
    when: "facts.os == 'Windows'"
    config:
      packages:
        - name: git

  # Cross-platform task
  - name: create-shared-directory
    module: file
    config:
      path: /opt/shared
      state: directory
```

## Example 4: Mixed Configuration File

Anthesis supports defining both inventories and playbooks in a single YAML file using document separators. This is useful for self-contained automation scripts.

**Mixed File** (`deploy.yaml`):
```yaml
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: local-inventory
  version: "1.0.0"
  description: "Local test inventory"

hosts:
  - hostname: localhost
    address: 127.0.0.1
    port: 22
    user: test
    connector_type: local
    groups:
     - test

groups:
  test:
    vars:
      env: test_env

---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: deploy-playbook
  version: "1.0.0"
  description: Deploy application

targets:
  - test

parallel: 2

steps:
  - name: debug
    module: debug
    config:
      message: "Deploying to {{ env }}"
```

**Run the mixed file:**
```bash
anthesis apply deploy.yaml
```

This loads the inventory and executes the playbook from the same file.