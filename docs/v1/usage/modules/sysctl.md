# Sysctl Module (`sysctl`)

The Sysctl module manages Linux kernel parameters at runtime and persistently.

## Supported Platforms

- Linux

The module validates the target OS and returns an error for non-Linux hosts.

## Configuration

You can provide either a single `name`/`value` pair or a `params` map.

```yaml
- name: harden-kernel-networking
  module: sysctl
  config:
    params:
      net.ipv4.ip_forward: "0"
      net.ipv4.conf.all.accept_redirects: "0"
      net.ipv4.conf.default.accept_redirects: "0"
    persist: true
    reload: true
    config_file: /etc/sysctl.d/99-anthesis.conf
```

## Parameters

- `name`: Optional. Single kernel parameter key.
- `value`: Optional. Value for `name`.
- `params`: Optional. Map of `key: value` sysctl parameters.
- `persist`: Optional (default: `true`). Persist settings to `config_file`.
- `reload`: Optional (default: `false`). Run `sysctl -p <config_file>` after persistent changes.
- `config_file`: Optional (default: `/etc/sysctl.d/99-anthesis.conf`). Target file for persistent settings.

## Idempotency

- Runtime values are checked before applying `sysctl -w`.
- Persistent configuration is reconciled line-by-line in `config_file`.
- Duplicate entries for managed keys are normalized to a single final value.

## Examples

```yaml
# Single setting (runtime + persistent)
- name: tune-vm-swappiness
  module: sysctl
  config:
    name: vm.swappiness
    value: "10"

# Runtime-only setting
- name: temporary-conntrack-boost
  module: sysctl
  config:
    name: net.netfilter.nf_conntrack_max
    value: "262144"
    persist: false

# Batch settings without reload
- name: baseline-sysctl
  module: sysctl
  config:
    params:
      fs.inotify.max_user_watches: "524288"
      kernel.pid_max: "4194304"
    persist: true
    reload: false
```
