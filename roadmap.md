# Anthesis Roadmap

## Developer Experience
- IDE support with LSP

## Architecture & Core

## State Management Enhancements

**Planned Features:**
- State persistence and drift detection
- Rollback capabilities for failed deployments
- Incremental execution to resume interrupted playbooks
- State comparison and reporting

## Security Enhancements

**Planned Features:**
- Secrets management integration (HashiCorp Vault, AWS Secrets Manager)
- `as.password_ref`: named secret references for escalation passwords, backed by the secrets-management integration (today the `as` block uses the host's `sudo_password`, falling back to its `password`)
- Audit logging for all operations
- Encrypted configuration storage

## Multi-Cloud & Hybrid Support

**Current Foundation:**
- Extensible provider interface for cloud integrations

**Planned Features:**
- AWS EC2 dynamic discovery
- Kubernetes cluster discovery
- Additional cloud providers (Azure, GCP)
- Hybrid cloud scenarios with cross-provider orchestration
- Cloud-specific modules (e.g., AWS S3, Azure Blob Storage)

## Collaboration Features

**Planned Features:**
- Git integration for change tracking and version control
- Shared module registry for community contributions
- CI/CD pipeline integration

## Additional Planned Enhancements

- Advanced error recovery and retry mechanisms
- Performance optimizations for large-scale deployments
- Enhanced monitoring and metrics collection
- Plugin system for third-party extensions
- Support for additional protocols (e.g., REST APIs, message queues)