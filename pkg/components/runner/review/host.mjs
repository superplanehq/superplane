// The prompt runner owns provider credentials. MCP can only request a fixed
// stage and inspect its status. A scan can outlive an MCP call.
import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";

import { createClient } from "../superplane_mcp/client.js";
import { authorize } from "../superplane_mcp/modules/review.js";

export async function serve(dir, client = createClient()) {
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
  const server = http.createServer(async (request, response) => {
    const stage = request.url.slice(1);
    if (request.method !== "POST" || !["collect", "verify"].includes(stage)) {
      response.writeHead(400).end();
      return;
    }
    let instructions = "";
    request.setEncoding("utf8");
    try {
      for await (const chunk of request) {
        instructions += chunk;
        if (instructions.length > 8192 || chunk.includes("\0")) {
          response.writeHead(400).end();
          return;
        }
      }
    } catch {
      response.writeHead(400).end();
      return;
    }
    // Check the live task grant here, including for direct socket requests.
    try {
      await authorize(stage, client);
    } catch (error) {
      response.writeHead(error.code === "forbidden" ? 403 : 503).end();
      return;
    }
    if (response.destroyed || !server.listening) return response.end();
    const last = fs.existsSync(status) && JSON.parse(fs.readFileSync(status, "utf8"));
    // A job saves its result before its process exits. Release it immediately
    // so the next stage can start as soon as it sees the completed status.
    if (active && last?.operation_id === active.job.operation_id && last.state !== "running") stop();
    if (active) {
      if (active.job.stage !== stage) response.writeHead(409).end();
      else response.end(JSON.stringify(active.job));
      return;
    }
    if (last?.stage === stage && last.state === "completed") {
      response.end(JSON.stringify(last));
      return;
    }
    const job = { stage, operation_id: randomUUID(), state: "running" };
    report(job);
    const work = fs.mkdtempSync(path.join(dir, "review-job-"));
    const env = { ...process.env, SUPERPLANE_REVIEW_JOB_DIR: work };
    if (instructions) {
      env[stage === "collect" ? "REVIEW_INSTRUCTIONS" : "REVIEW_VERIFICATION_INSTRUCTIONS"] = instructions;
    }
    const child = spawn(process.execPath, [path.join(dir, "review/job.mjs"), stage, job.operation_id], {
      env,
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
