#!/usr/bin/env node
"use strict";

const fs = require("fs");
const MAX_RESULT_BYTES = Number(process.env.SUPERPLANE_RESULT_SIZE_LIMIT || 512 * 1024 - 1024);
const path = require("path");

// encoding/json escapes these characters when it embeds the result in an event.
function encodedResultSize(value) {
  const json = JSON.stringify(value);
  const escaped = json.replace(/[<>&\u2028\u2029]/g, (character) =>
    "\\u" + character.charCodeAt(0).toString(16).padStart(4, "0"));
  return Buffer.byteLength(escaped + "\n");
}

function sidecarPath(taskDir) {
  return path.join(taskDir, "llm_usage.json");
}

function emptyUsage() {
  return {
    input_tokens: 0,
    output_tokens: 0,
    cache_read_input_tokens: 0,
    cache_creation_input_tokens: 0,
    reasoning_tokens: 0,
  };
}

function asNumber(value) {
  const n = Number(value);
  return Number.isFinite(n) ? n : 0;
}

function addUsage(total, delta) {
  if (!delta || typeof delta !== "object") {
    return total;
  }
  total.input_tokens += asNumber(delta.input_tokens || delta.prompt_tokens);
  total.output_tokens += asNumber(delta.output_tokens || delta.completion_tokens);
  total.cache_read_input_tokens += asNumber(
    delta.cache_read_input_tokens || delta.cached_input_tokens || delta.cache_read_tokens,
  );
  total.cache_creation_input_tokens += asNumber(
    delta.cache_creation_input_tokens || delta.cache_write_tokens,
  );
  total.reasoning_tokens += asNumber(delta.reasoning_tokens);
  return total;
}

function readSidecar(taskDir) {
  const file = sidecarPath(taskDir);
  if (!fs.existsSync(file)) {
    return { usage: emptyUsage() };
  }
  try {
    const parsed = JSON.parse(fs.readFileSync(file, "utf8"));
    if (!parsed || typeof parsed !== "object") {
      return { usage: emptyUsage() };
    }
    parsed.usage = addUsage(emptyUsage(), parsed.usage || {});
    parsed.modelCallOutcomes = normalizeOutcomes(parsed.modelCallOutcomes);
    return parsed;
  } catch (_err) {
    return { usage: emptyUsage() };
  }
}

function normalizeOutcomes(rows) {
  if (!Array.isArray(rows)) {
    return [];
  }
  const out = [];
  for (const row of rows) {
    if (!row || typeof row !== "object") {
      continue;
    }
    const model = String(row.model || "").trim();
    const outcome = String(row.outcome || "").trim();
    if (!model || !outcome) {
      continue;
    }
    const item = { model, outcome };
    const occurredAt = String(row.occurredAt || "").trim();
    if (occurredAt) {
      item.occurredAt = occurredAt;
    }
    out.push(item);
  }
  return out;
}

function sidecarHasUsage(sidecar) {
  const usage = sidecar.usage || emptyUsage();
  return (
    usage.input_tokens > 0 ||
    usage.output_tokens > 0 ||
    usage.cache_read_input_tokens > 0 ||
    usage.cache_creation_input_tokens > 0 ||
    usage.reasoning_tokens > 0 ||
    asNumber(sidecar.total_cost_usd) > 0
  );
}

function sidecarHasOutcomes(sidecar) {
  return Array.isArray(sidecar.modelCallOutcomes) && sidecar.modelCallOutcomes.length > 0;
}

function readPromptSeries(taskDir) {
  const file = path.join(taskDir, "turn_telemetry_series.json");
  if (!taskDir || !fs.existsSync(file)) {
    return [];
  }
  try {
    if (fs.statSync(file).size > MAX_RESULT_BYTES) return [];
    const parsed = JSON.parse(fs.readFileSync(file, "utf8"));
    if (!parsed || typeof parsed !== "object" || !Array.isArray(parsed.series)) {
      return [];
    }
    return parsed.series.filter((item) => item && typeof item === "object");
  } catch (_err) {
    return [];
  }
}

function telemetryForResult(series) {
  if (series.length === 0) {
    return null;
  }
  if (series.length === 1) {
    return series[0].telemetry || series[0];
  }
  return { prompts: series };
}

function accumulate(taskDir, payload) {
  if (!taskDir || !payload || typeof payload !== "object") {
    return readSidecar(taskDir || "");
  }
  const current = readSidecar(taskDir);
  current.usage = addUsage(current.usage || emptyUsage(), payload.usage || payload);
  current.modelCallOutcomes = normalizeOutcomes(current.modelCallOutcomes).concat(
    normalizeOutcomes(payload.modelCallOutcomes),
  );
  if (payload.model) {
    current.model = String(payload.model);
  }
  if (payload.total_cost_usd != null) {
    current.total_cost_usd = asNumber(current.total_cost_usd) + asNumber(payload.total_cost_usd);
  }
  fs.writeFileSync(sidecarPath(taskDir), `${JSON.stringify(current)}\n`);
  mergeResult(process.env.SUPERPLANE_RESULT_FILE, taskDir);
  return current;
}

function mergeResult(resultFile, taskDir) {
  if (!taskDir || !resultFile) {
    return;
  }
  const sidecar = readSidecar(taskDir);
  const series = readPromptSeries(taskDir);
  const telemetry = telemetryForResult(series);
  if (!sidecarHasUsage(sidecar) && !telemetry && !sidecarHasOutcomes(sidecar)) {
    return;
  }
  let parsed = {};
  if (fs.existsSync(resultFile)) {
    try {
      parsed = JSON.parse(fs.readFileSync(resultFile, "utf8"));
    } catch (_err) {
      parsed = {};
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return;
    }
  }
  const merged = Object.assign({}, parsed);
  if (sidecarHasUsage(sidecar)) {
    merged.usage = sidecar.usage;
    if (sidecar.model) {
      merged.model = sidecar.model;
    }
    if (asNumber(sidecar.total_cost_usd) > 0) {
      merged.total_cost_usd = sidecar.total_cost_usd;
    }
  }
  if (telemetry) {
    merged.telemetry = telemetry;
  }
  if (sidecarHasOutcomes(sidecar)) {
    merged.modelCallOutcomes = sidecar.modelCallOutcomes;
  }
  // Leave 1 KiB for the webhook envelope. Sidecar telemetry can span many
  // prompts, so keep aggregate usage when the detailed history will not fit.
  const oversized = () => encodedResultSize(merged) > MAX_RESULT_BYTES;
  if (oversized()) {
    delete merged.telemetry;
  }
  if (oversized()) delete merged.modelCallOutcomes;
  // A usage annotation must not replace a valid result with an invalid file.
  // The usage sidecar still retains the measurements if there is no room.
  if (oversized()) return;
  fs.writeFileSync(resultFile, `${JSON.stringify(merged)}\n`);
}

function main() {
  const command = process.argv[2];
  const taskDir = process.env.SUPERPLANE_TASK_DIR;
  if (command === "accumulate") {
    accumulate(taskDir, JSON.parse(process.argv[3] || "{}"));
    return;
  }
  if (command === "merge") {
    mergeResult(process.env.SUPERPLANE_RESULT_FILE, taskDir);
  }
}

if (require.main === module) {
  main();
}

module.exports = { accumulate, mergeResult, addUsage };
