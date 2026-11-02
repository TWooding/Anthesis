# Anthesis v1 Documentation

Reference for the `anthesis/v1` surface: playbook syntax, modules, CLI, and APIs.

- [Syntax Guide](usage/syntax/index.md) -- playbook and inventory syntax reference (start here)
- [Usage Guide](usage/usage.md) -- installation, CLI commands, and configuration
- [Systemd Service Setup](usage/usage.md#run-as-a-systemd-service-linux) -- one-command Linux service install
- [Agent Mode](usage/agent-mode.md) -- pull-based continuous configuration management
- [Web Dashboard](usage/web-dashboard.md) -- UI for monitoring, RBAC, and scheduled jobs
- [Modules](usage/modules.md) -- built-in module reference
- [Error Guide](usage/error-guide.md) -- understanding and resolving errors
- [Multi-Inventory](usage/multi-inventory.md) -- managing multiple inventories
- [Web API](usage/api.md) -- REST API reference
- [Security](usage/security.md) -- credential handling and security notes
- [Environment Variables](usage/environment-variables.md) -- `ANTHESIS_*` configuration variables
- [Best Practices](usage/best_practices.md) -- recommended playbook patterns

When `v2` lands, its docs will live in a sibling `docs/v2/` directory and `v1`
will remain here unchanged.
