# Agent Mode (Pull Mode)

Anthesis provides a powerful **agent mode** allowing you to use a "pull-based" configuration management pattern. Instead of running `anthesis apply` manually (or via CI/CD), the agent periodically checks a specified source for changes and autonomously applies the desired state configuration.

## Starting the Agent

You can start the Anthesis agent via the `anthesis agent` command:

```bash
# Poll a local file every 1 minute
anthesis agent --source /var/lib/anthesis/playbook.yaml --interval 1m

# Poll a remote playbook URL every 10 minutes
anthesis agent --source https://internal.repo/config/webserver.yaml --interval 10m
```

### Required Arguments
- `--source`: This defines the authoritative source for the playbook. It can either be a local file path or a remote URL (HTTP/HTTPS).
- `--interval`: (Optional) The recurrent interval at which the agent wakes up to refresh state. Default is `5m`.

## How it Works

1. **Initial & Periodic Wake-up**: The agent executes an initial reconciliation run immediately on startup, then wakes up once every `--interval`.
2. **Fetch Phase**: The agent reads `--source` (local file or HTTP/HTTPS URL), loads any `Inventory` documents bundled in the YAML stream, and parses the `Playbook`.
3. **Plan Phase**: It collects facts, connects to the target host(s), and generates an execution plan. Any planning error on any host aborts that cycle without applying.
4. **Apply Phase**: If the plan reports changes on at least one host, the playbook is applied to return the node to the desired state.

## Best Practices

* **Agent as Source of Truth**: When the agent is running on a node, ad-hoc changes should generally be avoided since the agent will self-heal the environment during its next run.
* **Combined Configs**: For agents referencing remote URLs, combine your Inventory definition with your Playbook file by using `---` valid syntax separators. Doing so allows the remote file to control all necessary execution variables.
* **Local Targeting**: By default, in an agent topology, the target system inside the inventory is typically predefined as a local connection or the hostname of the system itself, keeping executions decentralized.
