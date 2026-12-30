import { afterEach, describe, expect, it, vi } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { canvasKeys } from "@/hooks/useCanvasData";
import { SetSigningSecretSection } from "./setSigningSecretSection";

vi.mock("@/hooks/useCanvasId", () => ({ useCanvasId: () => "canvas" }));

describe("Incident signing secret", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("updates the live webhook without reading, changing, or committing the draft", async () => {
    const requests: Request[] = [];
    vi.stubGlobal("fetch", async (input: string | URL | Request) => {
      const request = typeof input === "string" ? new Request(new URL(input, "http://localhost")) : new Request(input);
      requests.push(request);
      const headers = { "Content-Type": "application/json" };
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

    await waitFor(() => expect(screen.getByText(/Signing secret saved\. It is not stored/)).toBeInTheDocument());
    expect(requests.map((request) => request.method)).toEqual(["POST"]);
    expect(requests[0].url).toContain("setSecret");
  });
});
