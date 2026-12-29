# Agent Mode (Pull Mode)

Anthesis can run as a long-running pull-mode agent. The agent watches one source revision, applies it when it changes, records the converged revision in a state file, and periodically re-plans the last converged revision to repair drift.

## Starting the Agent

```bash
# Local file, checking every minute
anthesis agent --source /var/lib/anthesis/playbook.yaml --interval 1m

# Raw HTTPS URL (unauthenticated)
anthesis agent --source https://config.internal/webserver.yaml --interval 10m

# Git branch over HTTPS
anthesis agent \
  --source git+https://git.example.com/org/infra.git \
  --ref refs/heads/main \
  --path hosts/web-01/playbook.yaml \
  --interval 1m \
  --drift-interval 1h \
  --state-file /var/lib/anthesis-agent/state.json \
  --git-token-file /etc/anthesis/git-token

# Git over SSH
anthesis agent \
  --source git+ssh://git@git.example.com/org/infra.git \
  --ref refs/heads/main \
  --path hosts/web-01/playbook.yaml \
  --ssh-key-file /etc/anthesis/git-ssh-key \
  --known-hosts-file /etc/anthesis/known_hosts

# One reconcile cycle for cron/CI or testing (exit code reflects failure)
anthesis agent --source ./playbook.yaml --state-file ./state.json --once
```

### Flags

| Flag | Description |
|---|---|
| `--source` | Required. Local path, `file://`, `https://` (raw, unauthenticated), `git+https://`, or `git+ssh://`. Plain `http://` is only allowed for loopback hosts. |
| `--interval` | Poll and reconciliation interval (default `5m`). |
| `--drift-interval` | How often the last converged revision is re-planned to repair drift (default: same as `--interval`). |
| `--state-file` | State file path (default `~/.anthesis/agent-state.json`). |
| `--ref` | Git only, required. Full ref: `refs/heads/<branch>` or `refs/tags/<tag>`. |
| `--path` | Git only, required. Relative slash-separated path to the playbook inside the repository. |
| `--git-username` | Username for git HTTPS token auth (default `x-access-token`; `oauth2` for GitLab OAuth tokens). |
| `--git-token-file` | File containing a git HTTPS token. Falls back to `$CREDENTIALS_DIRECTORY/git-token`, then `ANTHESIS_AGENT_GIT_TOKEN`. |
| `--ssh-key-file` | SSH deploy key. Falls back to `$CREDENTIALS_DIRECTORY/git-ssh-key`. |
| `--ssh-key-passphrase-file` | Key passphrase file. Falls back to `$CREDENTIALS_DIRECTORY/git-ssh-key-passphrase`, then `ANTHESIS_AGENT_SSH_KEY_PASSPHRASE`. |
| `--known-hosts-file` | Required for `git+ssh`: pinned `known_hosts` file. |
| `--ca-file` | Additional PEM CA bundle for git HTTPS. |
| `--once` | Run a single reconcile cycle and exit. |

## How it Works

1. **Probe**: each tick resolves the source revision. For git this lists the remote ref without downloading objects; for files and HTTP URLs the bundle digest is computed (file digests include `import_macros` files).
2. **Decide**: reconcile when the revision changed, the previous attempt failed, or `--drift-interval` has elapsed since the last successful converge. Otherwise the tick is a no-op with no host connections.
3. **Load**: git refs are fetched into memory at depth 1. No working tree is created; only the configured ref and playbook path (plus relative `import_macros` inside the same commit tree) are read. Symlinks, submodules, oversized files, and import paths escaping the repository root are rejected. Inventory documents bundled in the playbook file are loaded and replace inventories from the previous revision.
4. **Plan**: collects facts and computes changes. Any planning error on any host aborts the cycle without applying.
5. **Apply**: applies only when the plan reports changes.
6. **Record state**: the converged revision is written to the state file atomically (temp file, fsync, rename) only after a successful plan/apply. A "no changes" result still records the new revision as converged.

### Revisions and state

The state file records the source identity, the last converged revision (git commit SHA or bundle digest), when it converged, when it last changed anything, the last result, and the last error. It contains no credentials and no playbook content.

- A successful apply of a new revision writes `revision` and `last_result: applied` (or `converged` if no changes were needed).
- Drift repaired on the same revision writes `drift_repaired` and updates `last_change_at`.
- A failed probe/load/parse/plan/apply does not advance the revision; the failure is recorded and retried with exponential backoff (`interval × 2^(failures-1)`, capped at 30 minutes or the interval if longer, with ±20% jitter). Once a new revision is loaded, the agent does not fall back to reconciling the old revision.
- If the state file is missing, corrupt, or belongs to a different source, the agent warns and reconciles from scratch. A symlinked state file is refused.

### Branches and tags

One agent instance tracks one ref. Branches can separate environments (for example `refs/heads/dev`, `refs/heads/test`, `refs/heads/acceptance`, `refs/heads/prod`), and tags can pin a release. Use one agent instance and state file per tracked ref. Removing the tracked branch makes probes fail: the agent backs off and keeps the last applied revision; the host is not reverted automatically.

## Security

- **Git client**: git operations use an in-process client; credentials are not passed to child processes or written to git configuration on disk.
- **Credential sources**: credentials are read from the configured file, `$CREDENTIALS_DIRECTORY/<name>`, or the documented environment variable, in that order. They are re-read on each fetch, so rotating a file does not require a restart. Secret values are not accepted in source URLs, command-line flags, configuration files, or playbooks.
- **Transport**: HTTPS uses the system CA store plus optional `--ca-file`; plain HTTP is loopback-only. SSH requires `--known-hosts-file`; unknown or mismatched host keys fail the fetch.
- **Repository content**: read from the commit tree in memory; imports are confined to the repository root; symlinks and submodules are rejected; per-file and bundle size limits apply. `secrets_file` in an inventory stays a host-local path resolved at apply time.
- **Credentials in hosted git**: tokens and deploy keys are scoped to a repository, not a branch. If environments need separate read access, use separate repositories.
- **Process permissions**: the sample systemd unit runs as an unprivileged user with `NoNewPrivileges=true`, an empty `CapabilityBoundingSet=`, and `ProtectSystem=strict`. Together those block `sudo` escalation and host filesystem writes outside the state directory; if the agent must manage system resources on the host itself, relax those directives deliberately (with narrow `ReadWritePaths=` and `sudoers` rules).
- **Status**: the state file and journald logs record the sanitized source description, revisions, and truncated errors. The agent opens no listening sockets. Run one agent per state file.

## Running as a systemd Service

A sample unit is provided in [`deploy/systemd/anthesis-agent.service`](../../../deploy/systemd/anthesis-agent.service). Run one unit per host with its own state file.

```bash
sudo install -m 0644 deploy/systemd/anthesis-agent.service /etc/systemd/system/anthesis-agent.service
sudo install -d -m 0700 -o anthesis -g anthesis /var/lib/anthesis-agent
sudo mkdir -p /etc/anthesis
sudo install -m 0600 /dev/null /etc/anthesis/git-token   # then write the token

sudo tee /etc/default/anthesis-agent >/dev/null <<'EOF'
ANTHESIS_AGENT_SOURCE=git+https://git.example.com/org/infra.git
ANTHESIS_AGENT_REF=refs/heads/main
ANTHESIS_AGENT_PATH=hosts/web-01/playbook.yaml
ANTHESIS_AGENT_INTERVAL=1m
ANTHESIS_AGENT_DRIFT_INTERVAL=1h
ANTHESIS_AGENT_STATE_FILE=/var/lib/anthesis-agent/state.json
EOF

sudo systemctl daemon-reload
sudo systemctl enable --now anthesis-agent
```

Create the unprivileged `anthesis` user first, or adjust `User=`/`Group=` in the unit. Uncomment the relevant `LoadCredential=` lines for your source. The first run creates `anthesis.yaml` under the state directory with generated secrets.

## Best Practices

- **Managed hosts**: avoid ad-hoc changes on agent-managed hosts; the next drift check will revert them.
- **Combined configs**: bundle `Inventory` documents with the playbook using `---` separators when the source should control targeting too.
- **Local targeting**: in an agent topology, target hosts typically use the `local` connector or the host's own name so executions stay decentralized.
- **Monitoring**: watch `last_check_at`, `last_result`, and `consecutive_failures` in the state file or journald.
