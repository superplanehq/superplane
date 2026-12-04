#!/usr/bin/env bash
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

cd "$(dirname "${BASH_SOURCE[0]}")"
apt-get update -qy
apt-get install -qy --no-install-recommends auditd python3 jq

install -d -m 0700 /var/log/superplane-audit /var/lib/superplane-audit
install -m 0600 /dev/null /var/log/superplane-audit/signals.jsonl
install -m 0600 /dev/null /var/log/superplane-audit/identity.jsonl
install -d -m 0755 /usr/local/lib/superplane-audit /etc/systemd/system/superplane-runner.service.d
install -m 0644 capture.py identity.py /usr/local/lib/superplane-audit/
install -m 0755 configure.sh /usr/local/sbin/configure-superplane-runner-audit
install -m 0755 smoke.sh /usr/local/sbin/check-superplane-runner-audit
install -m 0644 runner.conf /etc/systemd/system/superplane-runner.service.d/10-audit.conf
install -m 0644 superplane-runner-identity@.service /etc/systemd/system/

case "$(dpkg --print-architecture)" in
  amd64) compat_arch=b32 ;;
  arm64) compat_arch=arm ;;
  *) exit 1 ;;
esac

for arch in b64 "$compat_arch"; do
  printf '%s\n' \
    "-a always,exit -F arch=$arch -S kill,tkill,rt_sigqueueinfo,pidfd_send_signal -F a1!=0 -F success=1 -k sp_signal_a1" \
    "-a always,exit -F arch=$arch -S tgkill,rt_tgsigqueueinfo -F a2!=0 -F success=1 -k sp_signal_a2"
done > /etc/audit/rules.d/40-superplane-signal.rules
chmod 0600 /etc/audit/rules.d/40-superplane-signal.rules

# PID 1 and services that predate auditd also need syscall audit contexts.
install -d -m 0755 /etc/default/grub.d
# GRUB expands this variable when it reads the file.
# shellcheck disable=SC2016
printf '%s\n' 'GRUB_CMDLINE_LINUX="$GRUB_CMDLINE_LINUX audit=1"' > /etc/default/grub.d/90-superplane-audit.cfg
update-grub

sed -i -E \
  -e 's/^max_log_file[[:space:]]*=.*/max_log_file = 8/' \
  -e 's/^num_logs[[:space:]]*=.*/num_logs = 4/' \
  -e 's/^max_log_file_action[[:space:]]*=.*/max_log_file_action = ROTATE/' \
  /etc/audit/auditd.conf
systemctl enable auditd.service
systemctl restart auditd.service
augenrules --load
# Start the outbound spool on the next boot, not on the Packer build VM.
install -m 0644 signal-plugin.conf /etc/audit/plugins.d/superplane-signal.conf

case "${1:?cloud provider is required}" in
  aws) ;;
  azure)
    install -m 0644 azure_export.py /usr/local/lib/superplane-audit/
    install -m 0644 azure-export.service /etc/systemd/system/superplane-azure-audit.service
    ;;
  gcp)
    curl --fail --silent --show-error --location \
      https://dl.google.com/cloudagents/add-google-cloud-ops-agent-repo.sh \
      --output /tmp/add-google-cloud-ops-agent-repo.sh
    bash /tmp/add-google-cloud-ops-agent-repo.sh --also-install
    rm /tmp/add-google-cloud-ops-agent-repo.sh
    systemctl disable --now google-cloud-ops-agent.service
    install -m 0644 gcp-ops-agent.yaml /usr/local/lib/superplane-audit/
    ;;
  *) exit 1 ;;
esac

apt-get clean
rm -rf /var/lib/apt/lists/*
