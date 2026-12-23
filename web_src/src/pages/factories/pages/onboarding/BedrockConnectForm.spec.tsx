import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { client } from "@/api-client/client.gen";
import { BedrockConnectForm } from "./BedrockConnectForm";

it("requires a Region, keeps a rejected connection open, and accepts a verified connection", async () => {
  const original = client.getConfig();
  const attempts: unknown[] = [];
  const onConnected = vi.fn();
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: async (request) => {
      if (!(request instanceof Request) || request.method !== "POST") throw new Error("Unexpected request");
      attempts.push(await request.json());
      if (attempts.length === 1)
        return Response.json({ message: "Amazon Bedrock rejected the API key." }, { status: 400 });
      return Response.json({ integration: { metadata: { id: "bedrock-id" }, status: { state: "ready" } } });
    },
  });
  try {
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <BedrockConnectForm organizationId="org-1" onConnected={onConnected} onCancel={() => undefined} />
      </QueryClientProvider>,
    );
    const submit = screen.getByRole("button", { name: "Connect Amazon Bedrock" });
    const model = "eu.anthropic.claude-sonnet-4-6";
    const key = screen.getByLabelText("Amazon Bedrock API key");
    await user.type(key, "fixture-rejected");
    await user.type(screen.getByLabelText("Model or inference profile IDs"), model);
    expect(submit).toBeDisabled();
    await user.type(screen.getByLabelText("AWS Region"), "eu-west-1");
    await user.click(submit);
    expect(await screen.findByRole("alert")).toHaveTextContent("Amazon Bedrock rejected the API key.");
    expect(onConnected).not.toHaveBeenCalled();
    await user.clear(key);
    await user.type(key, "fixture-working");
    await user.click(submit);
    await waitFor(() =>
      expect(onConnected).toHaveBeenCalledWith(expect.objectContaining({ metadata: { id: "bedrock-id" } })),
    );
    expect(attempts[1]).toEqual({
      integrationName: "bedrock",
      name: "bedrock",
      configuration: { region: "eu-west-1", apiKey: "fixture-working", models: model },
    });
  } finally {
    client.setConfig(original);
  }
});
