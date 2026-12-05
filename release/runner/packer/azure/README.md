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

## Azure Monitor logs

Set `azure.dataCollectionRuleId` to enable native Azure Monitor Agent
collection. Fleet Manager associates that existing data collection rule
(DCR) with each new VM and installs the `AzureMonitorLinuxAgent` extension.
The extension authenticates with the VM's existing `azure.identityId`.
Without a DCR setting, Fleet Manager does not install the extension.

Prepare a Log Analytics workspace and a Linux DCR in the same region. Keep
them outside the VM lifecycle and set table retention before activation.
Create a custom table named `RunnerLogs_CL` with these columns:

| Column | Type |
| --- | --- |
| `TimeGenerated` | datetime |
| `RawData` | string |
| `FilePath` | string |
| `Computer` | string |

Use [runner-logs.dcr.json](runner-logs.dcr.json) as the DCR request body.
Replace its location and workspace resource ID before creating the rule.
It collects syslog at `Info` and higher levels into `Syslog`, and runner and
cloud-init files into `RunnerLogs_CL`. The image enables Ubuntu's standard
rsyslog service, which provides system and kernel messages. No custom
collector or signal audit rules are installed.

```yaml
azure:
  dataCollectionRuleId: /subscriptions/SUBSCRIPTION/resourceGroups/LOGS_GROUP/providers/Microsoft.Insights/dataCollectionRules/runners
```

Fleet Manager needs VM extension read/write permissions, DCR association
read/write permissions on runner VMs, and read access to the selected DCR.
These include `Microsoft.Compute/virtualMachines/extensions/write`,
`Microsoft.Insights/dataCollectionRuleAssociations/write`, and
`Microsoft.Insights/dataCollectionRules/read`. Allow VM access to IMDS,
Azure Monitor configuration and ingestion endpoints, and extension downloads.
The API and workers do not need additional credentials or Secret keys.

Query the workspace with the VM's full Azure resource ID:

```kusto
union Syslog, RunnerLogs_CL
| where TimeGenerated > ago(24h)
| where _ResourceId =~ "/subscriptions/SUBSCRIPTION/resourceGroups/RUNNERS_GROUP/providers/Microsoft.Compute/virtualMachines/VM_NAME"
| order by TimeGenerated asc
```

The extension is configured after VM provisioning. Very short runs and early
boot entries can precede agent readiness; collection does not guarantee a
complete boot history or the final event before deletion. Monitor setup is
best effort and logs failures in Fleet Manager without rejecting the runner.
Inspect the VM extension status and
`/var/opt/microsoft/azuremonitoragent/log/mdsd.err` if ingestion fails.

Build both architectures with rsyslog before enabling the DCR setting.
Prepare the workspace, table, DCR, network access, and Fleet Manager role
permissions first. Deploy the new Fleet Manager and chart, then enable the
setting on a disposable fleet. Verify a `logger` message, service events,
runner output, and cloud-init records. Repeat after reboot and verify
retrieval after VM deletion before production rollout.

Both Azure templates include this provisioning change in Launchpad's
existing hash inputs. A new runner binary is not required. No automatic
alerts are created, and system logs do not guarantee signal sender attribution.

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
