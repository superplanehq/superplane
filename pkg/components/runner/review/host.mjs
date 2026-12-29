// The prompt runner owns provider credentials. MCP can only request a fixed
// stage and inspect its status. A scan can outlive an MCP call.
import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";

export async function serve(dir) {
  const socket = path.join(dir, "review.sock");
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
    const { job, child } = active;
    active = undefined;
    if (child.pid) {
      try {
        process.kill(-child.pid, "SIGKILL");
      } catch (error) {
        if (error.code !== "ESRCH") throw error;
      }
    }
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
    const child = spawn(process.execPath, [path.join(dir, "review/job.mjs"), stage, job.operation_id], {
      detached: true,
      stdio: "ignore",
    });
    active = { job, child };
    child.once("error", stop);
    child.once("close", () => {
      if (active?.child !== child) return;
      active = undefined;
      failIfRunning(job);
    });
    response.end(JSON.stringify(job));
  });
  fs.rmSync(socket, { force: true });
  // Some runner mounts do not support chmod on an existing socket.
  const mask = process.umask(0o177);
  try {
    server.listen(socket);
  } finally {
    process.umask(mask);
  }
  await once(server, "listening");
  const signals = ["SIGTERM", "SIGINT", "SIGHUP"].filter((signal) => !process.listenerCount(signal));
  function shutdown(signal) {
    stop();
    server.close();
    if (typeof signal === "string") process.kill(process.pid, signal);
  }
  for (const signal of signals) process.once(signal, shutdown);
  process.once("exit", shutdown);
  server.once("close", () => {
    for (const signal of signals) process.off(signal, shutdown);
    process.off("exit", shutdown);
    stop();
  });
  server.unref();
  return server;
}
