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
RUNNER_EC2_TASK_POLICY="${RUNNER_EC2_TASK_POLICY:-}"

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
  RUNNER_TAGS_FROM_EC2_METADATA="$(RUNNER_TAGS_FROM_EC2_METADATA="${RUNNER_TAGS_FROM_EC2_METADATA}" "${RUNNER_BINARY}" ec2-metadata-enabled)" ||
    fail "could not read the EC2 metadata setting"
  case "${RUNNER_TAGS_FROM_EC2_METADATA}" in
    true | false) ;;
    *) fail "invalid EC2 metadata setting from the runner" ;;
  esac
fi
if [ -n "${RUNNER_TAGS_FROM_GCP_METADATA}" ]; then
  validate_environment_value "RUNNER_TAGS_FROM_GCP_METADATA" "${RUNNER_TAGS_FROM_GCP_METADATA}"
fi
service_user=ubuntu
if [ "${RUNNER_TAGS_FROM_EC2_METADATA}" = true ]; then
  validate_environment_value "RUNNER_EC2_TASK_POLICY" "${RUNNER_EC2_TASK_POLICY}"
  [ -x /usr/bin/bwrap ] && [ -x /usr/bin/setpriv ] || fail "EC2 runners require bubblewrap and util-linux"
  service_user=root
fi
working_directory=/home/ubuntu
ec2_unit_dependencies=
ec2_unit_restrictions=
if [ "$service_user" = root ]; then
  working_directory=/var/lib/superplane-runner
  ec2_unit_dependencies='After=docker.service'
  ec2_unit_restrictions='Delegate=memory
DelegateSubgroup=supervisor
OOMPolicy=continue
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK'
fi

# Azure gallery images do not include the Ubuntu cloud user. The service
# runs as that user, so create it before systemd starts the unit.
if [ "$service_user" = ubuntu ] && ! id ubuntu >/dev/null 2>&1; then
  useradd --create-home --shell /bin/bash ubuntu
fi
if [ "$service_user" = ubuntu ] && getent group docker >/dev/null 2>&1; then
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
  printf '\nRUNNER_EC2_TASK_POLICY='
  quote_environment_value "${RUNNER_EC2_TASK_POLICY}"
  printf '\n'
} > /etc/default/superplane-runner
chmod 0600 /etc/default/superplane-runner

install -d -m 0700 -o "$service_user" -g "$service_user" /run/superplane-runner
token_file=$(mktemp /run/superplane-runner-registration.XXXXXX)
trap 'rm -f -- "$token_file" /run/superplane-runner/registration-token' EXIT
printf '%s' "${registration_token}" > "${token_file}"
unset registration_token
chown "$service_user:$service_user" "${token_file}"
mv -fT -- "${token_file}" /run/superplane-runner/registration-token

cat > /etc/systemd/system/superplane-runner.service <<UNITEOF
[Unit]
Description=SuperPlane Runner
After=network-online.target
Wants=network-online.target
$ec2_unit_dependencies

[Service]
Type=simple
User=$service_user
Group=$service_user
EnvironmentFile=/etc/default/superplane-runner
WorkingDirectory=$working_directory
$ec2_unit_restrictions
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
