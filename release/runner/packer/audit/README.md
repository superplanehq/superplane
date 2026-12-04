# Runner signal audit

Runner images for AWS, Azure, and Google Cloud use Linux Audit on Ubuntu 24.04.
Audit starts before the runner. The rules load again after reboot. The runner's
start hook invokes a root-owned identity service as soon as systemd starts the executable.
The runner does not send audit evidence. Its five-second poweroff hook is unchanged.

## Prepare the destinations

Keep destinations outside the VM resource lifecycle. Set an explicit retention
period for each destination before enabling export. Use your incident retention policy.

### AWS: CloudWatch Logs

- Create a log group in `aws.region`. Set the group's retention policy.
- Set `aws.cloudWatch.logGroupName` to that group.
- Give `aws.iamInstanceProfile` the CloudWatch Logs permissions listed in the [Fleet Manager README](../../../../pkg/fleets/README.md).
- Allow the VM to reach CloudWatch Logs over HTTPS. Allow access to EC2 IMDSv2.

The CloudWatch Agent keeps runner output in `<instance-id>`. It sends signals to
`<instance-id>/audit` and runner identity to `<instance-id>/identity`. All streams use
the group's retention. The agent uses a one-second flush interval.

```bash
aws logs filter-log-events --region "$REGION" --log-group-name "$GROUP" \
  --log-stream-names "$INSTANCE_ID/audit" "$INSTANCE_ID/identity"
```

### Azure: Log Analytics

Use the [Logs Ingestion API](https://learn.microsoft.com/azure/azure-monitor/logs/logs-ingestion-api-overview).
The VM sends short batches and attempts a final drain on normal shutdown. This
avoids depending on the Azure Monitor Agent file polling and upload schedule.
Direct ingestion uses a data collection rule (DCR), but needs no per-VM extension or association.

1. Create a retained Log Analytics workspace and an Analytics table named `RunnerAudit_CL`.
2. Give the table `TimeGenerated` (`datetime`) and `RawData` (`string`) columns. Set table retention.
3. Create a DCR with `kind: Direct` in the same region. Declare `Custom-RunnerAudit` with the same columns.
4. Route that stream to the workspace with `transformKql: source` and `outputStream: Custom-RunnerAudit_CL`.
5. Grant **Monitoring Metrics Publisher** on the DCR to the principal of the VM's `azure.identityId`.
6. Allow the VM to reach IMDS over HTTP and the DCR ingestion endpoint over HTTPS.
7. Set `azure.auditLogsIngestionUrl` to the URL below, without the query string.

```text
https://<host>.ingest.monitor.azure.com/dataCollectionRules/<dcr-immutable-id>/streams/Custom-RunnerAudit
```

The workspace and DCR must survive VM deletion. Inspect `superplane-azure-audit.service`
for ingest errors. A lost acknowledgement can cause duplicate records.

```bash
az monitor log-analytics query --workspace "$WORKSPACE_ID" --analytics-query "
RunnerAudit_CL
| extend Audit = parse_json(RawData)
| where tostring(Audit.cloud_instance.vm_id) == '$VM_ID' or tostring(Audit.boot_id) == '$BOOT_ID'
| project TimeGenerated, Audit
| order by TimeGenerated asc"
```

First query by VM ID to find the boot ID. Then use the boot ID to find signal records.

### Google Cloud: Cloud Logging

- Set `gcp.auditLogs: true` and `gcp.serviceAccountEmail` to the VM service account.
- Give that account `roles/logging.logWriter` in `gcp.projectId`. Fleet Manager attaches it with `cloud-platform` scope.
- Give Fleet Manager permission to act as the VM service account (`iam.serviceAccounts.actAs`).
- Enable Cloud Logging. Allow VM access to Google APIs through Private Google Access or Cloud NAT.
- Check that a sink routes `superplane_runner_audit` to a retained log bucket. Set that bucket's retention.

The image includes the Google Cloud Ops Agent. Its logging pipeline reads the
signal and identity files. It uses the `gce_instance` resource and the numeric VM ID.
Ubuntu Noble Ops Agent packages are available for amd64 and arm64. Verify
installation and export on each image before rollout.

```bash
gcloud logging read \
  "log_id(\"superplane_runner_audit\") AND resource.type=\"gce_instance\" AND resource.labels.instance_id=\"$INSTANCE_ID\"" \
  --project "$PROJECT_ID" --format json
```

## Interpret a record

Match the `runner_identity` record to the fleet, runner, cloud instance, and boot ID.
Use the runner's PID, process group, and start ticks to match the
correct start on that boot. If the VM boots again, use the new boot ID and identity record.

Each `signal` entry includes the signal number and Linux Audit timestamp and serial (`audit_id`).
Its `SYSCALL` record includes the sender PID, parent PID, UID, executable, result, and raw arguments.
Linux Audit puts resolved recipients in `OBJ_PID` records. Check `target_pids` for the runner's TGID.
Use the shared audit ID to match raw records. Export omits `PROCTITLE` and unrelated audit events.

- `kill`, `tkill`, `tgkill`, `rt_sigqueueinfo`, `rt_tgsigqueueinfo`, and `pidfd_send_signal` are covered.
- Rules capture successful sends with nonzero signals, including sends from root and 32-bit compatibility calls where supported.
- For `kill`, interpret the low 32 bits of `a0` as signed. A negative value below `-1` selects a process group.
- For `pidfd_send_signal`, `a0` is a descriptor. Use `OBJ_PID`, not `a0`, to identify the target.
- A successful group send only proves that at least one send succeeded. Audit can list recipients before individual permission checks.
- If `OBJ_PID` is missing, an unambiguous direct PID may help. Do not infer pidfd, broadcast, or caller-group recipients from raw arguments alone.
- Kernel-generated signals, OOM kills, and other paths outside these syscalls have no sender record here.

Use `sudo auditctl -s` to check lost records. Inspect `journalctl -u auditd`
and `journalctl -t superplane-audit` for host diagnostics. The local signal log
and raw audit log rotate. Abrupt deletion, an export outage, or overload can
lose the final event. A task with root-equivalent access can alter evidence.

## Check capture and find SIGTERM

Run the installed check on a disposable runner VM:

```bash
sudo check-superplane-runner-audit
```

The check sends SIGTERM to temporary processes. It verifies the sender and target
in the captured records. It does not stop the runner. Exit code `0` means capture
passed. A nonzero exit code means the check failed. This check does not verify cloud delivery.

To find SIGTERM records addressed to the latest runner PID on its boot, run:

```bash
sudo jq -c --slurpfile identities /var/log/superplane-audit/identity.jsonl '
  $identities[-1] as $runner
  | select(.signal == 15 and .boot_id == $runner.boot_id
      and (.target_pids | index($runner.tgid)) != null)
  | {audit_id, signal, target_pids, records}
' /var/log/superplane-audit/signals.jsonl
```

The `records` field contains the sender PID, UID, and executable. Inspect rotated
files for older events. An empty result does not prove that no signal occurred.
SIGTERM can be part of a normal shutdown. Check the sender and task state before
classifying it as an error.

If capture fails, run:

```bash
sudo auditctl -s
sudo journalctl -u auditd -t superplane-audit --since '15 minutes ago'
```

Check for lost records and plugin errors. For export failures, inspect the provider service:

```bash
# AWS
sudo journalctl -u amazon-cloudwatch-agent --since '15 minutes ago'
# Azure
sudo journalctl -u superplane-azure-audit --since '15 minutes ago'
# Google Cloud
sudo journalctl -u google-cloud-ops-agent-fluent-bit --since '15 minutes ago'
```

Use the destination queries above after VM deletion. Local capture alone does
not confirm that the destination retained the final signal.

## Validate and roll out

1. Prepare destination retention, VM permissions, network access, and the Azure DCR.
2. If Launchpad builds the images, update its `scripts/runner-image-hash` to include the shared `release/runner/packer/audit` files.
3. Build both architectures with the [AWS](../aws/README.md), [Azure](../azure/README.md), and [Google Cloud](../gce/README.md) templates.
4. Deploy the compatible Fleet Manager and standalone chart. Set the provider fields in the Fleet Manager configuration.
5. Select the images on a disposable fleet before changing production image settings.

Launchpad uses the hash to reuse published images. If the hash omits audit files,
an audit fix can reuse an image with the old scripts. Apply the hash change
before the image build.

Run `sudo check-superplane-runner-audit` on a disposable VM. Repeat after reboot.
Run it on amd64 and arm64. It verifies a task-user group send and a root systemd service pidfd send.

For each cloud, also test the installed runner service. Use a fresh disposable runner
for each terminating send. Record the VM ID and wait for the identity record. From
a task, send `SIGTERM` to the runner's PID. On another runner, send `SIGTERM`
from a root systemd unit. Exercise a group send to the runner's recorded PGID
from a different process group. Record the sender and expected target for each test.

Let each VM power off through the installed service. Delete it and retrieve the final
signal and identity from the destination. Compare sender, signal, result, boot ID,
target, and instance. Repeat with normal Fleet Manager cleanup to check for a deletion race.
In AWS, the instance terminates automatically after guest poweroff.
Do not publish the images for production until these checks pass for each provider.

The local Docker Fleet Manager does not use these settings. The SuperPlane API
and workers do not need exporter credentials. For a hosted deployment, apply
the destination resources and runner VM permissions through the deployment
repository. Then update the hosted Fleet Manager values and image references.
