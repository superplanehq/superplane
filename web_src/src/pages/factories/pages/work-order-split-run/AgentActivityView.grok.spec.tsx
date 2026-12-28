import { emptyAgentActivityState, reduceAgentActivityRecords } from "@/lib/agentActivity";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { AgentActivityView } from "./AgentActivityView";

it("keeps the Grok failure visible and opens tool diagnostics by keyboard", async () => {
  const user = userEvent.setup();
  const {
    activities: [activity],
  } = reduceAgentActivityRecords(
    emptyAgentActivityState,
    [
      { type: "activity_start" },
      { type: "activity_tool_start", id: "failed", name: "Read", input: '{"path":"main.go"}' },
      { type: "line", channel: "tool_output", tool_id: "failed", output_stream: "stdout", text: "Partial contents" },
      { type: "line", channel: "tool_output", tool_id: "failed", output_stream: "stderr", text: "Permission denied" },
      { type: "activity_tool_end", id: "failed", status: "failed", provider_status: "error", truncated: true },
      { type: "activity_tool_start", id: "interrupted", name: "Search" },
      { type: "tool_input_delta", id: "interrupted", provider_status: "future_status" },
      { type: "activity_tool_end", id: "interrupted", status: "interrupted" },
      { type: "activity_tool_start", id: "historical", name: "List" },
      { type: "activity_tool_end", id: "historical", status: "failed" },
      { type: "activity_notice", code: "cursor_error", message: "Provider lost the stream." },
      { type: "activity_end", status: "failed" },
    ].map((record, index) => ({
      ...record,
      schema_version: 2,
      event_id: String(index),
      sequence: index + 1,
      activity_id: "grok",
      provider: "cursor",
    })),
  );
  render(<AgentActivityView activity={activity} />);

  expect(screen.getByText("Provider lost the stream.")).toBeVisible();
  expect(screen.queryByText("Permission denied")).not.toBeInTheDocument();
  await user.tab();
  await user.keyboard("{Enter}");
  await user.tab();
  await user.keyboard("{Enter}");
  await user.tab();
  expect(screen.getByRole("button", { name: "Read · Failed" })).toHaveFocus();
  await user.keyboard(" ");
  expect(screen.getByText('{"path":"main.go"}')).toBeVisible();
  expect(screen.getByText("Partial contents")).toBeVisible();
  expect(screen.getByText("Permission denied")).toBeVisible();
  expect(screen.getByText("Some tool details were omitted.")).toBeVisible();
  await user.tab();
  expect(screen.getByRole("button", { name: "Search · Interrupted" })).toHaveFocus();
  await user.keyboard("{Enter}");
  expect(screen.getByText("future_status")).toBeVisible();
  await user.tab();
  expect(screen.getByRole("button", { name: "List · Failed" })).toHaveFocus();
  await user.keyboard("{Enter}");
  expect(screen.getByText("Tool diagnostics are unavailable.")).toBeVisible();
});
