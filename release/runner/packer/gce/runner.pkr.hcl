packer {
  required_version = ">= 1.16.1"

  required_plugins {
    googlecompute = {
      source  = "github.com/hashicorp/googlecompute"
      version = "~> 1.1"
    }
  }
}

variable "project_id" {
  type        = string
  description = "GCP project that builds and stores the image."

  validation {
    condition     = trimspace(var.project_id) != ""
    error_message = "Project ID must not be empty."
  }
}

variable "zone" {
  type        = string
  description = "Zone for the temporary build instance."
  default     = "us-central1-a"
}

variable "network" {
  type        = string
  description = "VPC network for the temporary build instance."
  default     = "default"
}

variable "subnetwork" {
  type        = string
  description = "Subnetwork for the temporary build instance. Empty uses the network default for the zone region."
  default     = ""
}

variable "use_iap" {
  type        = bool
  description = "Connect over Identity-Aware Proxy and give the build instance no external IP address."
  default     = false
}

variable "source_revision" {
  type        = string
  description = "SuperPlane revision recorded as an image label. Use lowercase letters, digits, dashes, or underscores."
  default     = "local"
}

variable "image_name_prefix" {
  type        = string
  description = "Prefix for the image names and image family."
  default     = "superplane-runner"
}

variable "architecture" {
  type        = string
  description = "Target image architecture: amd64 or arm64."

  validation {
    condition     = contains(["amd64", "arm64"], var.architecture)
    error_message = "Architecture must be amd64 or arm64."
  }
}

variable "machine_type" {
  type        = string
  description = "Machine type for the build instance. Use an Arm machine type, such as t2a-standard-4, for arm64."

  validation {
    condition     = trimspace(var.machine_type) != ""
    error_message = "Machine type must not be empty."
  }
}

variable "claude_code_version" {
  type        = string
  description = "Claude Code version installed in the image."
  default     = "2.1.341"
}

variable "opencode_version" {
  type        = string
  description = "OpenCode version installed in the image."
  default     = "1.18.31"
}

variable "codex_version" {
  type        = string
  description = "Codex version installed in the image."
  default     = "0.177.1"
}

variable "playwright_version" {
  type        = string
  description = "Playwright version installed in the image."
  default     = "1.63.0"
}

locals {
  timestamp = formatdate("YYYYMMDD-hhmmss", timestamp())
  ops_agent_config = jsonencode({
    logging = {
      receivers = {
        system            = { type = "systemd_journald" }
        runner            = { type = "files", include_paths = ["/var/log/superplane-runner.log"], record_log_file_path = true }
        cloud_init        = { type = "files", include_paths = ["/var/log/cloud-init.log"], record_log_file_path = true }
        cloud_init_output = { type = "files", include_paths = ["/var/log/cloud-init-output.log"], record_log_file_path = true }
      }
      processors = {
        exclude_debug = { type = "exclude_logs", match_any = ["severity = \"DEBUG\""] }
      }
      service = {
        pipelines = {
          default_pipeline = { receivers = [] }
          system           = { receivers = ["system"], processors = ["exclude_debug"] }
          files            = { receivers = ["runner", "cloud_init", "cloud_init_output"] }
        }
      }
    }
    metrics = { service = { pipelines = { default_pipeline = { receivers = [] } } } }
  })
}

source "googlecompute" "ubuntu" {
  project_id              = var.project_id
  zone                    = var.zone
  machine_type            = var.machine_type
  network                 = var.network
  subnetwork              = var.subnetwork != "" ? var.subnetwork : null
  use_iap                 = var.use_iap
  use_internal_ip         = var.use_iap
  omit_external_ip        = var.use_iap
  source_image_family     = "ubuntu-2404-lts-${var.architecture}"
  source_image_project_id = ["ubuntu-os-cloud"]
  ssh_username            = "packer"

  disk_size = 30
  disk_type = "pd-balanced"

  enable_secure_boot          = true
  enable_vtpm                 = true
  enable_integrity_monitoring = true

  image_name         = "${var.image_name_prefix}-${var.architecture}-${local.timestamp}"
  image_family       = "${var.image_name_prefix}-${var.architecture}"
  image_architecture = var.architecture == "arm64" ? "ARM64" : "X86_64"
  image_description  = "SuperPlane runner image for linux/${var.architecture}, built ${local.timestamp}"
  image_labels = {
    architecture    = var.architecture
    managed_by      = "packer"
    os              = "ubuntu-2404"
    source_revision = var.source_revision
  }
}

build {
  name    = "superplane-runner"
  sources = ["source.googlecompute.ubuntu"]

  provisioner "shell" {
    script          = "${path.root}/scripts/prepare.sh"
    execute_command = "chmod +x {{ .Path }}; sudo -E sh -c '{{ .Vars }} {{ .Path }}'"
    pause_before    = "15s"
  }

  provisioner "shell" {
    script = "${path.root}/scripts/install.sh"
    environment_vars = [
      "CLAUDE_CODE_VERSION=${var.claude_code_version}",
      "OPENCODE_VERSION=${var.opencode_version}",
      "CODEX_VERSION=${var.codex_version}",
      "PLAYWRIGHT_VERSION=${var.playwright_version}",
    ]
    execute_command = "chmod +x {{ .Path }}; sudo -E sh -c '{{ .Vars }} {{ .Path }}'"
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
      "curl --fail --silent --show-error --location https://dl.google.com/cloudagents/add-google-cloud-ops-agent-repo.sh --output /tmp/add-ops-agent-repo.sh",
      "sudo bash /tmp/add-ops-agent-repo.sh --also-install",
      "sudo systemctl disable --now google-cloud-ops-agent.service",
      "sudo tee /etc/google-cloud-ops-agent/config.yaml >/dev/null <<'OPS_AGENT_CONFIG'\n${local.ops_agent_config}\nOPS_AGENT_CONFIG",
      "sudo /opt/google-cloud-ops-agent/libexec/google_cloud_ops_agent_engine -in /etc/google-cloud-ops-agent/config.yaml -out /tmp/ops-agent-check/fluentbit -service fluentbit",
      "sudo /opt/google-cloud-ops-agent/libexec/google_cloud_ops_agent_engine -in /etc/google-cloud-ops-agent/config.yaml -out /tmp/ops-agent-check/otel -service otel",
      "sudo /opt/google-cloud-ops-agent/subagents/opentelemetry-collector/otelopscol validate --config /tmp/ops-agent-check/otel/otel.yaml",
      "sudo rm -rf /tmp/ops-agent-check",
      "rm /tmp/add-ops-agent-repo.sh",
      "sudo apt-get clean && sudo rm -rf /var/lib/apt/lists/*",
    ]
  }

  provisioner "shell" {
    script          = "${path.root}/scripts/cleanup.sh"
    execute_command = "chmod +x {{ .Path }}; sudo -E sh -c '{{ .Vars }} {{ .Path }}'"
  }

  post-processor "manifest" {
    output     = "${path.root}/manifest.json"
    strip_path = true
  }
}
