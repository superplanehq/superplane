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
  const repositoryField = screen.getByLabelText("GitHub repository");
  await user.clear(repositoryField);
  await user.type(repositoryField, repository);
  await user.type(screen.getByLabelText("Reviewed commit SHA"), sha);
  await user.click(screen.getByRole("button", { name: "Register repository" }));
  expect(await screen.findByText(templates[0].handle)).toBeInTheDocument();
  expect(screen.getByText(templates[1].handle)).toBeInTheDocument();
  expect(screen.getByText(sha)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Withdraw repository" }));
  await waitFor(() => expect(screen.queryByText(templates[0].handle)).not.toBeInTheDocument());
  expect(screen.queryByText(templates[1].handle)).not.toBeInTheDocument();
});

it("replaces the standard library templates and commit SHA after a successful refresh", async () => {
  const repository = "superplanehq/stdlib";
  const sha = "a".repeat(40);
  const latestSHA = "b".repeat(40);
  const oldTemplate = { handle: "@superplanehq/audit", repository, sha };
  const newTemplate = { handle: "@superplanehq/review", repository, sha: latestSHA };
  const otherTemplate = { handle: "@example/check", repository: "example/catalog", sha: "c".repeat(40) };
  let refreshAttempts = 0;

  client.setConfig({
    baseUrl: "https://example.test",
    fetch: async (input: RequestInfo | URL) => {
      const request = input as Request;
      if (request.method === "GET") return Response.json({ templates: [oldTemplate, otherTemplate] });

      expect(request.method).toBe("POST");
      expect(new URL(request.url).pathname).toBe("/admin/api/installation/workspace-templates:refresh-stdlib");
      expect(await request.json()).toEqual({ expectedSha: sha });
      refreshAttempts++;
      if (refreshAttempts === 1) {
        return Response.json({ code: 14, message: "GitHub is unavailable." }, { status: 503 });
      }
      return Response.json({ templates: [newTemplate] });
    },
  });
  const user = userEvent.setup();
  render(<WorkspaceTemplates />);

  expect(await screen.findByText(oldTemplate.handle)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Refresh templates" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("GitHub is unavailable.");
  expect(screen.getByText(sha)).toBeInTheDocument();
  expect(screen.getByText(oldTemplate.handle)).toBeInTheDocument();

  await user.click(screen.getByRole("button", { name: "Refresh templates" }));
  expect(await screen.findByText(newTemplate.handle)).toBeInTheDocument();
  expect(screen.getByText(latestSHA)).toBeInTheDocument();
  expect(screen.getByText(otherTemplate.handle)).toBeInTheDocument();
  expect(screen.queryByText(oldTemplate.handle)).not.toBeInTheDocument();
  expect(screen.queryByText(sha)).not.toBeInTheDocument();
});
