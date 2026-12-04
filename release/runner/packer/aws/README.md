# AWS runner AMIs

This Packer template builds Ubuntu 24.04 AMIs for amd64 or arm64. The AMIs
contain the static tools that runner tasks use. They do not contain a runner
binary or registration credentials.

Fleet Manager selects the AMI for each fleet. Instance userdata downloads the
configured runner release, verifies its checksum, and runs the release
`install.sh`. The AMIs include the Amazon CloudWatch Agent, but Fleet Manager
supplies its region and log-group configuration at instance launch. They also
include the enabled Amazon SSM Agent for administrator access through Session
Manager. Fleet Manager must launch the instance with an SSM-capable IAM
instance profile; the agent cannot register without one. With that profile,
no SSH key is required.

The build verifies that `journalctl` is available and that the installed
CloudWatch Agent supports native `journald` collection.

## Investigate runner stops

Set `aws.cloudWatch.logGroupName` in the Fleet Manager configuration. The
instance profile must permit writes to that group's streams. Keep the group
outside the VM lifecycle and set retention before rollout.

The existing CloudWatch Agent sends these sources to the configured group:

| Source | Stream |
| --- | --- |
| `/var/log/superplane-runner.log` | `<instance-id>` |
| System journal, including services and kernel messages | `<instance-id>/system` |
| `/var/log/cloud-init.log` | `<instance-id>/cloud-init` |
| `/var/log/cloud-init-output.log` | `<instance-id>/cloud-init-output` |

Journal collection includes `info` and higher priorities from all services.
The agent keeps its journal cursor across restarts. Journal collection does
not replay historical entries before its initial start. Cloud-init files
provide additional startup context. File entries keep their original text;
CloudWatch uses collection time for their event timestamps. The agent uses
a one-second flush interval.

Find the EC2 instance ID in the runner's tags or Fleet Manager creation log.
Then retrieve all its streams:

```bash
aws logs tail "$GROUP" \
  --region "$REGION" \
  --log-stream-name-prefix "$INSTANCE_ID" \
  --since 24h
```

Search around the stop time for service failures, shutdown events, kernel
errors, and cloud-init failures. Compare these with the runner's
`runner received shutdown signal` message. System logs provide context, but
do not guarantee identification of the process that sent SIGTERM. Kernel
out-of-memory kills use SIGKILL and require a separate interpretation.

If logs are missing while the VM still runs, inspect the agent:

```bash
sudo systemctl status amazon-cloudwatch-agent
sudo tail -n 100 /opt/aws/amazon-cloudwatch-agent/logs/amazon-cloudwatch-agent.log
```

### Validate and roll out

1. Build both architectures from this revision. The Packer capability check rejects agents without journal support.
2. Select the compatible AMIs in a disposable fleet before deploying the new Fleet Manager.
3. Deploy the new Fleet Manager with the existing log group and instance profile.
4. Send a unique message with `logger -t superplane-check 'CloudWatch system log check'`.
5. Confirm the message, service events, and cloud-init logs in the instance's CloudWatch streams.
6. Repeat after reboot. Test SIGTERM only on a disposable runner.
7. After VM deletion, confirm that the exported records remain in CloudWatch.
8. Select compatible AMIs for every production AWS fleet before upgrading its Fleet Manager.

The template change invalidates Launchpad's existing AWS image hash. It does
not require a Launchpad hash change. This rollout requires new AMIs and a
Fleet Manager release. It does not require a new runner binary, application
release, environment variables, or Secret keys. Existing VMs keep their
startup configuration; only new VMs receive the expanded collection settings.

Export is best effort. Abrupt deletion or an export outage can lose the final
messages. This change does not configure automatic alerts. Complete cloud
validation before production rollout.

## Build

Install Packer 1.16.1 or later and export AWS credentials that can create an
EC2-backed AMI. Initialize the required Packer plugins:

```bash
packer init release/runner/packer/aws/runner.pkr.hcl
```

Then build one AMI by passing its architecture and build instance type:

```bash
packer build \
  -var architecture=amd64 \
  -var instance_type=t3.medium \
  release/runner/packer/aws/runner.pkr.hcl

packer build \
  -var architecture=arm64 \
  -var instance_type=t4g.medium \
  release/runner/packer/aws/runner.pkr.hcl
```

Each command builds one architecture. It writes the AMI ID to
`release/runner/packer/aws/manifest.json`. AMI IDs are specific to the selected
AWS region. Copy or consume the manifest before the next build replaces it.

To build in a specific public subnet, pass both `vpc_id` and `subnet_id`. Packer
gives the temporary build instance a public address so it can provision over
SSH, then deletes that instance, key pair, and security group. Leave both
values empty to use the account default VPC.

```bash
packer build \
  -var architecture=amd64 \
  -var instance_type=t3.medium \
  -var vpc_id=vpc-00000000000000000 \
  -var subnet_id=subnet-00000000000000000 \
  -var source_revision="$(git rev-parse HEAD)" \
  release/runner/packer/aws/runner.pkr.hcl
```

You can also override optional Packer variables. For example:

```bash
packer build \
  -var architecture=amd64 \
  -var instance_type=t3.medium \
  -var aws_region=us-west-2 \
  -var ami_name_prefix=superplane-runner \
  release/runner/packer/aws/runner.pkr.hcl
```
