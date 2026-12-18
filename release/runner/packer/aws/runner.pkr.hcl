packer {
  required_version = ">= 1.16.1"

  required_plugins {
    amazon = {
      source  = "github.com/hashicorp/amazon"
      version = "= 1.8.2"
    }
  }
}

variable "aws_region" {
  type        = string
  description = "AWS region in which to build the AMIs."
  default     = "us-east-1"
}

variable "vpc_id" {
  type        = string
  description = "VPC for the temporary build instance. Empty uses the account default VPC."
  default     = ""
}

variable "subnet_id" {
  type        = string
  description = "Subnet for the temporary build instance. Set this together with vpc_id."
  default     = ""
}

variable "source_revision" {
  type        = string
  description = "SuperPlane revision recorded on the AMI."
  default     = "local"
}

variable "ami_name_prefix" {
  type        = string
  description = "Prefix for the AMI names."
  default     = "superplane-runner"
}

variable "architecture" {
  type        = string
  description = "Target AMI architecture: amd64 or arm64."

  validation {
    condition     = contains(["amd64", "arm64"], var.architecture)
    error_message = "Architecture must be amd64 or arm64."
  }
}

variable "instance_type" {
  type        = string
  description = "EC2 instance type used to build the AMI."

  validation {
    condition     = trimspace(var.instance_type) != ""
    error_message = "Instance type must not be empty."
  }
}

variable "claude_code_version" {
  type        = string
  description = "Claude Code version installed in the AMIs."
  default     = "2.1.341"
}

variable "opencode_version" {
  type        = string
  description = "OpenCode version installed in the AMIs."
  default     = "1.18.31"
}

variable "codex_version" {
  type        = string
  description = "Codex version installed in the AMIs."
  default     = "0.177.1"
}

variable "playwright_version" {
  type        = string
  description = "Playwright version installed in the AMIs."
  default     = "1.63.0"
}

locals {
  timestamp = formatdate("YYYYMMDD-hhmmss", timestamp())
}

source "amazon-ebs" "ubuntu" {
  region                      = var.aws_region
  instance_type               = var.instance_type
  vpc_id                      = var.vpc_id != "" ? var.vpc_id : null
  subnet_id                   = var.subnet_id != "" ? var.subnet_id : null
  associate_public_ip_address = var.subnet_id != "" ? true : null

  source_ami_filter {
    filters = {
      name                = var.architecture == "arm64" ? "ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-arm64-server-*" : "ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-amd64-server-*"
      root-device-type    = "ebs"
      virtualization-type = "hvm"
    }
    most_recent = true
    owners      = ["099720109477"]
  }

  ssh_username = "ubuntu"

  launch_block_device_mappings {
    device_name           = "/dev/sda1"
    delete_on_termination = true
    volume_size           = 30
    volume_type           = "gp3"
  }

  ami_name        = "${var.ami_name_prefix}-${var.architecture}-${local.timestamp}"
  ami_description = "SuperPlane runner AMI for linux/${var.architecture}, built ${local.timestamp}"

  tags = {
    Architecture   = var.architecture
    ManagedBy      = "packer"
    Name           = "${var.ami_name_prefix}-${var.architecture}"
    OS             = "ubuntu-24.04"
    SourceRevision = var.source_revision
  }
}

build {
  name    = "superplane-runner"
  sources = ["source.amazon-ebs.ubuntu"]

  provisioner "shell" {
    script = "${path.root}/scripts/install.sh"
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
    script          = "${path.root}/scripts/install-cursor-sdk.sh"
    execute_command = "sudo bash '{{ .Path }}'"
  }

  provisioner "shell" {
    script          = "${path.root}/scripts/install-media-tools.sh"
    execute_command = "chmod +x {{ .Path }}; sudo -E sh -c '{{ .Vars }} {{ .Path }}'"
  }

  provisioner "shell" {
    script          = "${path.root}/scripts/install-yt-dlp.sh"
    execute_command = "chmod +x {{ .Path }}; sudo -E sh -c '{{ .Vars }} {{ .Path }}'"
  }

  provisioner "shell" {
    inline = [
      "command -v journalctl",
      "jq -e '.definitions.logsDefinition.properties.logs_collected.properties.journald' /opt/aws/amazon-cloudwatch-agent/doc/amazon-cloudwatch-agent-schema.json >/dev/null",
    ]
  }

  post-processor "manifest" {
    output     = "${path.root}/manifest.json"
    strip_path = true
  }
}
