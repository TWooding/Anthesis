# Anthesis Roadmap

## Developer Experience

**Planned Features:**
- IDE support with LSP

## State Management

**Planned Features:**
- Incremental execution to resume interrupted playbooks
- State persistence and drift detection — foundational design work first; later state features build on it

## Security

**Planned Features:**
- Secrets management integration (HashiCorp Vault, AWS Secrets Manager)
- `as.password_ref`: named secret references for escalation passwords, backed by the secrets-management integration (today the `as` block uses the host's `sudo_password`, falling back to its `password`)
- Audit logging for all operations

## Additional Planned Enhancements

- Advanced error recovery and retry mechanisms
- Performance optimizations for large-scale deployments
- Enhanced monitoring and metrics collection
- Plugin system for third-party extensions

**Current Foundation:**
- Extensible provider interface for cloud integrations

**Planned Features:**
- Kubernetes cluster discovery
