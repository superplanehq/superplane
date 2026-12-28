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

EC2 task isolation requires `bubblewrap` and `setpriv` from `util-linux`.
Use an AMI from this template revision for the isolated runner release.
See the [rollout handoff](../../../../pkg/fleets/ec2-task-egress-handoff.md).

Codex pull request reviews use a separate Bubblewrap executable with Ubuntu's
restricted AppArmor profile. The image build checks that an isolated review can
read its checkout and that the sandbox blocks writes and reads outside it.
Build both AMI architectures, then update the fleet AMI IDs in Launchpad and
verify a review on a new runner.

## System logs

Set `aws.cloudWatch.logGroupName` and allow the VM instance profile to write
logs. Keep the group outside the VM lifecycle and configure its retention.
The CloudWatch Agent collects runner output, the system journal, and both
cloud-init logs. System and cloud-init streams use the instance ID with
`/system`, `/cloud-init`, and `/cloud-init-output` suffixes.

Build and select new AMIs before upgrading Fleet Manager. The build checks
native journal support. No runner binary release or new secrets are required.

```bash
aws logs tail "$GROUP" --region "$REGION" \
  --log-stream-name-prefix "$INSTANCE_ID" --since 24h
```

If export fails, check
`/opt/aws/amazon-cloudwatch-agent/logs/amazon-cloudwatch-agent.log`.
Verify collection, reboot, and retained logs after deletion on a disposable VM.
Logs can miss final events and do not guarantee SIGTERM sender attribution.
Automatic alerts are not configured.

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
