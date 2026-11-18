# Firewall Module (`firewall`)

The Firewall module manages cross-platform firewall rules. It supports UFW, firewalld, and iptables on Linux, and `netsh advfirewall` on Windows.

## Configuration

The module requires batch processing via the `rules` list, and optionally allows specifying the firewall backend at the configuration level.

```yaml
- name: manage-firewall
  module: firewall
  config:
    provider: iptables # Optional: Force specific provider on Linux (ufw, firewalld, iptables)
    rules:
      - name: "HTTPS-Inbound"
        state: present
        action: allow
        port: "443"
        protocol: tcp
      - name: "Block-Bad-IP"
        state: present
        action: deny
        source: "1.2.3.4"
```

## Configuration Parameters

- `provider`: Optional. Explicit provider for Linux (`ufw`, `firewalld`, `iptables`). Overrides automatic detection natively.
- `rules`: Required. List of firewall rules to apply.

## Rule Parameters

- `name`: Required. Unique name for the rule.
- `state`: `present` (default) or `absent`.
- `action`: Required when `state: present`. One of `allow`, `deny`, or `reject` (`reject` falls back to `deny` on UFW and `block` on Windows).
- `direction`: `in` (default) or `out`.
- `protocol`: `tcp`, `udp`, `icmp`, or `any` (default).
- `port`: Port number or range as a quoted string (e.g., `"80"`, `"1000-2000"`). Unquoted YAML integers are ignored.
- `source`: Source IP or CIDR (supported on `iptables`, `firewalld`, and Windows `netsh`; ignored by the `ufw` provider).
- `destination`: Destination IP or CIDR (supported on `iptables` and `firewalld`; ignored on `ufw` and Windows).
- `insert`: Boolean (`true` or `false` default). When true on `iptables` or `ufw`, inserts the rule at the top of the chain before other rules.

## Linux Implementation

The module automatically detects the available firewall tool on Linux (if `provider` is omitted):
1. **UFW**: Preferred on Ubuntu/Debian. Rules are tagged with `anthesis-fw-name=<name>` in comments.
2. **firewalld**: Preferred on RHEL/CentOS/Fedora systems. Uses `--direct` rules mirroring iptables. 
3. **iptables**: Fallback if UFW and firewalld are not found. Rules use the `-m comment` module with the same naming convention.

## Example: Pre-pending overrides

When using firewalls processing rules sequentially like `iptables` and `ufw`, where you might need to insert an `allow` rule **above** an existing catch-all `deny` or `drop` rule, simply add `insert: true` to the rule. By default, rules are appended at the bottom. Note: The `insert` parameter currently only impacts `iptables` and `ufw`. 

## Examples

```yaml
# Batch update rules
- name: configure-firewall-baseline
  module: firewall
  config:
    provider: "firewalld"
    rules:
      - name: "Allow-SSH"
        action: allow
        port: "22"
      - name: "Allow-HTTP"
        action: allow
        port: "80"
      - name: "Deny-Telnet"
        action: deny
        port: "23"

# Remove a specific rule
- name: cleanup-firewall
  module: firewall
  config:
    rules:
      - name: "Old-Rule"
        state: absent
```