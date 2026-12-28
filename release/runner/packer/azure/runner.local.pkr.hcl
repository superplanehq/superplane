packer {
  required_version = ">= 1.16.1"

  required_plugins {
    azure = {
      source  = "github.com/hashicorp/azure"
      version = "= 2.3.3"
    }
  }
}

variable "subscription_id" {
  type        = string
  description = "Azure subscription that owns the Compute Gallery."
}

variable "location" {
  type        = string
  description = "Azure region in which to build the image."
  default     = "eastus"
}

variable "gallery_resource_group" {
  type        = string
  description = "Resource group that contains the Compute Gallery."
}

variable "gallery_name" {
  type        = string
  description = "Azure Compute Gallery name."
}

variable "image_name" {
  type        = string
  description = "Gallery image definition name. Must match the architecture."
}

variable "image_version" {
  type        = string
  description = "Gallery image version to publish. Use a unique version for each build."
}

variable "architecture" {
  type        = string
  description = "Target image architecture: amd64 or arm64."

  validation {
    condition     = contains(["amd64", "arm64"], var.architecture)
    error_message = "Architecture must be amd64 or arm64."
  }
}

variable "vm_size" {
  type        = string
  description = "VM size used to build the image."

  validation {
    condition     = trimspace(var.vm_size) != ""
    error_message = "VM size must not be empty."
  }
}

variable "trusted_launch" {
  type        = bool
  default     = true
  description = "Use a Trusted Launch build VM for a private gallery image definition TrustedLaunch. Set false for a community or direct shared gallery image definition TrustedLaunchSupported."
}

variable "claude_code_version" {
  type        = string
  description = "Claude Code version installed in the images."
  default     = "2.1.341"
}

variable "opencode_version" {
  type        = string
  description = "OpenCode version installed in the images."
  default     = "1.18.31"
}

variable "codex_version" {
  type        = string
  description = "Codex version installed in the images."
  default     = "0.177.1"
}

variable "playwright_version" {
  type        = string
  description = "Playwright version installed in the images."
  default     = "1.63.0"
}

variable "build_resource_group_name" {
  type        = string
  default     = ""
  description = "Existing resource group for the temporary build VM. Empty lets Packer create one."
}

variable "replication_regions" {
  type        = list(string)
  default     = []
  description = "Extra regions to replicate the gallery image version to. var.location is always included."
}

locals {
  image_sku       = var.architecture == "arm64" ? "24_04-lts-arm64" : "24_04-lts-gen2"
  gallery_regions = distinct(concat([var.location], var.replication_regions))
}

source "azure-arm" "ubuntu" {
  use_azure_cli_auth = true
  subscription_id    = var.subscription_id
  # Plugin 2.3.3 accepts location or build_resource_group_name, not both.
  # var.location still selects gallery replica regions.
  location                  = var.build_resource_group_name == "" ? var.location : null
  build_resource_group_name = var.build_resource_group_name != "" ? var.build_resource_group_name : null
  vm_size                   = var.vm_size

  os_type         = "Linux"
  image_publisher = "Canonical"
  image_offer     = "ubuntu-24_04-lts"
  image_sku       = var.architecture == "arm64" ? "server-arm64" : "server"
  image_version   = "latest"

  # Plugin azure-arm 2.3.3 omits securityProfile when security_type is null
  # and secure boot and vTPM are false. The Gen2 source image then builds
  # a Standard VM with no VM Guest State.
  secure_boot_enabled = var.trusted_launch
  vtpm_enabled        = var.trusted_launch
  security_type       = var.trusted_launch ? "TrustedLaunch" : null

  azure_tags = {
    Architecture = var.architecture
    ManagedBy    = "packer"
    Name         = "superplane-runner-${var.architecture}"
    OS           = "ubuntu-24.04"
  }

  shared_image_gallery_destination {
    subscription         = var.subscription_id
    resource_group       = var.gallery_resource_group
    gallery_name         = var.gallery_name
    image_name           = var.image_name
    image_version        = var.image_version
    storage_account_type = "Standard_LRS"

    dynamic "target_region" {
      for_each = local.gallery_regions
      content {
        name = target_region.value
      }
    }
  }
}

build {
  name    = "superplane-runner"
  sources = ["source.azure-arm.ubuntu"]

  provisioner "shell" {
    script = "${path.root}/../aws/scripts/install.sh"
    environment_vars = [
      "CLAUDE_CODE_VERSION=${var.claude_code_version}",
      "OPENCODE_VERSION=${var.opencode_version}",
      "CODEX_VERSION=${var.codex_version}",
      "PLAYWRIGHT_VERSION=${var.playwright_version}",
    ]
    execute_command = "chmod +x {{ .Path }}; sudo -E sh -c '{{ .Vars }} {{ .Path }}'"
    pause_before    = "15s"
  }

  provisioner "shell" {
    inline = ["mkdir -m 0700 /tmp/superplane-cursor-sdk"]
  }

  provisioner "file" {
    sources = [
      "${path.root}/../../../cursor-login/package.json",
      "${path.root}/../../../cursor-login/package-lock.json",
      "${path.root}/../../../../scripts/check-cursor-sdk.cjs",
    ]
    destination = "/tmp/superplane-cursor-sdk/"
  }

  provisioner "shell" {
    script          = "${path.root}/../aws/scripts/install-cursor-sdk.sh"
    execute_command = "sudo bash '{{ .Path }}'"
  }

  provisioner "shell" {
    script          = "${path.root}/../aws/scripts/install-media-tools.sh"
    execute_command = "chmod +x {{ .Path }}; sudo -E sh -c '{{ .Vars }} {{ .Path }}'"
  }

  provisioner "shell" {
    script          = "${path.root}/../aws/scripts/install-yt-dlp.sh"
    execute_command = "chmod +x {{ .Path }}; sudo -E sh -c '{{ .Vars }} {{ .Path }}'"
  }

  provisioner "shell" {
    inline = [
      "sudo apt-get update -qy && sudo apt-get install -qy --no-install-recommends rsyslog logrotate",
      "sudo install -d -m 0755 /etc/systemd/journald.conf.d",
      "printf '[Journal]\\nForwardToSyslog=yes\\n' | sudo tee /etc/systemd/journald.conf.d/20-superplane-logging.conf >/dev/null",
      "sudo logrotate --debug /etc/logrotate.conf",
      "sudo systemctl enable rsyslog.service logrotate.timer && sudo rsyslogd -N1",
      "sudo apt-get clean && sudo rm -rf /var/lib/apt/lists/*",
    ]
  }

  provisioner "shell" {
    execute_command = "chmod +x {{ .Path }}; {{ .Vars }} sudo -E sh '{{ .Path }}'"
    inline = [
      "/usr/sbin/waagent -force -deprovision+user && export HISTSIZE=0 && sync",
    ]
    skip_clean = true
  }
}
