#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo 'Usage: sudo ./install.sh [--config fleet-manager.yaml] [--token-file PATH] [--docker]'
  echo 'Supply --config on first install. Upgrades reuse the installed configuration and token.'
  echo 'Use --docker to give the service access to the local Docker socket.'
}

fail() { echo "Error: $*" >&2; exit 1; }

config=
token_file=
docker=false
while (($#)); do
  case "$1" in
    --config|--token-file)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || fail "$1 requires a file path"
      if [[ $1 == --config ]]; then config=$2; else token_file=$2; fi
      shift 2 ;;
    --docker) docker=true; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; fail "unknown argument: $1" ;;
  esac
done

[[ $(uname -s) == Linux && $EUID == 0 ]] || fail 'run this installer as root on Linux'
command -v systemctl >/dev/null || fail 'systemd is required'
if "$docker"; then
  command -v docker >/dev/null || fail 'install the Docker CLI before using --docker'
  getent group docker >/dev/null || fail 'create the Docker socket group before using --docker'
fi
bundle=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
"$bundle/fleet-manager" --version >/dev/null || fail 'use the release archive for this host architecture'

config_dir=/etc/superplane
unit_dir=/etc/systemd/system
bin_dir=/usr/local/bin
unit=fleet-manager.service
umask 022
mkdir -p "$config_dir" "$bin_dir"
exec 9>"$config_dir/.fleet-manager-install.lock"
flock -x 9

config=${config:-$config_dir/fleet-manager.yaml}
[[ -s $config && -f $config ]] || fail 'supply an existing configuration with --config'

umask 077
stage=$(mktemp -d "$config_dir/.fleet-manager.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT
install -m 0600 "$config" "$stage/fleet-manager.yaml"
env_file=$config_dir/fleet-manager.env
if [[ -n $token_file || ! -s $env_file ]]; then
  if [[ -n $token_file ]]; then
    [[ -f $token_file && -r $token_file ]] || fail 'cannot read the token file'
    mapfile -t lines < "$token_file"
    [[ ${#lines[@]} == 1 ]] || fail 'the token file must contain one line'
    token=${lines[0]}
  else
    IFS= read -rsp 'SuperPlane administrator token: ' token </dev/tty ||
      fail 'use --token-file for unattended installation'
    printf '\n' >/dev/tty
  fi
  [[ -n $token && $token != *$'\r'* ]] || fail 'the token must contain a nonempty single line'
  token=${token//\\/\\\\}
  token=${token//\"/\\\"}
  # Preserve other provider credentials when replacing the administrator token.
  if [[ -f $env_file ]]; then
    sed '/^FLEET_MANAGER_API_TOKEN=/d' "$env_file" > "$stage/fleet-manager.env"
  fi
  printf '\nFLEET_MANAGER_API_TOKEN="%s"\n' "$token" >> "$stage/fleet-manager.env"
fi

cat > "$stage/$unit" <<'UNIT'
[Unit]
Description=SuperPlane Fleet Manager
Wants=network-online.target
After=network-online.target

[Service]
DynamicUser=yes
LoadCredential=fleet-manager.yaml:/etc/superplane/fleet-manager.yaml
Environment=FLEET_MANAGER_CONFIG_FILE=%d/fleet-manager.yaml
EnvironmentFile=/etc/superplane/fleet-manager.env
ExecStart=/usr/local/bin/fleet-manager
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT

# Replace each file by rename. An active process can finish using the old binary.
install -m 0755 "$bundle/fleet-manager" "$bin_dir/.fleet-manager.new"
mv -f "$bin_dir/.fleet-manager.new" "$bin_dir/fleet-manager"
mv -f "$stage/fleet-manager.yaml" "$config_dir/fleet-manager.yaml"
if [[ -f $stage/fleet-manager.env ]]; then mv -f "$stage/fleet-manager.env" "$env_file"; fi
chmod 0600 "$env_file"
install -m 0644 "$stage/$unit" "$unit_dir/.$unit.new"
mv -f "$unit_dir/.$unit.new" "$unit_dir/$unit"
if "$docker"; then
  install -d -m 0755 "$unit_dir/$unit.d"
  printf '[Service]\nSupplementaryGroups=docker\n' > "$stage/docker.conf"
  install -m 0644 "$stage/docker.conf" "$unit_dir/$unit.d/docker.conf"
fi

systemctl daemon-reload
systemctl enable "$unit"
systemctl restart "$unit"
systemctl is-active --quiet "$unit"
