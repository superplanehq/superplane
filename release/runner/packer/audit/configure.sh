#!/usr/bin/env bash
set -euo pipefail
umask 077

provider=$1 runner=$2 fleet=$3
install -d -m 0755 /etc/systemd/system/superplane-runner.service.d

metadata() {
  curl --noproxy '*' --fail --silent --show-error --max-time 2 "$@"
}

cloud_instance=
case "$provider" in
  aws)
    if token=$(metadata -X PUT -H 'X-aws-ec2-metadata-token-ttl-seconds: 60' \
      http://169.254.169.254/latest/api/token); then
      cloud_instance=$(metadata -H "X-aws-ec2-metadata-token: $token" \
        http://169.254.169.254/latest/meta-data/instance-id) || true
    fi
    ;;
  azure)
    cloud_instance=$(metadata -H 'Metadata: true' \
      'http://169.254.169.254/metadata/instance/compute?api-version=2021-02-01' |
      jq -c '{resource_id: .resourceId, vm_id: .vmId}') || true
    ;;
  gcp)
    cloud_instance=$(metadata -H 'Metadata-Flavor: Google' \
      http://169.254.169.254/computeMetadata/v1/instance/id) || true
    ;;
  *) exit 1 ;;
esac

if [ -z "$cloud_instance" ]; then
  logger -p daemon.warning -t superplane-audit 'Could not read cloud instance identity'
fi

jq -cn --arg provider "$provider" --arg runner "$runner" --arg fleet "$fleet" \
  --arg instance "$cloud_instance" \
  '{provider: $provider, runner_id: $runner, fleet_id: $fleet,
    cloud_instance: (try ($instance | fromjson | select(type == "object")) catch null) // $instance}' \
  > /etc/superplane-runner-audit.json

order_exporter() {
  printf '[Unit]\nWants=%s\nAfter=%s\n' "$1" "$1" \
    > /etc/systemd/system/superplane-runner.service.d/15-audit-export.conf
}

case "$provider" in
  aws)
    # AWS bootstrap starts the configured agent separately.
    printf '[Unit]\nAfter=amazon-cloudwatch-agent.service\n' \
      > /etc/systemd/system/superplane-runner.service.d/15-audit-export.conf
    ;;
  azure)
    if [ -n "$4" ]; then
      jq -cn --arg url "$4" --arg identity "$5" '{url: $url, identity: $identity}' \
        > /etc/superplane-azure-audit.json
      order_exporter superplane-azure-audit.service
      systemctl daemon-reload
      systemctl start superplane-azure-audit.service
    fi
    ;;
  gcp)
    if [ "$4" = true ]; then
      install -m 0644 /usr/local/lib/superplane-audit/gcp-ops-agent.yaml /etc/google-cloud-ops-agent/config.yaml
      order_exporter google-cloud-ops-agent-fluent-bit.service
      systemctl daemon-reload
      systemctl enable --now google-cloud-ops-agent.service
    fi
    ;;
esac
