#!/usr/bin/env bash

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ruby -ryaml -r "${REPO_ROOT}/release/lib/pipeline_cache_assertions.rb" -e '
  assert_release_cache(YAML.safe_load(File.read(ARGV[0])), "Prepare immutable artifacts", images: "fleet-runtime fleet-docker")
  def job_commands(path)
    YAML.safe_load(File.read(path)).fetch("blocks").flat_map { |block|
      block.dig("task", "jobs").flat_map { |job| job.fetch("commands") }
    }
  end

  def assets_for(commands, entrypoint)
    command = commands.find { |item| item.include?(entrypoint) }.to_s
    command[/--assets (\S+)/, 1].to_s.split(",")
  end

  prepare = job_commands(ARGV[0])
  publish = job_commands(ARGV[1])
  public_downloads = publish.find { |command| command.include?("bash release/verify-public-assets.sh") }

  {
    "prepared manifest" => assets_for(prepare, "create-manifest"),
    "manifest verification" => assets_for(publish, "verify-manifest"),
    "GitHub upload" => assets_for(publish, "stage-github-release"),
    "public download verification" => public_downloads.to_s.split,
  }.each do |step, assets|
    %w[amd64 arm64].each do |architecture|
      archive = "fleet-manager-darwin-#{architecture}.tar.gz"
      raise "Fleet Manager #{step} must include #{archive}" unless assets.include?(archive)
    end
  end

  raise "Fleet Manager prepare must include the docker image archive" unless prepare.join("\n").include?("fleet-manager-docker.oci.tar")
  publish_commands = publish.join("\n")
  raise "Fleet Manager publish must verify the docker image archive" unless publish_commands.include?("fleet-manager-docker.oci.tar")
  raise "Fleet Manager publish must tag the docker image" unless publish_commands.include?("${RELEASE_VERSION}-docker")
  chart = publish_commands.index("release/fleet-manager/publish-chart.sh")
  stage = publish_commands.index("stage-github-release")
  publish_release = publish_commands.index("publish-github-release")
  raise "chart push must finish before the GitHub release is staged" unless chart && stage && chart < stage
  raise "the GitHub release must be published after it is staged" unless stage && publish_release && stage < publish_release
' "${REPO_ROOT}/.semaphore/prepare-fleet-manager-release.yml" \
  "${REPO_ROOT}/.semaphore/publish-fleet-manager-release.yml"

echo "Fleet Manager release pipeline tests passed."
