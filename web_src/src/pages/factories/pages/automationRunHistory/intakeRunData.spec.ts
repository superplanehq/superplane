import type { RunHistoryIntakeSource } from "./intakeRunData";
import { describe, expect, it } from "bun:test";
import { toAutomationRun, toRunActivities } from "./runHistoryData";
import type { CanvasesCanvasRun } from "@/api-client";

const received: CanvasesCanvasRun = {
  id: "received",
  state: "STATE_FINISHED",
  result: "RESULT_PASSED",
  rootEvent: {
    id: "event",
    data: {
      type: "github.issue",
      data: {
        action: "labeled",
        repository: { full_name: "team/project" },
        issue: { number: 42, title: "Fix checkout", html_url: "https://github.com/team/project/issues/42" },
      },
    },
  },
  executions: [
    { id: "filter", nodeId: "filter", componentName: "if", result: "RESULT_PASSED", outputChannels: ["false"] },
  ],
};
const map = (run: CanvasesCanvasRun) => toAutomationRun(run, [], Date.now(), "github-issues");

describe("Intake run evidence", () => {
  it("keeps an indexed task when archived tasks are not loaded", () => {
    const run = toAutomationRun(
      { ...received, executions: [], task: { id: "task-1", key: "SP-9", title: "Indexed task" } },
      [],
      Date.now(),
      "github-issues",
    );
    expect(run.intake?.outcome).toBe("created");
    expect(run.task).toEqual({ id: "SP-9", title: "Indexed task" });
  });
  it("does not hide a recorded filter rejection behind an indexed task", () => {
    const run = toAutomationRun(
      { ...received, task: { id: "task-1", key: "SP-9", title: "Indexed task" } },
      [],
      Date.now(),
      "github-issues",
    );
    expect(run.intake?.outcome).toBe("filtered");
  });
  it("shows a received issue and a recorded filter rejection without a linked task", () => {
    const run = map(received);
    expect(run.source).toEqual({
      reference: "project#42",
      title: "Fix checkout",
      url: "https://github.com/team/project/issues/42",
    });
    expect(run.intake?.outcome).toBe("filtered");
    expect(run.status).toBe("Passed");
    expect(run.task).toBeUndefined();
  });
  it("does not call missing tasks or duplicate creation a filter rejection", () => {
    expect(map({ ...received, executions: [] }).intake?.outcome).toBe("unknown");
    expect(
      map({
        ...received,
        executions: [{ componentName: "createWorkOrder", result: "RESULT_PASSED", outputChannels: [] }],
      }).intake?.outcome,
    ).toBe("unknown");
    expect(
      map({
        ...received,
        executions: [{ componentName: "createWorkOrder", result: "RESULT_PASSED", outputChannels: ["default"] }],
      }).intake?.outcome,
    ).toBe("created");
  });
  it("uses a recorded duplicate decision to identify the existing task", () => {
    const run: CanvasesCanvasRun = {
      ...received,
      executions: [
        {
          id: "create",
          nodeId: "create",
          componentName: "createWorkOrder",
          result: "RESULT_PASSED",
          existingTaskId: "existing-task",
        },
      ],
    };
    const mapped = toAutomationRun(
      run,
      [{ id: "existing-task", key: "SP-42", title: "Fix checkout", sourceRunId: "original-run" }],
      Date.now(),
      "github-issues",
    );
    expect(mapped.intake?.outcome).toBe("existing");
    expect(mapped.task).toEqual({ id: "SP-42", title: "Fix checkout" });
    expect(map(run).intake?.outcome).toBe("existing");
    expect(map(run).task).toBeUndefined();
    expect(map({ ...run, result: "RESULT_FAILED" }).intake?.outcome).toBe("failed");
  });
  it("does not reuse an existing-task decision from a superseded or unfinished attempt", () => {
    const previous = {
      id: "first",
      nodeId: "create",
      componentName: "createWorkOrder",
      result: "RESULT_PASSED" as const,
      existingTaskId: "existing-task",
      createdAt: "2026-10-22T12:00:00Z",
    };
    expect(
      map({
        ...received,
        executions: [
          previous,
          { ...previous, id: "retry", existingTaskId: undefined, createdAt: "2026-10-22T12:01:00Z" },
        ],
      }).intake?.outcome,
    ).toBe("unknown");
    expect(map({ ...received, executions: [{ ...previous, result: "RESULT_UNKNOWN" }] }).intake?.outcome).toBe(
      "unknown",
    );
  });
  it("uses the last attempt for each filter and keeps failed runs failed", () => {
    const retry = {
      ...received.executions![0],
      id: "retry",
      createdAt: "2026-10-22T12:01:00Z",
      outputChannels: ["true"],
    };
    expect(map({ ...received, executions: [...received.executions!, retry] }).intake?.outcome).toBe("unknown");
    expect(map({ ...received, result: "RESULT_FAILED" }).intake?.outcome).toBe("failed");
  });
  it.each([
    {
      sourceId: "linear-issues",
      data: {
        action: "create",
        type: "Issue",
        url: "https://linear.app/example/issue/ENG-42",
        data: { identifier: "ENG-42", title: "Checkout error" },
      },
      key: "ENG-42",
    },
    {
      sourceId: "jira-issues",
      data: {
        issue: { key: "PLAT-42", fields: { summary: "Checkout error" } },
        url: "https://example.atlassian.net/browse/PLAT-42",
      },
      key: "PLAT-42",
    },
    {
      sourceId: "dependabot-alerts",
      data: {
        alert: {
          number: 12,
          security_advisory: { summary: "Checkout error" },
          html_url: "https://github.com/team/project/security/dependabot/12",
        },
        repository: { full_name: "team/project" },
      },
      key: "project#12",
    },
    {
      sourceId: "pagerduty-incidents",
      data: {
        incident: { id: "PN12", title: "Checkout error", html_url: "https://example.pagerduty.com/incidents/PN12" },
      },
      key: "PN12",
    },
    {
      sourceId: "datadog",
      data: { id: "4820", title: "Checkout error", link: "https://app.datadoghq.com/event/4820" },
      key: "4820",
    },
  ])("reads $sourceId source identity before a task exists", ({ sourceId, data, key }) => {
    const run = toAutomationRun(
      { ...received, rootEvent: { data: { type: "source.event", data } }, executions: [] },
      [],
      Date.now(),
      sourceId as RunHistoryIntakeSource,
    );
    expect(run.source?.reference).toBe(key);
    expect(run.source?.title).toBe("Checkout error");
    if (sourceId === "linear-issues") expect(run.source?.url).toBe("https://linear.app/example/issue/ENG-42");
    expect(run.task).toBeUndefined();
  });
  it.each([
    {
      name: "prefers the nested issue over a competing top-level issue",
      data: {
        data: {
          issue: { shortId: "APP-12", id: 12, title: "Checkout error", permalink: "https://sentry.io/issues/12" },
        },
        issue: { shortId: "APP-99", title: "Other error", permalink: "https://sentry.io/issues/99" },
      },
      expected: { reference: "APP-12", title: "Checkout error", url: "https://sentry.io/issues/12" },
    },
    {
      name: "uses a top-level issue when the nested issue is missing",
      data: {
        issue: { shortId: "APP-13", title: "Top-level error", permalink: "https://sentry.io/issues/13" },
      },
      expected: { reference: "APP-13", title: "Top-level error", url: "https://sentry.io/issues/13" },
    },
    {
      name: "uses the top-level ID fallback and trims titles when the nested issue is null",
      data: {
        data: { issue: null },
        issue: { shortId: " ", id: 14, title: " Checkout error ", permalink: "http://sentry.io/issues/14" },
      },
      expected: { reference: "14", title: "Checkout error", url: "http://sentry.io/issues/14" },
    },
    {
      name: "uses the generic reference and filters non-HTTP permalinks",
      data: { data: { issue: { title: "Checkout error", permalink: "javascript:alert(1)" } } },
      expected: { reference: "Sentry issue", title: "Checkout error", url: undefined },
    },
    {
      name: "omits a source without a title",
      data: { issue: { shortId: "APP-15", permalink: "https://sentry.io/issues/15" } },
      expected: undefined,
    },
    {
      name: "does not replace a non-nullish invalid nested issue with a valid top-level issue",
      data: {
        data: { issue: false },
        issue: { shortId: "APP-16", title: "Top-level error", permalink: "https://sentry.io/issues/16" },
      },
      expected: undefined,
    },
  ])("reads Sentry source details: $name", ({ data, expected }) => {
    const run = toAutomationRun(
      { ...received, rootEvent: { data: { type: "source.event", data } }, executions: [] },
      [],
      Date.now(),
      "sentry-exceptions",
    );
    expect(run.source).toEqual(expected);
  });
  it("does not attach a different task that happens to share the incoming title", () => {
    const run = toAutomationRun(
      { ...received, rootEvent: { ...received.rootEvent, customName: "Fix checkout" } },
      [{ id: "other-task", title: "Fix checkout", sourceRunId: "another-run" }],
      Date.now(),
      "github-issues",
    );
    expect(run.task).toBeUndefined();
    expect(run.intake?.outcome).toBe("filtered");
  });
  it("keeps non-intake runs on execution status even when an if condition is false", () => {
    expect(toAutomationRun(received, [], Date.now()).intake).toBeUndefined();
  });
  it("opens source data and filter outputs first, but retains agent logs as the default", () => {
    const activities = toRunActivities(
      received,
      [
        { id: "filter", runId: "received", nodeId: "filter", outputs: { false: [{}] } },
        { id: "agent", runId: "received", nodeId: "agent", metadata: { runner_broker_task_id: "broker" } },
      ],
      [
        { id: "filter", component: "if" },
        { id: "agent", component: "runnerSuperPlane" },
      ],
    );
    expect(activities.find((a) => a.id === "event:event")?.outputsLabel).toBe("Event data");
    expect(activities.find((a) => a.id === "event:event")?.logs).toBeUndefined();
    expect(activities.find((a) => a.id === "filter")?.logs).toBeUndefined();
    expect(activities.find((a) => a.id === "agent")?.logs).toBeDefined();
    expect(activities.find((a) => a.id === "filter")?.defaultTab).toBe("outputs");
    expect(activities.find((a) => a.id === "agent")?.defaultTab).toBe("logs");
  });
  it("reports no proposal for a scheduled review without hiding its agent activity", () => {
    const run = toAutomationRun(
      {
        ...received,
        rootEvent: { data: { type: "schedule.tick", data: {} } },
        executions: [
          {
            id: "proposal",
            nodeId: "has-proposal",
            componentName: "if",
            result: "RESULT_PASSED",
            outputChannels: ["false"],
          },
        ],
      },
      [],
      Date.now(),
      "scheduled-intake",
    );
    expect(run.intake?.outcome).toBe("no-proposal");
  });
});
