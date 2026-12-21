def assert_release_cache(pipeline, job_name, images: "", writer: "all", matrix_index: nil)
  enabled = pipeline.dig("global_job_config", "env_vars").any? do |var|
    var == { "name" => "RELEASE_PREPARE_CACHE", "value" => "1" }
  end
  raise "Release setup must opt in to caching" unless enabled

  jobs = pipeline.fetch("blocks").flat_map { |block| block.dig("task", "jobs") }
  commands = jobs.find { |job| job.fetch("name") == job_name }.fetch("commands")
  script = "bash scripts/ci_release_cache.sh"
  restore = commands.index("#{script} restore #{images}".rstrip)
  up = commands.index("make dev.up")
  setup = commands.index("make dev.setup")
  raise "#{job_name} must restore caches before setup" unless restore && up && setup && restore < up && up < setup

  store = "#{script} store #{writer} #{images}".rstrip
  store = %(if [ "$SEMAPHORE_JOB_INDEX" = #{matrix_index} ]; then #{store}; fi) if matrix_index
  raise "#{job_name} must store caches after its build and artifact checks" unless commands.last == store
end
