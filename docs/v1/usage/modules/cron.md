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
    schedule: "0 2 * * 1-5"          # Optional: 5-field cron expression (Unix and supported Windows shapes)
    # Alternatively, when schedule is omitted, all five fields below are required:
    minute: "0"                      # Required if schedule omitted: 0-59 (or *)
    hour: "2"                        # Required if schedule omitted: 0-23 (or *)
    day: "*"                         # Required if schedule omitted: 1-31 (or *)
    month: "*"                       # Required if schedule omitted: 1-12 (or *)
    weekday: "1-5"                   # Required if schedule omitted: 0-6, 0 is Sunday (or *)
    job: "/usr/local/bin/backup.sh"  # Required for state: present
```

## Windows Targets

`state: present` manages a Scheduled Task via `schtasks /Create /F` (the task is
recreated on every apply; `state: absent` deletes it). `schtasks` supports a
fixed set of frequencies, so only these schedule shapes map faithfully —
anything else (lists like `1,2`, ranges like `1-5`, month-bound schedules, or
hour intervals with a pinned minute) fails both `plan` and `apply` with an
explicit error instead of installing a different schedule than requested:

- every minute (`* * * * *`) or every N minutes (`*/N * * * *`)
- daily at a specific time (`M H * * *`)
- weekly on one weekday (`M H * * D`, with `D` as 0-6/7 or a three-letter name)
- monthly on one day of the month (`M H D * *`)

`user:` is ignored on Windows; the task runs as the connecting user.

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

## Plan Behavior

Planning runs without host credentials, so a privileged crontab read
(`crontab -u <user>`) can fail at plan time even though apply succeeds with
the sudo password. In that case the plan assumes the job needs creating or
removing rather than failing; apply re-checks and reports the real state.