# Environment Variables Reference

Anthesis uses environment variables for configuration. Environment variables take precedence over the configuration file but can be overridden by command-line flags.

The `ANTHESIS_` prefix is used for most configuration variables. Nested configuration properties in the YAML file map to environment variables using underscores (e.g., `web.session_secret` becomes `ANTHESIS_WEB_SESSION_SECRET`).

## Global Configuration

These variables affect the general behavior of Anthesis.

| Variable | Description | Default |
| :--- | :--- | :--- |
| `ANTHESIS_CONFIG` | Path to the configuration file. | `$HOME/.anthesis.yaml` |
| `ANTHESIS_LOG_LEVEL` | Logging verbosity (`debug`, `info`, `warn`, `error`). | `info` |
| `ANTHESIS_VERBOSE` | Enable verbose output (boolean: `true`/`false`). | `false` |
| `ANTHESIS_INVENTORIES` | Path to the default inventories file. | |
| `ANTHESIS_MAX_PARALLEL`| Maximum number of parallel executions. | `10` |
| `NO_COLOR` | If set (any value), disables colored output in logs. | |

## Connection Settings

| Variable | Description | Default |
| :--- | :--- | :--- |
| `ANTHESIS_CONNECTION_SSH_TIMEOUT` | SSH connection timeout in seconds. | `30` |
| `ANTHESIS_CONNECTION_SSH_KEEP_ALIVE` | Enable SSH keep-alive (boolean). | `false` |
| `ANTHESIS_CONNECTION_SSH_KEEP_ALIVE_DURATION` | SSH keep-alive interval in seconds. | `300` |
| `SSH_AUTH_SOCK` | Path to the SSH agent socket for authentication. | |

## Web & Security

These variables are primarily used when running Anthesis in web mode (`anthesis web`).

| Variable | Description | Default |
| :--- | :--- | :--- |
| `ANTHESIS_PORT` | Port the web server listens on. | `8080` |
| `ANTHESIS_DB` | Path to the SQLite database file. | |
| `ANTHESIS_WEB_SESSION_SECRET` | Secret key for session encryption. | (Auto-generated) |
| `ANTHESIS_SESSION_SECRET` | Legacy alias for session secret. | |
| `ANTHESIS_WEB_SESSION_TIMEOUT` | Session timeout in minutes. | `480` |
| `ANTHESIS_WEB_INACTIVITY_TIMEOUT` | Inactivity timeout in minutes. | `30` |
| `ANTHESIS_WEB_HEALTH_CHECK_INTERVAL`| Interval for background health checks in seconds. | `120` |
| `ANTHESIS_SECURITY_DISALLOW_LOCAL` | Deny connections to localhost and local interface addresses, regardless of connector type (boolean). | `false` |
| `ANTHESIS_SECURITY_SECURE_COOKIES`| Set the Secure flag on session cookies (requires HTTPS).| `false` |

## Single Sign-On (OAuth2)

| Variable | Description |
| :--- | :--- |
| `ANTHESIS_WEB_SSO_ENABLED` | Enable OAuth2/SSO authentication (boolean). |
| `ANTHESIS_WEB_SSO_CLIENT_ID` | OAuth2 Client ID. |
| `ANTHESIS_WEB_SSO_CLIENT_SECRET` | OAuth2 Client Secret. |
| `ANTHESIS_WEB_SSO_AUTH_URL` | OAuth2 Authorization URL. |
| `ANTHESIS_WEB_SSO_TOKEN_URL` | OAuth2 Token URL. |
| `ANTHESIS_WEB_SSO_USERINFO_URL` | OAuth2 User Info URL. |
| `ANTHESIS_WEB_SSO_REDIRECT_URL` | OAuth2 Redirect URL. |
| `ANTHESIS_WEB_SSO_SCOPES` | Comma-separated list of OAuth2 scopes. |
