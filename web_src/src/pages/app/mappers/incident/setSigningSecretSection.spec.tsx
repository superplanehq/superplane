import { afterEach, describe, expect, it, vi } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { canvasKeys } from "@/hooks/useCanvasData";
import { dematerializeCanvasSpec } from "../../lib/workflow-spec-files";
import { SetSigningSecretSection } from "./setSigningSecretSection";

vi.mock("@/hooks/useCanvasId", () => ({ useCanvasId: () => "canvas" }));

describe("Incident signing secret", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("stages the flag with the same draft revision and preserves another node's saved value", async () => {
    const marker = { "$superplane.keep": "field:opaque" };
    const requests: Request[] = [];
    const otherConfiguration = { value: marker, key: "staged-key" };
    const draft = {
      apiVersion: "v1",
      kind: "Canvas",
      metadata: { name: "Canvas" },
      spec: {
        nodes: [
          { id: "incident", configuration: { signingSecretConfigured: false } },
          { id: "other", configuration: otherConfiguration },
        ],
        edges: [],
      },
    };
    vi.stubGlobal("fetch", async (input: string | URL | Request) => {
      const request = typeof input === "string" ? new Request(new URL(input, "http://localhost")) : new Request(input);
      requests.push(request);
      const headers = { "Content-Type": "application/json", "X-Canvas-Draft-Revision": "current-revision" };
      if (request.url.includes("file?")) return new Response(JSON.stringify(draft), { headers });
      if (request.url.includes("setSecret"))
        return new Response('{"result":{"signingSecretConfigured":true}}', { headers });
      return new Response("{}", { headers });
    });
    const client = new QueryClient();
    client.setQueryData(canvasKeys.detail("org", "canvas"), { metadata: { name: "Canvas" } });
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={["/org?version=live"]}>
          <Routes>
            <Route path="/:organizationId" element={<SetSigningSecretSection nodeId="incident" />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    fireEvent.change(screen.getByLabelText("Webhook signing secret"), { target: { value: "dummy-input" } });
    fireEvent.click(screen.getByRole("button", { name: "Set signing secret" }));

    await waitFor(() => expect(requests.some((request) => request.url.includes("staging/commit"))).toBe(true));
    const save = requests.find((request) => request.method === "PUT");
    expect(save).toBeDefined();
    const payload = await save!.json();
    expect(payload.expectedCanvasRevision).toBe("current-revision");
    const content = atob(payload.operations[0].content);
    expect(content).not.toContain("dummy-input");
    expect(dematerializeCanvasSpec(content)?.nodes?.map((node) => node.configuration)).toEqual([
      { signingSecretConfigured: true },
      otherConfiguration,
    ]);
  });
});
