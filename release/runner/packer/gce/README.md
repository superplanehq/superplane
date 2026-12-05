# GCE runner images

This Packer template builds Ubuntu 24.04 Compute Engine images for amd64 or
arm64. The images contain the same task tools as the AWS runner AMIs. They do
not contain a runner binary or registration credentials. They do not contain
the AWS CLI, the CloudWatch Agent, or the SSM Agent.

Fleet Manager selects the image for each fleet. It sends the bootstrap script
as `user-data` metadata. cloud-init runs the script once at first boot. The
script downloads the configured runner release, verifies its checksum, and
runs the release `install.sh`.

`scripts/install.sh` installs the task tools for this image. It does
not install the AWS CLI, the CloudWatch Agent, or the SSM Agent. The
media tools script stays in `../aws/scripts` because it is not specific
to one cloud. Keep the tool version defaults the same as
`../aws/runner.pkr.hcl`.

## Cloud Logging

The image includes the Google Cloud Ops Agent. It remains disabled until a
fleet sets `gcp.cloudLogging: true`. Set `gcp.serviceAccountEmail` to the VM
service account and grant it `roles/logging.logWriter` and
`roles/monitoring.metricWriter` in the destination project. The native agent
exports its own health metrics even when host metrics are disabled. Enable
the Logging and Monitoring APIs. Fleet Manager must have
`iam.serviceAccounts.actAs` for that account. VMs need access to the metadata
server and Google Logging and Monitoring APIs through
Private Google Access or Cloud NAT. Keep the log bucket outside the VM
lifecycle and configure its retention before activation.

The native agent collects the system journal, runner output, and both
cloud-init files. Log IDs are `system`, `runner`, `cloud_init`, and
`cloud_init_output`. The system pipeline excludes debug entries. Default
system-file collection and host metrics are disabled to avoid duplicate logs
and unnecessary host metrics. Bootstrap starts the agent before the
runner download and redirects runner output to its collected file.

```yaml
gcp:
  cloudLogging: true
  serviceAccountEmail: runner@PROJECT_ID.iam.gserviceaccount.com
```

Query a VM's retained logs with its numeric instance ID:

```bash
gcloud logging read \
  "resource.type=\"gce_instance\" AND resource.labels.instance_id=\"$INSTANCE_ID\" AND (log_id(\"system\") OR log_id(\"runner\") OR log_id(\"cloud_init\") OR log_id(\"cloud_init_output\"))" \
  --project "$PROJECT_ID" --freshness=24h --format=json
```

Build compatible images before enabling the setting. The agent configuration
is part of the Packer template, which Launchpad already includes in its image
hash. No additional hash inputs or agent download at task time are required.

On a disposable VM, send a unique `logger` message and confirm all four log
sources in Cloud Logging. Repeat after reboot. Test a controlled SIGTERM and
retrieve exported records after VM deletion before a production rollout.
Inspect `journalctl -u 'google-cloud-ops-agent*'` if export fails.
An export setup failure does not prevent runner installation. Abrupt VM
deletion can still lose final records. System logs do not guarantee signal
sender attribution, and this change does not configure automatic alerts.

## Build

Install Packer 1.16.1 or later. Authenticate with an account that can create
instances and images in the build project:

```bash
gcloud auth application-default login
gcloud services enable compute.googleapis.com --project=my-gcp-project
packer init release/runner/packer/gce/runner.pkr.hcl
```

Build one image per architecture. Each build adds a new image to the
`superplane-runner-amd64` or `superplane-runner-arm64` family:

```bash
packer build \
  -var project_id=my-gcp-project \
  -var architecture=amd64 \
  -var machine_type=e2-standard-4 \
  release/runner/packer/gce/runner.pkr.hcl

packer build \
  -var project_id=my-gcp-project \
  -var zone=us-central1-a \
  -var architecture=arm64 \
  -var machine_type=t2a-standard-4 \
  release/runner/packer/gce/runner.pkr.hcl
```

T2A Arm machines are available only in some zones. Set `zone` to a zone that
has the Arm machine type that you select.

The build writes the image name to `release/runner/packer/gce/manifest.json`.
Point a fleet at the family to use the newest image:

```text
projects/my-gcp-project/global/images/family/superplane-runner-amd64
```

Point a fleet at one image name to pin a build.

## Network access

By default, the build instance gets an external IP address in the `default`
network, and Packer connects over SSH. The network must allow inbound TCP 22.

Set `use_iap=true` to give the build instance no external IP address. Packer
then connects through Identity-Aware Proxy. Allow inbound TCP 22 from
`35.235.240.0/20` and give the subnetwork Cloud NAT so the build can download
packages:

```bash
packer build \
  -var project_id=my-gcp-project \
  -var architecture=amd64 \
  -var machine_type=e2-standard-4 \
  -var use_iap=true \
  -var subnetwork=superplane-runners \
  release/runner/packer/gce/runner.pkr.hcl
```
