// Drives `claude setup-token` on a runner to connect a member's Claude
// subscription. The official CLI performs the OAuth exchange. SuperPlane only
// relays the sign-in link to the member, relays the pasted code back to the
// CLI, and stores the resulting long-lived token.
//
// The CLI needs a terminal. A small python3 pty bridge runs it, and this
// script never prints the terminal output: it contains the code and token.
const fs = require("fs");
const path = require("path");
const { spawn } = require("child_process");
const readline = require("readline");

const TOKEN_PATTERN = /sk-ant-oat01-[A-Za-z0-9_-]{16,}(?=[^A-Za-z0-9_-])/;
const ANY_TOKEN_PATTERN = /sk-ant-[A-Za-z0-9_-]+/g;
const URL_WAIT_MS = 90 * 1000;
const CODE_WAIT_MS = 10 * 60 * 1000;
const TOKEN_WAIT_MS = 90 * 1000;
const CODE_POLL_MS = 2000;
const REQUEST_TIMEOUT_MS = 30 * 1000;
const PTY_COLUMNS = 4000;
const MAX_CODE_ATTEMPTS = 3;
const RETRY_HINT_WAIT_MS = 1500;

class LoginCanceledError extends Error {
  constructor() {
    super("Claude sign-in was canceled");
  }
}

// The bridge gives the CLI a wide pseudo-terminal so Ink does not wrap the
// sign-in URL or the token. It copies stdin to the terminal and the terminal
// to stdout, and exits with the CLI's status.
const PTY_BRIDGE = `
import fcntl, os, pty, select, signal, struct, sys, termios
cols = int(sys.argv[1])
pid, fd = pty.fork()
if pid == 0:
    fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", 50, cols, 0, 0))
    os.execvp(sys.argv[2], sys.argv[2:])
def stop(*_):
    try:
        os.kill(pid, signal.SIGTERM)
    except OSError:
        pass
    sys.exit(143)
signal.signal(signal.SIGTERM, stop)
stdin_open = True
while True:
    readers = [fd] + ([0] if stdin_open else [])
    try:
        ready, _, _ = select.select(readers, [], [], 1.0)
    except InterruptedError:
        continue
    if fd in ready:
        try:
            data = os.read(fd, 65536)
        except OSError:
            data = b""
        if not data:
            break
        os.write(1, data)
    if 0 in ready:
        data = os.read(0, 4096)
        if data:
            os.write(fd, data)
        else:
            stdin_open = False
_, status = os.waitpid(pid, 0)
sys.exit(os.waitstatus_to_exitcode(status) if hasattr(os, "waitstatus_to_exitcode") else (status >> 8))
`;

// Removes OSC, CSI and other escape sequences, and normalizes line breaks.
// Ink places words with cursor moves (for example ESC[23G), not spaces, so
// horizontal moves become a space and vertical moves become a line break.
// Otherwise a URL or token could merge with the next word.
function stripTerminalSequences(text) {
  return String(text || "")
    .replace(/\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)/g, "")
    .replace(/\u001b\[[0-?]*[ -/]*([@-~])/g, (_sequence, final) => {
      if (final === "C" || final === "G") return " ";
      if ("ABEFHf".includes(final)) return "\n";
      return "";
    })
    .replace(/\u001b[0-~]/g, "")
    .replace(/\r\n?/g, "\n");
}

function isAuthorizeUrl(value) {
  try {
    const url = new URL(value);
    const host = url.hostname.toLowerCase();
    const claudeHost =
      host === "claude.ai" ||
      host === "claude.com" ||
      host.endsWith(".claude.ai") ||
      host.endsWith(".claude.com") ||
      host.endsWith(".anthropic.com");
    return url.protocol === "https:" && claudeHost && url.pathname.includes("/oauth/authorize");
  } catch (_error) {
    return false;
  }
}

// Finds the sign-in URL. The OSC 8 hyperlink holds the full URL even when
// the visible text is shortened, so it is preferred.
function parseAuthorizeUrl(raw) {
  const text = String(raw || "");
  const hyperlink = /\u001b\]8;[^;\u0007\u001b]*;(https:\/\/[^\u0007\u001b]+)(?:\u0007|\u001b\\)/g;
  for (const match of text.matchAll(hyperlink)) {
    if (isAuthorizeUrl(match[1])) return match[1];
  }
  const visible = stripTerminalSequences(text);
  // The current output chunk can end in the middle of a URL.
  for (const match of visible.matchAll(/https:\/\/[^\s"'<>\u0000-\u001f]+(?=[\s"'<>])/g)) {
    const candidate = match[0].replace(/[).,;]+$/, "");
    if (isAuthorizeUrl(candidate)) return candidate;
  }
  return "";
}

function parseOAuthToken(raw) {
  const match = stripTerminalSequences(raw).match(TOKEN_PATTERN);
  return match ? match[0] : "";
}

// Names a sign-in failure the CLI printed after the code was entered.
// Claude Code 2.1 prints "OAuth error: That code wasn't accepted. ..." and
// "Press Enter to retry", and keeps running.
function parseLoginFailure(raw) {
  const text = stripTerminalSequences(raw).toLowerCase();
  if (/code wasn.?t accepted|invalid[_ ](grant|code)|code (is )?(invalid|expired)|state mismatch|invalid state/.test(text)) {
    return "Claude did not accept the code. Open the new sign-in link and paste the new code.";
  }
  if (/oauth error|(login|sign[- ]in|token).{0,40}(error|failed)|request failed|status code [45]\d\d/.test(text)) {
    return "Claude sign-in failed. Open the new sign-in link and try again.";
  }
  return "";
}

// The CLI offers a new sign-in after a failure.
function canRetryLogin(raw) {
  return /press enter to retry/.test(stripTerminalSequences(raw).toLowerCase());
}

function redactLoginOutput(raw, secrets = []) {
  let output = stripTerminalSequences(raw).replace(ANY_TOKEN_PATTERN, "[redacted]");
  for (const secret of secrets) {
    if (secret) output = output.split(secret).join("[redacted]");
  }
  return output;
}

function loginConfigDir(env = process.env) {
  const taskDir = env.SUPERPLANE_TASK_DIR;
  if (!taskDir) {
    throw new Error("SUPERPLANE_TASK_DIR is required");
  }
  return path.join(taskDir, "claude-login-config");
}

function removeLoginConfig(env) {
  try {
    fs.rmSync(loginConfigDir(env), { recursive: true, force: true });
  } catch (_error) {
    // The runner removes the task directory after the task ends.
  }
}

// The CLI must not reuse runner credentials or open a browser.
function loginChildEnv(env = process.env) {
  const next = {
    ...env,
    BROWSER: "true",
    CLAUDE_CONFIG_DIR: loginConfigDir(env),
    DISABLE_AUTOUPDATER: "1",
    TERM: "xterm-256color",
    COLUMNS: String(PTY_COLUMNS),
  };
  for (const name of [
    "ANTHROPIC_API_KEY",
    "ANTHROPIC_AUTH_TOKEN",
    "CLAUDE_CODE_OAUTH_TOKEN",
    "ANTHROPIC_BASE_URL",
    "SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN",
  ]) {
    delete next[name];
  }
  return next;
}

async function requestJSON(env, method, pathname, body) {
  const base = String(env.SUPERPLANE_BASE_URL || "").replace(/\/$/, "");
  const token = String(env.SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN || "").trim();
  if (!base || !token) {
    throw new Error("Claude subscription endpoint is not configured");
  }
  for (let attempt = 0; ; attempt++) {
    let response;
    try {
      response = await fetch(`${base}${pathname}`, {
        method,
        headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
      });
    } catch (error) {
      if (attempt >= 2) throw new Error("Claude subscription request failed");
      await sleep(1000 * (attempt + 1));
      continue;
    }
    if (response.status === 409 || response.status === 410) {
      await response.body?.cancel();
      throw new LoginCanceledError();
    }
    if ((response.status >= 500 || response.status === 429) && attempt < 2) {
      await response.body?.cancel();
      await sleep(1000 * (attempt + 1));
      continue;
    }
    if (!response.ok) {
      await response.body?.cancel();
      throw new Error(`Claude subscription request failed (${response.status})`);
    }
    try {
      return await response.json();
    } catch (error) {
      if (error instanceof SyntaxError || attempt >= 2) throw new Error("Claude subscription response is invalid");
      await sleep(1000 * (attempt + 1));
    }
  }
}

// Keep the CLI selection value and name the concrete version it resolves to.
function catalogModel({ value, displayName, resolvedModel }) {
  const native = resolvedModel || value;
  const model = { id: value, ...(resolvedModel?.startsWith("claude-") ? { resolvedModel } : {}) };
  const match = /^claude-([a-z]+)-(\d+)(?:[-.](\d{1,2}))?(?:-(\d{8}))?(\[1m\])?$/.exec(native);
  if (!match) return { ...model, displayName: native.startsWith("claude-") ? native : `${displayName} (version unavailable)` };
  const [, family, major, minor, date, context] = match;
  let name = `Claude ${family[0].toUpperCase()}${family.slice(1)} ${major}${minor ? "." + minor : ""}`;
  if (date) name += ` (${date})`;
  if (context || value.endsWith("[1m]")) name += " (1M context)";
  if (value === "default") name += " (default)";
  else if (value !== native && value.replace(/\[1m\]$/, "") !== family) name += ` (${displayName})`;
  return { ...model, displayName: name };
}

// Initializing a stream session returns the CLI's model picker without running a prompt.
async function discoverModels(env, token) {
  const args = ["-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
    "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence"];
  const child = spawn("claude", args, {
    cwd: env.SUPERPLANE_TASK_DIR,
    env: { ...loginChildEnv(env), CLAUDE_CODE_OAUTH_TOKEN: token },
    stdio: ["pipe", "pipe", "ignore"],
    timeout: URL_WAIT_MS,
    killSignal: "SIGKILL",
  });
  const lines = readline.createInterface({ input: child.stdout });
  try {
    return await new Promise((resolve, reject) => {
      const fail = () => reject(new Error("Claude Code could not load models. Refresh models to try again."));
      child.once("error", fail);
      child.once("close", fail);
      child.stdin.once("error", fail);
      lines.on("line", (line) => {
        if (!line.trim()) return;
        try {
          const { type, response } = JSON.parse(line);
          if (type !== "control_response" || response?.request_id !== "catalog") return;
          if (response.subtype !== "success" || !Array.isArray(response.response?.models)) return fail();
          const choices = response.response.models;
          // The CLI also lists the seat default. Show its version once when a named choice selects it.
          const namedModels = new Set(choices.filter((choice) => choice.value !== "default").map((choice) => choice.resolvedModel || choice.value));
          resolve(choices.filter((choice) => choice.value !== "default" || !namedModels.has(choice.resolvedModel)).map(catalogModel));
        } catch {
          // CLI output can contain account information. Only report the recovery action.
          fail();
        }
      });
      child.stdin.write(JSON.stringify({ type: "control_request", request_id: "catalog", request: { subtype: "initialize" } }) + "\n");
    });
  } finally {
    lines.close();
    child.stdin.destroy();
    child.kill("SIGKILL");
  }
}

async function refreshModels(env) {
  const endpoint = "/api/v1/runner/claude-subscription/catalog";
  const { token } = await requestJSON(env, "GET", endpoint);
  const models = await discoverModels(env, token);
  await requestJSON(env, "POST", endpoint, { models });
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function reportProgress(env, body) {
  return requestJSON(env, "POST", "/api/v1/runner/claude-subscription/progress", body);
}

async function waitForCode(env, attempt, deadline) {
  const endpoint = "/api/v1/runner/claude-subscription/code";
  while (Date.now() < deadline) {
    const payload = await requestJSON(env, "GET", endpoint);
    const code = typeof payload?.code === "string" ? payload.code.trim() : "";
    if (code) {
      await requestJSON(env, "POST", endpoint, { attempt });
      return code;
    }
    await sleep(CODE_POLL_MS);
  }
  return "";
}

function startSetupToken(env) {
  const configDir = loginConfigDir(env);
  fs.rmSync(configDir, { recursive: true, force: true });
  fs.mkdirSync(configDir, { recursive: true, mode: 0o700 });
  const child = spawn("python3", ["-c", PTY_BRIDGE, String(PTY_COLUMNS), "claude", "setup-token"], {
    env: loginChildEnv(env),
    stdio: ["pipe", "pipe", "pipe"],
  });
  const session = {
    child,
    output: "",
    exited: false,
    exitCode: null,
    listeners: new Set(),
  };
  const notify = () => {
    for (const listener of session.listeners) listener();
  };
  child.stdout.on("data", (chunk) => {
    session.output += chunk.toString("utf8");
    notify();
  });
  child.stderr.on("data", (chunk) => {
    session.output += chunk.toString("utf8");
    notify();
  });
  child.stdin.on("error", () => {});
  child.on("error", () => {
    session.exited = true;
    session.exitCode = 1;
    notify();
  });
  child.on("close", (code) => {
    session.exited = true;
    session.exitCode = code == null ? 1 : code;
    notify();
  });
  return session;
}

// Resolves with the first truthy value of read(output), or null when the
// CLI exits or the timeout passes.
function waitForOutput(session, read, timeoutMs) {
  return new Promise((resolve) => {
    let timer;
    const check = () => {
      const value = read(session.output);
      if (value || session.exited) {
        clearTimeout(timer);
        session.listeners.delete(check);
        resolve(value || null);
      }
    };
    timer = setTimeout(() => {
      session.listeners.delete(check);
      resolve(read(session.output) || null);
    }, timeoutMs);
    session.listeners.add(check);
    check();
  });
}

// Reads the result of one entered code: a token, or a failure message.
function codeOutcome(output) {
  const token = parseOAuthToken(output);
  if (token) return { token };
  const failure = parseLoginFailure(output);
  if (failure) return { failure, retry: canRetryLogin(output) };
  return null;
}

function stopSetupToken(session) {
  if (!session || session.exited) return Promise.resolve();
  return new Promise((resolve) => {
    const timer = setTimeout(() => {
      try {
        session.child.kill("SIGKILL");
      } catch (_error) {
        // The process already stopped.
      }
      resolve();
    }, 5000);
    session.child.once("close", () => {
      clearTimeout(timer);
      resolve();
    });
    try {
      session.child.kill("SIGTERM");
    } catch (_error) {
      clearTimeout(timer);
      resolve();
    }
  });
}

class LoginFailure extends Error {}

async function login(env = process.env, options = {}) {
  const codeWaitMs = options.codeWaitMs || CODE_WAIT_MS;
  const deadline = Date.now() + codeWaitMs;
  let session;
  const codes = [];
  try {
    process.stdout.write("Starting Claude sign-in\n");
    session = startSetupToken(env);
    let urlStart = 0;
    let previousError = "";
    for (let attempt = 1; ; attempt++) {
      const authorizeUrl = await waitForOutput(session, (output) => parseAuthorizeUrl(output.slice(urlStart)), URL_WAIT_MS);
      if (!authorizeUrl) {
        throw new LoginFailure("Claude Code did not show a sign-in link. Try again.");
      }
      await reportProgress(env, { authorizeUrl, error: previousError, attempt });
      process.stdout.write("Waiting for the code from Claude\n");

      const code = await waitForCode(env, attempt, deadline);
      if (!code) {
        throw new LoginFailure("Claude sign-in timed out before a code was submitted. Try again.");
      }
      codes.push(code);
      if (session.exited) {
        throw new LoginFailure("Claude Code stopped before the code was entered. Try again.");
      }
      const before = session.output.length;
      session.child.stdin.write(code);
      await sleep(300);
      session.child.stdin.write("\r");
      process.stdout.write("Verifying the code\n");

      const outcome = await waitForOutput(session, (output) => {
        // A clean exit terminates the last token even when the CLI omits the newline.
        const frame = output.slice(before);
        return codeOutcome(session.exitCode === 0 ? frame + "\n" : frame);
      }, TOKEN_WAIT_MS);
      if (outcome?.token) {
        const models = await discoverModels(env, outcome.token).catch(() => undefined);
        await requestJSON(env, "POST", "/api/v1/runner/claude-subscription/checkpoint", { token: outcome.token, models });
        process.stdout.write("Claude sign-in saved\n");
        return;
      }
      const failure = outcome?.failure || "Claude sign-in did not return a token. Start sign-in again.";
      if (outcome && !outcome.retry && !session.exited) {
        // The retry hint can arrive in a later frame than the error.
        await sleep(RETRY_HINT_WAIT_MS);
        outcome.retry = canRetryLogin(session.output.slice(before));
      }
      if (!outcome?.retry || session.exited || attempt >= MAX_CODE_ATTEMPTS) {
        throw new LoginFailure(failure);
      }
      // Ask the CLI for a new sign-in link and let the member try again.
      process.stdout.write("Claude did not accept the code. Starting a new sign-in link\n");
      previousError = failure;
      urlStart = session.output.length;
      session.child.stdin.write("\r");
    }
  } catch (error) {
    if (error instanceof LoginCanceledError) {
      process.stdout.write("Claude sign-in was canceled\n");
      return;
    }
    if (error instanceof LoginFailure) {
      await reportProgress(env, { error: error.message }).catch(() => {});
      if (session && env.SUPERPLANE_CLAUDE_LOGIN_DEBUG === "1") {
        process.stderr.write(`${redactLoginOutput(session.output, codes).slice(-2000)}\n`);
      }
    }
    throw error;
  } finally {
    await stopSetupToken(session);
    removeLoginConfig(env);
  }
}

async function main(argv = process.argv.slice(2)) {
  if (argv[0] === "refresh-models") {
    try {
      await refreshModels(process.env);
    } finally {
      removeLoginConfig(process.env);
    }
    return;
  }
  if (argv[0] === "login") {
    await login();
    return;
  }
  throw new Error("usage: node claude_subscription.js login|refresh-models");
}

if (require.main === module) {
  main()
    .then(() => {
      const resultFile = process.env.SUPERPLANE_RESULT_FILE;
      if (resultFile) {
        fs.writeFileSync(resultFile, `${JSON.stringify({ type: "result", is_error: false })}\n`);
      }
    })
    .catch((error) => {
      const message = redactLoginOutput(
        error instanceof LoginFailure || process.argv[2] === "refresh-models" ? error.message : `Claude sign-in failed: ${error?.message || "Unknown error"}`,
      ).slice(0, 2048);
      process.stderr.write(`${message}\n`);
      const resultFile = process.env.SUPERPLANE_RESULT_FILE;
      if (resultFile) {
        try {
          fs.writeFileSync(resultFile, `${JSON.stringify({ type: "result", is_error: true, error: message })}\n`);
        } catch (_error) {
          // Keep the original failure.
        }
      }
      process.exit(1);
    });
}

module.exports = {
  PTY_BRIDGE,
  stripTerminalSequences,
  parseAuthorizeUrl,
  parseOAuthToken,
  parseLoginFailure,
  canRetryLogin,
  codeOutcome,
  redactLoginOutput,
  loginChildEnv,
  login,
};
