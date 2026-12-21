#!/usr/bin/env bash

set -euo pipefail
IFS=$'\n\t'

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RUNNER_BINARY="${SCRIPT_DIR}/runner"
RUNNER_API_URL="${RUNNER_API_URL:-}"
registration_token="${RUNNER_REGISTRATION_TOKEN:-}"
unset RUNNER_REGISTRATION_TOKEN
RUNNER_TAGS="${RUNNER_TAGS:-}"
RUNNER_TAGS_FROM_EC2_METADATA="${RUNNER_TAGS_FROM_EC2_METADATA:-}"
RUNNER_TAGS_FROM_GCP_METADATA="${RUNNER_TAGS_FROM_GCP_METADATA:-}"

fail() {
  echo "Error: $*" >&2
  exit 1
}

validate_environment_value() {
  local name="$1"
  local value="$2"

  [ -n "${value}" ] || fail "${name} is required"
  case "${value}" in
    *$'\n'* | *$'\r'*) fail "${name} must not contain newlines" ;;
  esac
}

quote_environment_value() {
  local value="$1"

  value="${value//\\/\\\\}"
  value="${value//\"/\\\"}"
  printf '"%s"' "${value}"
}

[ "$(id -u)" -eq 0 ] || fail "run install.sh as root"
[ -f "${RUNNER_BINARY}" ] || fail "runner binary is missing from the release bundle"
command -v systemctl >/dev/null 2>&1 || fail "systemd is required"
validate_environment_value "RUNNER_API_URL" "${RUNNER_API_URL}"
validate_environment_value "RUNNER_REGISTRATION_TOKEN" "${registration_token}"
if [ -n "${RUNNER_TAGS}" ]; then
  validate_environment_value "RUNNER_TAGS" "${RUNNER_TAGS}"
fi
if [ -n "${RUNNER_TAGS_FROM_EC2_METADATA}" ]; then
  validate_environment_value "RUNNER_TAGS_FROM_EC2_METADATA" "${RUNNER_TAGS_FROM_EC2_METADATA}"
fi
if [ -n "${RUNNER_TAGS_FROM_GCP_METADATA}" ]; then
  validate_environment_value "RUNNER_TAGS_FROM_GCP_METADATA" "${RUNNER_TAGS_FROM_GCP_METADATA}"
fi

# Azure gallery images do not include the Ubuntu cloud user. The service
# runs as that user, so create it before systemd starts the unit.
if ! id ubuntu >/dev/null 2>&1; then
  useradd --create-home --shell /bin/bash ubuntu
fi
if getent group docker >/dev/null 2>&1; then
  usermod -aG docker ubuntu
fi

install -d -m 0755 /usr/local/bin
install -m 0755 "${RUNNER_BINARY}" /usr/local/bin/superplane-runner

install -d -m 0700 /var/lib/superplane-runner
{
  printf 'RUNNER_API_URL='
  quote_environment_value "${RUNNER_API_URL}"
  printf '\nRUNNER_TAGS='
  quote_environment_value "${RUNNER_TAGS}"
  printf '\nRUNNER_TAGS_FROM_EC2_METADATA='
  quote_environment_value "${RUNNER_TAGS_FROM_EC2_METADATA}"
  printf '\nRUNNER_TAGS_FROM_GCP_METADATA='
  quote_environment_value "${RUNNER_TAGS_FROM_GCP_METADATA}"
  printf '\n'
} > /etc/default/superplane-runner
chmod 0600 /etc/default/superplane-runner

install -d -m 0700 -o ubuntu -g ubuntu /run/superplane-runner
token_file=$(mktemp /run/superplane-runner-registration.XXXXXX)
trap 'rm -f -- "$token_file" /run/superplane-runner/registration-token' EXIT
printf '%s' "${registration_token}" > "${token_file}"
unset registration_token
chown ubuntu:ubuntu "${token_file}"
mv -fT -- "${token_file}" /run/superplane-runner/registration-token

cat > /etc/systemd/system/superplane-runner.service <<'UNITEOF'
[Unit]
Description=SuperPlane Runner
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=ubuntu
Group=ubuntu
EnvironmentFile=/etc/default/superplane-runner
WorkingDirectory=/home/ubuntu
RuntimeDirectory=superplane-runner
RuntimeDirectoryMode=0700
ExecStart=/usr/local/bin/superplane-runner --registration-token-file /run/superplane-runner/registration-token
Restart=no
ExecStopPost=+/bin/sh -c 'sleep 5; /usr/sbin/poweroff'

[Install]
WantedBy=multi-user.target
UNITEOF

systemctl daemon-reload
systemctl enable superplane-runner.service
# Type=simple reports started before the runner reads its token file.
systemctl start superplane-runner.service
trap - EXIT
