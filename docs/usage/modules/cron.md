# Cron Module (`cron`)

The Cron module manages scheduled tasks. It uses native crontab on Unix/macOS and Scheduled Tasks (`schtasks`) on Windows.

## Configuration

```yaml
- name: weekday-backup
  module: cron
  config:
    name: backup-job                 # Required: Unique name for the task
    state: present                   # Optional: present, absent (default: present)
    user: root                       # Optional: User to run the task as (Unix only)
    schedule: "0 2 * * 1-5"          # Optional: 5-field cron expression
    # Alternatively, specify fields individually:
    minute: "0"                      # Optional: 0-59
    hour: "2"                        # Optional: 0-23
    day: "*"                         # Optional: 1-31
    month: "*"                       # Optional: 1-12
    weekday: "1-5"                   # Optional: 0-6 (0 is Sunday)
    job: "/usr/local/bin/backup.sh"  # Required for state: present
    user: root                       # Optional: User to run the task as (Unix only)
    schedule: "0 2 * * 1-5"          # Optional: 5-field cron expression
    # Alternatively, specify fields individually:
    minute: "0"                      # Optional: 0-59
    hour: "2"                        # Optional: 0-23
    day: "*"                         # Optional: 1-31
    month: "*"                       # Optional: 1-12
    weekday: "1-5"                   # Optional: 0-6 (0 is Sunday)
    job: "/usr/local/bin/backup.sh"  # Required for state: present
```

## Idempotency

On Unix systems, Anthesis adds a comment marker `# anthesis-cron-name=` to the crontab. This allows the module to identify, update, or remove its own entries without interfering with other cron jobs.

## Examples

```yaml
# Add or update cron job
- name: schedule-daily-report
  module: cron
  config:
    name: daily-report
    state: present
    minute: "30"
    hour: "6"
    day: "*"
    month: "*"
    weekday: "*"
    job: "/opt/myapp/report.sh"

# Remove cron job
- name: remove-daily-report
  module: cron
  config:
    name: daily-report
    state: absent
```