def assert_prepare_caches(pipeline, image_blocks = {})
  build_blocks = pipeline.fetch("blocks").select do |block|
    block.dig("task", "jobs").any? do |job|
      (job.fetch("commands") & ["make dev.up", "make dev.setup"]).any?
    end
  end
  raise "prepare must have a development setup job" if build_blocks.empty?
  unless pipeline.dig("global_job_config", "env_vars").any? { |var| var == { "name" => "RELEASE_PREPARE_CACHE", "value" => "1" } }
    raise "prepare must enable cache use during setup and image builds"
  end

  build_blocks.each do |block|
    name = block.fetch("name")
    component = image_blocks[name]
    task = block.fetch("task")
    prologue = task.dig("prologue", "commands") || []
    on_pass = task.dig("epilogue", "on_pass", "commands") || []
    suffix = component ? " #{component}" : ""
    [
      [prologue, "bash scripts/ci_release_cache.sh restore#{suffix}"],
      [on_pass, "bash scripts/ci_release_cache.sh store#{suffix}"],
    ].each do |commands, expected|
      raise "#{name} must run #{expected}" unless commands.include?(expected)
    end
    unless on_pass.include?("bash scripts/ci_cache_store_go.sh")
      raise "#{name} must store the shared Go caches after success"
    end
  end
end
