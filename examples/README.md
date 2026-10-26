# Anthesis Examples

This directory contains example playbooks and inventory files to help you get started with Anthesis.

## Beginner Examples

### [simple-test.yaml](simple-test.yaml)
The simplest possible playbook. Start here!
- Uses `debug` module to print messages
- Good for testing your installation

### [webserver.yaml](webserver.yaml)
Basic web server setup with NGINX
- Install packages
- Manage files
- Start services
- Shows step dependencies

### [inventories.yaml](inventories.yaml)
Example inventory file showing host configuration
- Static host definitions
- SSH authentication setup
- Host groups

## Intermediate Examples

### [service-management.yaml](service-management.yaml)
Service lifecycle management
- Start/stop services
- Enable/disable services on boot
- Restart services after configuration changes

### [create-test-file.yaml](create-test-file.yaml)
File and directory operations
- Create directories
- Create files with content
- Set permissions
- Copy files

### [home-directory.yaml](home-directory.yaml)
Managing files in the connecting user's home directory
- Use `~` in `path` and `src`
- Create directories, files, and symlinks under `~`

### [file-transfer-demo.yaml](file-transfer-demo.yaml)
File transfer from host to remote machines
- Copy files using SCP
- Set file permissions on remote
- Set file ownership on remote (Linux/macOS)
- Verify file transfer

### [system-facts-demo.yaml](system-facts-demo.yaml)
Using system facts for conditional execution
- Automatic system information collection
- OS-specific tasks
- Conditional execution with `when`

## Advanced Examples

### [cross-platform-setup.yaml](cross-platform-setup.yaml)
Managing multiple operating systems
- Linux, macOS, and Windows tasks
- Platform detection
- Platform-specific package managers

### [multi-connector-inventory.yaml](multi-connector-inventory.yaml)
Using different connection types
- SSH connections (Linux/macOS)
- WinRM connections (Windows)
- Local execution
- Mixed environments

### [mixed-example.yaml](mixed-example.yaml)
Complete application deployment
- Multiple step types
- Dependencies between steps
- Real-world patterns

### [user-management.yaml](user-management.yaml)
User and group management
- Create users
- Manage SSH keys
- Set permissions

### [security-hardening.yaml](security-hardening.yaml)
Security configuration
- Firewall rules
- SSH hardening
- Service configuration

### [sysctl-hardening.yaml](sysctl-hardening.yaml)
Linux kernel hardening and tuning
- Runtime sysctl settings
- Persistent sysctl configuration
- Optional post-write reload

## How to Run Examples

1. **Review the playbook**:
   ```bash
   cat simple-test.yaml
   ```

2. **Create or use provided inventory**:
   ```bash
   cat inventories.yaml
   ```

3. **Preview changes (dry run)**:
   ```bash
   anthesis plan simple-test.yaml --inventories inventories.yaml
   ```

4. **Apply the playbook**:
   ```bash
   anthesis apply simple-test.yaml --inventories inventories.yaml
   ```

## Learning Path

1. Start with [simple-test.yaml](simple-test.yaml)
2. Try [webserver.yaml](webserver.yaml) to see multiple modules
3. Read [system-facts-demo.yaml](system-facts-demo.yaml) for conditionals
4. Explore [cross-platform-setup.yaml](cross-platform-setup.yaml) for advanced features
5. Review [multi-connector-inventory.yaml](multi-connector-inventory.yaml) for different connection types

## Creating Your Own

Use these examples as templates:
- Copy an example that's close to what you need
- Modify the `config` sections for each module
- Adjust the inventory to match your servers
- Test with `anthesis plan` before applying

## Documentation

- **[Syntax Guide](../docs/usage/syntax/index.md)**: Complete syntax reference
- **[Modules Guide](../docs/usage/modules.md)**: All available modules
- **[Usage Guide](../docs/usage/usage.md)**: CLI commands and options
- **[Connector Architecture](../docs/contributing/connector-architecture.md)**: SSH/WinRM/local setup

## Need Help?

If you're stuck:
1. Check the [Syntax Guide](../docs/usage/syntax/index.md)
2. Review similar examples in this directory
3. Use `--verbose` flag to see detailed logs
4. Check the [Troubleshooting](../docs/usage/usage.md#troubleshooting) section
