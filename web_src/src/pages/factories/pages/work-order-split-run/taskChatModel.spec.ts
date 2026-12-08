import { describe, expect, it } from "bun:test";

import type { FactoriesTaskChatMessage } from "@/api-client";

import { groupTaskChatMessages, mergeNewestTaskChatPage } from "./taskChatModel";

function run(id: string, state: string): FactoriesTaskChatMessage {
  return { id, kind: "run_event", text: state, dataJson: JSON.stringify({ state }) };
}

describe("groupTaskChatMessages", () => {
  it("collapses consecutive finished runs and keeps an active run separate", () => {
    const items = groupTaskChatMessages([
      run("1", "finished"),
      run("2", "failed"),
      run("3", "started"),
      { id: "4", kind: "user", text: "Why did it fail?" },
      run("5", "cancelled"),
    ]);

    expect(items.map((item) => item.kind)).toEqual(["completed-runs", "message", "message", "completed-runs"]);
    expect(items[0]?.kind === "completed-runs" ? items[0].messages : []).toHaveLength(2);
    expect(items[2]?.kind === "message" ? items[2].message.text : "").toBe("Why did it fail?");
  });

  it("folds a started event and a finished event for one run", () => {
    const items = groupTaskChatMessages([
      { id: "s", kind: "run_event", text: "started", dataJson: JSON.stringify({ state: "started", run_id: "run-a" }) },
      { id: "u", kind: "user", text: "What happened?" },
      {
        id: "f",
        kind: "run_event",
        text: "passed",
        dataJson: JSON.stringify({ state: "finished", result: "failed", run_id: "run-a" }),
      },
    ]);
    const folded = items.filter((item) => item.kind === "completed-runs");
    expect(folded).toHaveLength(1);
    expect(folded[0]?.kind === "completed-runs" ? folded[0].messages.map((message) => message.id) : []).toEqual(["f"]);
  });

  it("omits the assistant canvas run", () => {
    const items = groupTaskChatMessages([
      {
        id: "a",
        kind: "run_event",
        text: "Assistant started",
        dataJson: JSON.stringify({ state: "started", run_id: "run-a", assistant: true }),
      },
      { id: "u", kind: "user", text: "Hello" },
    ]);
    expect(items.map((item) => item.kind)).toEqual(["message"]);
    expect(items[0]?.kind === "message" ? items[0].message.text : "").toBe("Hello");
  });

  it("keeps the latest event for one run", () => {
    const items = groupTaskChatMessages([
      run("1", "finished"),
      {
        id: "2",
        kind: "run_event",
        text: "failed later",
        dataJson: JSON.stringify({ state: "failed", run_id: "run-a" }),
      },
      {
        id: "3",
        kind: "run_event",
        text: "finished later",
        dataJson: JSON.stringify({ state: "finished", run_id: "run-a" }),
      },
    ]);
    const folded = items.filter((item) => item.kind === "completed-runs");
    expect(
      folded.map((item) => (item.kind === "completed-runs" ? item.messages.map((message) => message.id) : [])),
    ).toEqual([["1"], ["3"]]);
  });
});

describe("mergeNewestTaskChatPage", () => {
  it("keeps older messages when a newer page arrives", () => {
    const merged = mergeNewestTaskChatPage(
      { messages: [{ id: "old", sequence: "1", text: "First" }] },
      { messages: [{ id: "new", sequence: "4", text: "Later" }] },
    );
    expect(merged?.messages?.map((message) => message.id)).toEqual(["old", "new"]);
  });
});
