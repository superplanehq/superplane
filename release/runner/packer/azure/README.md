# Azure runner images

This Packer template builds Ubuntu 24.04 images for amd64 or arm64. It
publishes each image to an Azure Compute Gallery. The images contain the
static tools that runner tasks use. They do not contain a runner binary
or registration credentials.

Fleet Manager selects the gallery image for each fleet. VM custom data
downloads the configured runner release, verifies its checksum, and runs the
release `install.sh`.

The normal Azure installation uses published runner images from the community
gallery. It does not run Packer. The
[Azure Terraform installer](https://github.com/superplanehq/terraform/tree/v0.1.0/azure)
also creates an empty private gallery in the installation's subscription,
although the normal install does not use it.

For a custom image, apply the installer, build the image with Packer in that
private gallery, set `runner_image_amd64` or `runner_image_arm64` to the new
image version ID in `terraform.tfvars`, and apply Terraform again. The second
apply updates the Helm-provided fleet setup defaults. If Fleet Manager is
already installed, update its fleet image configuration separately.

## Trusted Launch

`trusted_launch` defaults to true. Both templates use this variable. The
build VM then uses Trusted Launch.
Use true for a private gallery whose image definition is `TrustedLaunch`.
The Azure Terraform installer creates that private gallery. Keep the default
when publishing a custom image there.

Set `trusted_launch` to false for a community gallery or a direct shared
gallery. The image definition must be `TrustedLaunchSupported`. Azure
rejects a community or direct shared image that contains Trusted Launch
VM Guest State. With false, the template sets `security_type` to null and
turns off secure boot and vTPM. Plugin azure-arm 2.3.3 then omits
`securityProfile`. The Gen2 source image builds a Standard Gen2 VM.
Virtual machines created from that image can still use Trusted Launch.

## System logs

Set `azure.dataCollectionRuleId` to install Azure Monitor Agent with the
existing `azure.identityId`. Without this setting, collection remains off.
Identity changes apply to new VMs. Drain existing runners before changing
`azure.identityId`, then restart Fleet Manager.
Prepare a retained Log Analytics workspace and a Linux DCR in the same region.
Create `RunnerLogs_CL` with `TimeGenerated` (datetime) and `RawData`,
`FilePath`, and `Computer` (string). Adapt [runner-logs.dcr.json](runner-logs.dcr.json)
with your region and workspace ID. It collects syslog, runner output, and
cloud-init logs. The rule matches cloud-init timestamps; undated output uses
[newline fallback](https://learn.microsoft.com/en-us/azure/azure-monitor/vm/data-collection-log-text#time-formats).
Runner output stays in the journal and reaches `Syslog`
through rsyslog. Standard journal and syslog rotation applies.

Grant Fleet Manager VM extension read/write, DCR association read/write,
and DCR read permissions. Use the VM identity per [AMA requirements](https://learn.microsoft.com/en-us/azure/azure-monitor/agents/azure-monitor-agent-requirements).
Monitoring Metrics Publisher is documented for the [Logs Ingestion API](https://learn.microsoft.com/en-us/azure/azure-monitor/logs/logs-ingestion-api-overview), which this agent does not call.
Allow VM access to IMDS, Azure Monitor endpoints, and extension downloads. Build new images, upgrade Fleet Manager and its
chart, then enable the setting. No runner binary release is required.

Query the workspace with the VM resource ID:

```kusto
union Syslog, RunnerLogs_CL
| where TimeGenerated > ago(24h) and _ResourceId =~ "VM_RESOURCE_ID"
| order by TimeGenerated asc
```

If export fails, check Fleet Manager logs, extension status, and
`/var/opt/microsoft/azuremonitoragent/log/mdsd.err`.
Setup runs in the background. Fleet checks inspect pending extensions and
retry terminal failures without resubmitting an active installation.
Failures back off from one to 15 minutes. Pending installs are polled once
per minute; successful DCR associations are not rewritten.
VM deletion cancels setup and clears its cached state. Restart Fleet Manager
after removing a fleet from its startup configuration.
Verify reboot and retained logs after deletion on a disposable VM.
Agent startup can miss early events; final events and SIGTERM attribution
are not guaranteed. Automatic alerts are not configured.

## Build

Install Packer 1.16.1 or later. Authenticate with Azure CLI. Initialize the
required Packer plugins:

```bash
az login
packer init release/runner/packer/azure/runner.pkr.hcl
```

Copy `runner.pkrvars.hcl.example` and set the gallery names from
`terraform output`. Then build one architecture:

```bash
packer build \
  -var-file=release/runner/packer/azure/runner.pkrvars.hcl \
  -var architecture=amd64 \
  -var vm_size=Standard_D2ds_v4 \
  -var image_name=superplane-runner-amd64 \
  -var image_version=1.0.0 \
  release/runner/packer/azure/runner.pkr.hcl

packer build \
  -var-file=release/runner/packer/azure/runner.pkrvars.hcl \
  -var architecture=arm64 \
  -var vm_size=Standard_D2pds_v5 \
  -var image_name=superplane-runner-arm64 \
  -var image_version=1.0.0 \
  release/runner/packer/azure/runner.pkr.hcl
```

Each command builds one architecture. Use a new `image_version` for every
build. The image definition must already exist in the gallery. The AKS
Terraform stack creates `superplane-runner-amd64` and
`superplane-runner-arm64` with `TrustedLaunch`.

`runner.pkr.hcl` and `runner.local.pkr.hcl` accept the same optional
variables. Leave `build_resource_group_name` empty to let Packer create a
temporary resource group in `location`. Set it to build in an existing
resource group. Packer 2.3.3 rejects a template that sets both `location`
and `build_resource_group_name` on the source. This template omits
`location` on the source when the build group is set. Keep `location` equal
to that group's region. Replica regions are `location` plus
`replication_regions`.
