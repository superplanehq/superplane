// The prompt runner owns provider credentials. MCP can only request a fixed
// stage and inspect its status. A scan can outlive an MCP call.
import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";

export async function serve(dir) {
  // A runner task directory can exceed the Unix socket path limit.
  const endpoint = path.join(dir, "review.sock");
  const folder = fs.mkdtempSync("/tmp/sp-review-");
  const socket = path.join(folder, "review.sock");
  const status = path.join(dir, "review-status.json");
  let active;
  function report(job) {
    fs.writeFileSync(status + ".tmp", JSON.stringify(job), { mode: 0o600 });
    fs.renameSync(status + ".tmp", status);
  }
  function failIfRunning(job) {
    const saved = JSON.parse(fs.readFileSync(status, "utf8"));
    if (saved.operation_id === job.operation_id && saved.state === "running") {
      report({ ...job, state: "failed", error: "The review stopped before completion." });
    }
  }
  function stop() {
    if (!active) return;
    const { job, child, work } = active;
    active = undefined;
    if (child.pid) {
      try {
        process.kill(-child.pid, "SIGKILL");
      } catch (error) {
        if (error.code !== "ESRCH") throw error;
      }
    }
    fs.rmSync(work, { recursive: true, force: true });
    failIfRunning(job);
  }
  const server = http.createServer((request, response) => {
    const stage = request.url.slice(1);
    if (request.method !== "POST" || !["collect", "verify"].includes(stage)) {
      response.writeHead(400).end();
      return;
    }
    if (active) {
      if (active.job.stage !== stage) response.writeHead(409).end();
      else response.end(JSON.stringify(active.job));
      return;
    }
    const last = fs.existsSync(status) && JSON.parse(fs.readFileSync(status, "utf8"));
    if (last?.stage === stage && last.state === "completed") {
      response.end(JSON.stringify(last));
      return;
    }
    const job = { stage, operation_id: randomUUID(), state: "running" };
    report(job);
    const work = fs.mkdtempSync(path.join(dir, "review-job-"));
    const child = spawn(process.execPath, [path.join(dir, "review/job.mjs"), stage, job.operation_id], {
      env: { ...process.env, SUPERPLANE_REVIEW_JOB_DIR: work },
      detached: true,
      stdio: "ignore",
    });
    active = { job, child, work };
    child.once("error", stop);
    child.once("close", () => {
      // Reap descendants left behind if the foreground timeout expired.
      if (active?.child === child) stop();
    });
    response.end(JSON.stringify(job));
  });
  function cleanup() {
    stop();
    fs.rmSync(endpoint, { force: true });
    fs.rmSync(folder, { recursive: true, force: true });
  }
  try {
    server.listen(socket);
    await once(server, "listening");
    fs.rmSync(endpoint, { force: true });
    fs.writeFileSync(endpoint, socket, { mode: 0o600, flag: "wx" });
  } catch (error) {
    server.close();
    cleanup();
    throw error;
  }
  const signals = ["SIGTERM", "SIGINT", "SIGHUP"].filter((signal) => !process.listenerCount(signal));
  function shutdown(signal) {
    cleanup();
    server.close();
    if (typeof signal === "string") process.kill(process.pid, signal);
  }
  for (const signal of signals) process.once(signal, shutdown);
  process.once("exit", shutdown);
  server.once("close", () => {
    for (const signal of signals) process.off(signal, shutdown);
    process.off("exit", shutdown);
    cleanup();
  });
  server.unref();
  return server;
}
