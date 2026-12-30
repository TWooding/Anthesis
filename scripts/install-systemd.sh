#!/usr/bin/env bash
set -euo pipefail

SERVICE_NAME="anthesis"
SERVICE_USER="anthesis"
SERVICE_GROUP="anthesis"
INSTALL_BIN="/usr/local/bin/anthesis"
SERVICE_UNIT_DEST="/etc/systemd/system/${SERVICE_NAME}.service"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
SERVICE_UNIT_SRC="${REPO_ROOT}/deploy/systemd/anthesis.service"

BINARY_PATH=""

usage() {
  cat <<'EOF'
Install Anthesis as a systemd service.

Usage:
  sudo ./scripts/install-systemd.sh [--binary /path/to/anthesis]

Options:
  --binary PATH   Use an existing Anthesis binary instead of building from source.
  -h, --help      Show this help message.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --binary)
      shift
      if [[ $# -eq 0 ]]; then
        echo "error: --binary requires a path" >&2
        exit 1
      fi
      BINARY_PATH="$1"
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage
      exit 1
      ;;
  esac
  shift
done

if [[ "${EUID}" -ne 0 ]]; then
  echo "error: this script must run as root (use sudo)" >&2
  exit 1
fi

if ! command -v systemctl >/dev/null 2>&1; then
  echo "error: systemctl not found; this host does not appear to use systemd" >&2
  exit 1
fi

if [[ ! -d "/run/systemd/system" ]]; then
  echo "error: systemd is not running as PID 1 on this host" >&2
  exit 1
fi

if [[ ! -f "${SERVICE_UNIT_SRC}" ]]; then
  echo "error: service unit file not found: ${SERVICE_UNIT_SRC}" >&2
  exit 1
fi

if [[ -z "${BINARY_PATH}" ]]; then
  if [[ -x "${REPO_ROOT}/dist/anthesis" ]]; then
    BINARY_PATH="${REPO_ROOT}/dist/anthesis"
  elif [[ -x "${REPO_ROOT}/anthesis" ]]; then
    BINARY_PATH="${REPO_ROOT}/anthesis"
  else
    if ! command -v go >/dev/null 2>&1; then
      echo "error: go compiler not found and no binary provided with --binary" >&2
      exit 1
    fi

    TMP_BIN="$(mktemp /tmp/anthesis.XXXXXX)"
    echo "Building Anthesis from source..."
    (
      cd "${REPO_ROOT}"
      VERSION="$(git describe --tags --dirty 2>/dev/null || echo dev)"
      go build -ldflags="-s -w -X github.com/twooding/anthesis/internal/version.Version=${VERSION}" -trimpath -o "${TMP_BIN}" ./cmd/anthesis
    )
    BINARY_PATH="${TMP_BIN}"
  fi
fi

if [[ ! -f "${BINARY_PATH}" ]]; then
  echo "error: binary not found: ${BINARY_PATH}" >&2
  exit 1
fi

NOLOGIN_BIN="/usr/sbin/nologin"
if [[ ! -x "${NOLOGIN_BIN}" ]]; then
  if [[ -x "/usr/bin/nologin" ]]; then
    NOLOGIN_BIN="/usr/bin/nologin"
  else
    NOLOGIN_BIN="/bin/false"
  fi
fi

if ! getent group "${SERVICE_GROUP}" >/dev/null 2>&1; then
  groupadd --system "${SERVICE_GROUP}"
fi

if ! id -u "${SERVICE_USER}" >/dev/null 2>&1; then
  useradd \
    --system \
    --gid "${SERVICE_GROUP}" \
    --home-dir /var/lib/anthesis \
    --create-home \
    --shell "${NOLOGIN_BIN}" \
    "${SERVICE_USER}"
fi

install -m 0755 "${BINARY_PATH}" "${INSTALL_BIN}"
install -D -m 0644 "${SERVICE_UNIT_SRC}" "${SERVICE_UNIT_DEST}"

mkdir -p /var/lib/anthesis
chown -R "${SERVICE_USER}:${SERVICE_GROUP}" /var/lib/anthesis
chmod 0750 /var/lib/anthesis

if [[ -d /etc/default ]] && [[ ! -f /etc/default/anthesis ]]; then
  cat > /etc/default/anthesis <<'EOF'
# Anthesis systemd overrides
ANTHESIS_WEB_HOST=127.0.0.1
ANTHESIS_WEB_PORT=8080
# ANTHESIS_CONFIG=/var/lib/anthesis/.anthesis.yaml
# ANTHESIS_DB=/var/lib/anthesis/anthesis.db
EOF
  chmod 0640 /etc/default/anthesis
fi

systemctl daemon-reload
systemctl enable --now "${SERVICE_NAME}"

echo "Anthesis service installed and started."
echo "Check status with: systemctl status ${SERVICE_NAME} --no-pager"
