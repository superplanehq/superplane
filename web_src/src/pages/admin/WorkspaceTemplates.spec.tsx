import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "bun:test";
import { client } from "@/api-client/client.gen";
import { WorkspaceTemplates } from "./WorkspaceTemplates";

const previous = client.getConfig();
afterEach(() => {
  client.setConfig({ ...previous, baseUrl: previous.baseUrl, fetch: previous.fetch });
});

it("registers the reviewed SHA and withdraws every handle from its repository", async () => {
  const repository = "example/catalog";
  const sha = "a".repeat(40);
  const templates = ["audit", "review"].map((name) => ({
    handle: `@example/${name}`,
    manifestPath: `${name}.yml`,
    repository,
    sha,
  }));
  const fetch = vi.fn(async (input: RequestInfo | URL) => {
    const request = input as Request;
    if (request.method === "GET") return Response.json({ templates: [] });
    if (request.method === "POST") {
      expect(await request.json()).toEqual({ repository, sha });
      return Response.json({ templates });
    }
    expect(request.method).toBe("DELETE");
    expect(new URL(request.url).pathname).toBe("/admin/api/installation/workspace-templates/example/catalog");
    return Response.json({});
  });
  client.setConfig({ baseUrl: "https://example.test", fetch });
  const user = userEvent.setup();
  render(<WorkspaceTemplates />);
  await user.type(screen.getByLabelText("GitHub repository"), repository);
  await user.type(screen.getByLabelText("Reviewed commit SHA"), sha);
  await user.click(screen.getByRole("button", { name: "Register repository" }));
  expect(await screen.findByText(templates[0].handle)).toBeInTheDocument();
  expect(screen.getByText(templates[1].handle)).toBeInTheDocument();
  expect(screen.getByText(sha)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Withdraw repository" }));
  await waitFor(() => expect(screen.queryByText(templates[0].handle)).not.toBeInTheDocument());
  expect(screen.queryByText(templates[1].handle)).not.toBeInTheDocument();
});
