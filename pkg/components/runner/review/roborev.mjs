import fs from "node:fs";
import { createInterface } from "node:readline";
import { checkoutPath } from "./github.mjs";
import path from "node:path";
import { execFile, execFileSync } from "node:child_process";
import { createRequire } from "node:module";

const dir = process.env.SUPERPLANE_TASK_DIR;
const taskModule = createRequire(path.join(dir, "review.js"));
const options = { encoding: "utf8", maxBuffer: 32 * 1024 * 1024 };

function install(work) {
  const checksums = {
    x64: ["amd64", "99fb0b5bf86cc51115c69912c35ffcd0cea0b602428640232a7912f266ff3e4f"],
    arm64: ["arm64", "ec593dc667feb8855eddd64043bac19a5d3f0640511e6ab9ffd0465594ba7a1b"],
  };
  const target = checksums[process.arch];
  if (process.platform !== "linux" || !target)
    throw new Error("RoboRev requires a Linux AMD64 or ARM64 runner.");
  const [arch, checksum] = target;
  const version = "0.79.0";
  const archive = path.join(dir, "roborev.tar.gz");
  const url = `https://github.com/kenn-io/roborev/releases/download/v${version}/roborev_${version}_linux_${arch}.tar.gz`;
  // Share the download only within this task. Verify before every extraction.
  if (!fs.existsSync(archive))
    execFileSync(
      "curl",
      [
        "--fail",
        "--silent",
        "--location",
        "--proto",
        "=https",
        "--proto-redir",
        "=https",
        "--connect-timeout",
        "15",
        "--max-time",
        "120",
        "--output",
        archive,
        url,
      ],
      options,
    );
  try {
    execFileSync("sha256sum", ["--check", "--status"], {
      ...options,
      input: checksum + "  " + archive + "\n",
    });
  } catch {
    fs.rmSync(archive, { force: true });
    throw new Error("RoboRev archive checksum verification failed.");
  }
  // Extract only the binary from the verified archive.
  execFileSync("tar", ["-xzf", archive, "-C", work, "roborev"], options);
  return path.join(work, "roborev");
}

function prepare(work, checkout, route, guidelines) {
  const systemPath = "/usr/local/bin:/usr/bin:/bin";
  const bin = path.join(work, "bin");
  const home = path.join(work, "home");
  fs.mkdirSync(bin, { mode: 0o700 });
  fs.mkdirSync(home, { mode: 0o700 });
  let env = {
    PATH: bin + ":" + systemPath,
    HOME: home,
    LANG: "C.UTF-8",
    TMPDIR: work,
    GIT_CONFIG_NOSYSTEM: "1",
    GIT_TERMINAL_PROMPT: "0",
    GIT_ALLOW_PROTOCOL: "file",
    DO_NOT_TRACK: "1",
    ROBOREV_NO_AUTOSTART: "1",
    ROBOREV_DATA_DIR: work,
  };
  function copy(source, keys) {
    for (const key of keys) if (source[key]) env[key] = source[key];
  }
  copy(process.env, [
    "SSL_CERT_FILE",
    "NODE_EXTRA_CA_CERTS",
    "HTTP_PROXY",
    "HTTPS_PROXY",
    "NO_PROXY",
    "http_proxy",
    "https_proxy",
    "no_proxy",
    "NODE_USE_ENV_PROXY",
  ]);

  const settings = [
    "allow_unsafe_agents = false",
    "review_guidelines = " + JSON.stringify(guidelines),
  ];
  let agent;
  let model = route.model;
  let afterReview;
  let runtimeVersion;
  function wrapper(name, source) {
    const command = execFileSync("sh", ["-c", 'command -v "$1"', "sh", name], {
      ...options,
      env: { PATH: systemPath },
    }).trim();
    fs.writeFileSync(
      path.join(bin, name),
      "#!/usr/bin/env node\nconst command = " + JSON.stringify(command) + ";\n" + source,
      { mode: 0o700 },
    );
  }

  if (route.harness === "codex") {
    agent = "codex";
    const run = taskModule("./run.js");
    const injected = run.codexExecEnv();
    copy(injected, ["CODEX_API_KEY", "CODEX_REFRESH_TOKEN_URL_OVERRIDE"]);
    env.CODEX_HOME = route.source === "subscription" ? injected.CODEX_HOME : home;
    if (!env.CODEX_HOME || (route.source !== "subscription" && !env.CODEX_API_KEY)) {
      throw new Error("Factory did not supply the selected Codex credentials.");
    }
    settings.push(
      "[agent.codex]",
      "ignore_review_user_config = true",
      "disable_review_skills = true",
      "[agent.codex.config]",
      'approval_policy = "never"',
      'web_search = "disabled"',
      "tool_output_token_limit = 1800",
      'shell_environment_policy.inherit = "none"',
      "features.apps = false",
      "features.multi_agent = false",
      "features.image_generation = false",
      "features.goals = false",
    );
    if (injected.OPENAI_BASE_URL)
      settings.push(
        "openai_base_url = " + JSON.stringify(injected.OPENAI_BASE_URL),
      );
    // RoboRev supplies the broad built-in read-only mode. Use a profile scoped to this checkout.
    wrapper(
      "codex",
      `
      const { spawnSync } = require("node:child_process");
      const args = process.argv.slice(2);
      const pos = args.indexOf("--sandbox");
      if (args.includes("--dangerously-bypass-approvals-and-sandbox")) process.exit(1);
      if (pos >= 0) args.splice(pos, 2, "-c", 'default_permissions="review"',
        "-c", 'permissions.review.filesystem={":minimal"="read",":workspace_roots"="read"}',
        "-c", "permissions.review.network.enabled=false");
      const env = { ...process.env, PATH: "/usr/local/libexec/superplane-codex:" + process.env.PATH };
      const result = spawnSync(command, args, { stdio: "inherit", env });
      process.exit(result.status ?? 1);
    `,
    );
  } else if (route.harness === "claude-code") {
    agent = "claude-code";
    const run = taskModule("./run.js");
    copy(run.claudeChildEnv(dir), [
      "ANTHROPIC_API_KEY",
      "ANTHROPIC_BASE_URL",
      "CLAUDE_CODE_OAUTH_TOKEN",
      "NO_PROXY",
      "no_proxy",
    ]);
    env.CLAUDE_CONFIG_DIR = home;
    if (!env.ANTHROPIC_API_KEY && !env.CLAUDE_CODE_OAUTH_TOKEN)
      throw new Error("Factory did not supply Claude credentials.");
    wrapper(
      "claude",
      `
      const { spawnSync } = require("node:child_process");
      // Use only the supplied diff and evidence. Claude's file tools can read outside the checkout.
      const args = process.argv.slice(2);
      for (const flag of ["--allowedTools", "--tools"]) {
        const index = args.indexOf(flag);
        if (index >= 0) args.splice(index, 2);
      }
      args.unshift("--setting-sources", "user", "--strict-mcp-config", "--no-session-persistence", "--tools", "");
      const result = spawnSync(command, args, { stdio: "inherit", cwd: process.env.HOME });
      process.exit(result.status ?? 1);
    `,
    );
    if (route.source === "subscription")
      afterReview = () => run.reportSubscriptionUsage({ model, windows: [] });
  } else if (route.harness === "openrouter") {
    agent = "opencode";
    const run = taskModule("./run.js");
    const custom = route.provider === "custom";
    copy(
      process.env,
      custom
        ? ["CUSTOM_LLM_API_KEY", "CUSTOM_LLM_BASE_URL", "CUSTOM_LLM_API_TYPE"]
        : ["OPENROUTER_API_KEY", "OPENROUTER_BASE_URL"],
    );
    if (custom ? !run.customLLMFromEnv(env) : !env.OPENROUTER_API_KEY) {
      throw new Error(
        "Factory did not supply credentials for the selected OpenCode provider.",
      );
    }
    model = custom
      ? "custom/" + run.catalogModelId(model)
      : run.openRouterModelId(model);
    const version = run.openCodeVersion(env);
    runtimeVersion = version;
    const config = run.buildOpenCodeConfig({
      cwd: checkout,
      env,
      models: [model],
      version,
    });
    if (version === 1) {
      config.permission = {
        "*": "deny",
        read: "allow",
        grep: "allow",
        glob: "allow",
        list: "allow",
      };
      config.snapshot = false;
    } else {
      config.permissions = ["*", "read", "grep", "glob"].map((action) => ({
        action,
        resource: "*",
        effect: action === "*" ? "deny" : "allow",
      }));
      config.snapshots = false;
    }
    delete config.instructions;
    fs.writeFileSync(path.join(work, "opencode.json"), JSON.stringify(config), {
      mode: 0o600,
    });
    env = run.openCodeProcessEnv(work, env, version);
    wrapper(
      "opencode",
      `
      const { spawnSync } = require("node:child_process");
      const runtime = require(${JSON.stringify(path.join(dir, "run.js"))});
      const args = runtime.reviewOpenCodeArgs(process.argv.slice(2), ${version});
      const result = spawnSync(command, args, { stdio: "inherit" });
      process.exit(result.status ?? 1);
    `,
    );
  } else {
    throw new Error(
      "The configured Factory agent does not support this RoboRev review.",
    );
  }
  fs.writeFileSync(path.join(work, "config.toml"), settings.join("\n") + "\n", {
    mode: 0o600,
  });
  return { agent, model, env, afterReview, runtimeVersion };
}

export class ReviewFormatError extends Error {}

function parseReport(text) {
  const report = text.trim();
  const fence = report.indexOf("```");
  // Prose can mention "schema_version". An earlier report must not be skipped.
  const fenced = fence >= 0 && report.endsWith("```") && !/[{,]\s*"schema_version"\s*:/.test(report.slice(0, fence));
  // Ignore empty braces in prose, but keep the entire JSON value and any trailing text.
  const start = report.search(/\{\s*"|\[\s*\{/);
  const json = fenced ? report.slice(fence + 3, -3).replace(/^json\b/i, "") : report.slice(start < 0 ? 0 : start);
  try {
    return JSON.parse(json);
  } catch {
    // JSON parser errors can include repository content.
    throw new ReviewFormatError("RoboRev returned invalid review JSON.");
  }
}

function decode(stdout, route, work) {
  let output,
    partial = "";
  const account = ({ usage, total_cost_usd }) => {
    if (usage) taskModule("./llm_usage.js").accumulate(dir, { model: route.model, usage, total_cost_usd });
  };
  for (const line of stdout.split(/\r?\n/)) {
    if (!line.startsWith("{")) continue;
    let event;
    try {
      event = JSON.parse(line);
    } catch {
      continue;
    }
    if (route.harness === "codex") {
      if (event.type === "item.completed" && event.item?.type === "agent_message") output = event.item.text;
      if (event.type === "turn.completed" && event.usage) {
        const u = event.usage;
        account({
          usage: {
            input_tokens: u.input_tokens - (u.cached_input_tokens || 0) - (u.cache_write_input_tokens || 0),
            cache_read_input_tokens: u.cached_input_tokens,
            cache_creation_input_tokens: u.cache_write_input_tokens,
            output_tokens: u.output_tokens - (u.reasoning_output_tokens || 0),
            reasoning_tokens: u.reasoning_output_tokens,
          },
        });
      }
    } else if (route.harness === "claude-code") {
      if (event.type === "assistant") {
        for (const block of event.message?.content || []) {
          if (block.type === "tool_use" && block.name === "StructuredOutput") output = block.input;
        }
      }
      if (event.type === "result") {
        output = event.structured_output || event.result || output;
        account(event);
      }
    } else {
      if (event.part?.type === "tool") partial = "";
      if (event.part?.type === "text") partial += event.part.text;
    }
  }
  if (route.harness === "openrouter") {
    output = partial;
    const { total_cost_usd, ...usage } = taskModule("./run.js").readSessionUsage(work);
    account({ usage, total_cost_usd });
  }
  if (!output) throw new Error("RoboRev did not return a structured review.");
  const decoded = typeof output === "string" ? parseReport(output) : output;
  if (
    decoded?.schema_version !== 4 ||
    !["pass", "fail"].includes(decoded.verdict) ||
    !Array.isArray(decoded.findings)
  ) {
    throw new Error("RoboRev returned an incomplete review.");
  }
  if (decoded.verdict === "fail" && !decoded.findings.length)
    throw new Error("RoboRev returned an incomplete review.");
  if (typeof decoded.summary !== "string")
    throw new ReviewFormatError("RoboRev returned an incomplete review without a summary.");
  return decoded;
}

export function minimumSeverity() {
  const level = process.env.REVIEW_MIN_SEVERITY || "P2";
  const severity = { P0: "critical", P1: "high", P2: "medium", P3: "low", medium: "medium", low: "low" };
  if (!Object.hasOwn(severity, level)) throw new Error("RoboRev requires a severity from P0 to P3.");
  return severity[level];
}

// RoboRev streams OpenCode JSON lines. Send only progress metadata to
// the prompt, keeping the review text and credentials in the job.
function observeOpenCodeReview(child) {
  let lastEvent = "waiting", tool = null, updated = Date.now();
  const lines = createInterface({ input: child.stdout, crlfDelay: Infinity });
  lines.on("line", (line) => {
    if (!line.startsWith("{")) return;
    let event;
    try {
      event = JSON.parse(line);
    } catch {
      return;
    }
    if (!["step_start", "step_finish", "reasoning", "text", "tool_use", "error"].includes(event?.type)) return;
    lastEvent = event.type;
    tool = ["read", "grep", "glob", "list"].includes(event.part?.tool) ? event.part.tool : null;
    updated = Date.now();
  });
  const timer = setInterval(() => {
    if (process.connected) {
      process.send({ last_event: lastEvent, tool, idle_ms: Date.now() - updated }, () => {});
    }
  }, 60000);
  timer.unref();
  child.once("close", () => {
    clearInterval(timer);
    lines.close();
  });
}

function runWithTimeout(args, options, agent) {
  return new Promise((resolve, reject) => {
    const child = execFile("timeout", args, options, (error, stdout, stderr) => {
      if (error) return reject(Object.assign(error, { stdout, stderr }));
      resolve(stdout);
    });
    if (agent === "opencode" && process.connected && process.env.SUPERPLANE_REVIEW_JOB_DIR) {
      observeOpenCodeReview(child);
    }
    child.stdin?.end();
    // In foreground mode a model can outlive timeout and hold both pipes.
    // Release them on failure so the host can reap the entire job group.
    child.once("exit", (code) => {
      if (code === 0) return;
      child.stdout.destroy();
      child.stderr.destroy();
    });
  });
}

export async function runReview({ base, head, deadline }, guidelines) {
  const route = JSON.parse(
    fs.readFileSync(path.join(dir, "reviewer.json"), "utf8"),
  );
  if (
    !route.model ||
    !["integration", "secret", "subscription", "hosted"].includes(route.source)
  ) {
    throw new Error("Configure a Factory model and credentials for RoboRev.");
  }
  const job = process.env.SUPERPLANE_REVIEW_JOB_DIR;
  const work = fs.mkdtempSync(path.join(job || dir, "roborev-"));
  try {
    const checkout = path.join(work, "source");
    const { agent, model, env, afterReview, runtimeVersion } = prepare(
      work,
      checkout,
      route,
      guidelines,
    );
    if (agent === "opencode") {
      const run = taskModule("./run.js");
      await run.ensureOpenCodeModelCatalog(
        work,
        model,
        env,
        undefined,
        runtimeVersion,
      );
      if (runtimeVersion === 2) run.validateOpenCodeConfig(work, env);
    }
    const binary = install(work);
    const cleanGit = (...args) =>
      execFileSync("git", ["-c", "core.hooksPath=/dev/null", ...args], {
        ...options,
        env,
      }).trim();
    // Keep GitHub remotes, hooks, credentials and untracked files out of the review.
    cleanGit("init", "-q", checkout);
    cleanGit(
      "-C",
      checkout,
      "fetch",
      "-q",
      "--no-tags",
      "--update-shallow",
      checkoutPath,
      base,
      head,
    );
    cleanGit("-C", checkout, "checkout", "-q", "--detach", head);
    for (const sha of [base, head]) {
      if (
        cleanGit(
          "-C",
          checkout,
          "ls-tree",
          "--name-only",
          sha,
          "--",
          ".roborev.toml",
        ) === ".roborev.toml"
      ) {
        throw new Error(
          "Repository RoboRev configuration is unavailable in Factory reviews.",
        );
      }
    }

    const reviewMinutes = agent === "opencode" ? 40 : 10;
    const remaining = Math.floor((deadline - Date.now()) / 1000);
    if (!Number.isFinite(remaining) || remaining <= 0) {
      throw new Error("RoboRev ran out of review time before publication.");
    }
    const limited = remaining < reviewMinutes * 60;
    let stdout;
    try {
      stdout = await runWithTimeout(
        [
          // Keep timeout and its descendants in the group the Prompt cancels.
          ...(job ? ["--foreground"] : []),
          "--kill-after=10s",
          limited ? `${remaining}s` : `${reviewMinutes}m`,
          binary,
          "review",
          "--local",
          "--since",
          base,
          "--agent",
          agent,
          "--model",
          model,
          "--reasoning",
          "high",
          "--min-severity",
          minimumSeverity(),
        ],
        { ...options, env, cwd: checkout },
        agent,
      );
    } catch (error) {
      if (error.stdout) {
        // Record completed usage from an interrupted review without using any findings.
        try {
          decode(error.stdout, route, work);
        } catch {}
      }
      if (error.code === 124) {
        const duration = limited ? `${remaining} seconds` : `${reviewMinutes} minutes`;
        throw new Error(`RoboRev timed out after ${duration} using ${agent}.`);
      }
      if (
        agent === "codex" &&
        error.stderr?.includes("fs sandbox helper failed")
      ) {
        throw new Error(
          "RoboRev could not start the Codex filesystem sandbox on this runner.",
        );
      }
      throw new Error(
        `RoboRev execution failed using ${agent}. Check the Factory agent and model access.`,
      );
    } finally {
      await afterReview?.();
    }
    return decode(stdout, route, work);
  } finally {
    fs.rmSync(work, { recursive: true, force: true });
  }
}
