import { describe, expect, it } from "bun:test";

import type { FactoriesTaskChatMessage } from "@/api-client";

import {
  groupTaskChatMessages,
  mergeNewestTaskChatPage,
  taskChatMessagePending,
  taskChatQuestionCard,
} from "./taskChatModel";

function run(id: string, state: string): FactoriesTaskChatMessage {
  return { id, kind: "run_event", text: state, dataJson: JSON.stringify({ state }) };
}

describe("groupTaskChatMessages", () => {
  it("shows each run event as its own line in order", () => {
    const items = groupTaskChatMessages([
      run("1", "finished"),
      run("2", "failed"),
      run("3", "started"),
      { id: "4", kind: "user", text: "Why did it fail?" },
      run("5", "cancelled"),
    ]);

    expect(items.map((item) => item.kind)).toEqual(["run-event", "run-event", "run-event", "message", "run-event"]);
    expect(items.map((item) => (item.kind === "run-event" ? item.active : null))).toEqual([
      false,
      false,
      true,
      null,
      false,
    ]);
  });

  it("shows one entry per run at its start, with the latest state", () => {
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
    expect(items.map((item) => item.message.id)).toEqual(["f", "u"]);
    expect(items[0]?.kind === "run-event" ? [items[0].start.id, items[0].active] : null).toEqual(["s", false]);
  });

  it("shows the reply that explains a question before the question", () => {
    const items = groupTaskChatMessages([
      { id: "u", kind: "user", text: "CI fails" },
      { id: "q", kind: "question", text: "How should we fix it?" },
      { id: "a", kind: "assistant", text: "The packages are one patch behind." },
      { id: "u2", kind: "user", text: "Thanks" },
      { id: "q2", kind: "question", text: "Anything else?" },
    ]);
    expect(items.map((item) => item.message.id)).toEqual(["u", "a", "q", "u2", "q2"]);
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
});

describe("mergeNewestTaskChatPage", () => {
  it("updates an answered question in loaded history without adding unloaded cards", () => {
    const open = { id: "q", sequence: "2", kind: "question", dataJson: '{"questions":[{"prompt":"Proceed?"}]}' };
    const answered = {
      ...open,
      dataJson: '{"state":"answered","questions":[{"prompt":"Proceed?","answer":"Yes"}]}',
    };
    const merged = mergeNewestTaskChatPage(
      { messages: [{ id: "old", sequence: "1" }, open, { id: "shared", sequence: "200" }] },
      {
        messages: [
          { id: "shared", sequence: "200" },
          { id: "new", sequence: "201" },
        ],
        refreshedMessages: [answered, { ...answered, id: "unloaded" }],
      },
    );
    expect(merged?.messages?.map((message) => message.id)).toEqual(["old", "q", "shared", "new"]);
    const card = merged!.messages![1]!;
    expect(taskChatMessagePending(card)).toBeNull();
    expect(taskChatQuestionCard(card)?.questions[0]?.answered).toBe("Yes");
  });

  it("keeps older messages when a newer page arrives", () => {
    const merged = mergeNewestTaskChatPage(
      {
        messages: [
          { id: "old", sequence: "1" },
          { id: "shared", sequence: "3" },
        ],
      },
      {
        messages: [
          { id: "shared", sequence: "3" },
          { id: "new", sequence: "4" },
        ],
      },
    );
    expect(merged?.messages?.map((message) => message.id)).toEqual(["old", "shared", "new"]);
  });

  it("drops older messages when the pages do not overlap", () => {
    const newest = { messages: [{ id: "new", sequence: "300" }], state: "idle" };
    expect(mergeNewestTaskChatPage({ messages: [{ id: "old", sequence: "1" }] }, newest)).toBe(newest);
  });
});
