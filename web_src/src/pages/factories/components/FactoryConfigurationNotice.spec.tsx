import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";

import type { FactoriesFactory } from "@/api-client";
import { FactoriesLayoutContext, type FactoriesLayoutContextValue } from "../layout/factoriesLayoutContext";
import { FactoryConfigurationNotice } from "./FactoryConfigurationNotice";

const syncedFactory: FactoriesFactory = {
  key: "TEAM",
  urlId: "k7m2xqab",
  configurationSource: {
    enabled: true,
    source: { repository: "acme/workspace", branch: "main" },
  },
};

const layoutContext: FactoriesLayoutContextValue = {
  organizationId: "context-org",
  factoryId: "context-factory",
  factoryKey: "CONTEXT",
  routeSegment: "context-p8n3yrbc",
  factory: syncedFactory,
  configurationSource: syncedFactory.configurationSource,
  factories: [syncedFactory],
  openCreateWorkOrder: () => {},
};

describe("FactoryConfigurationNotice", () => {
  it("shows the sync source on hover and opens sync settings on click", async () => {
    const user = userEvent.setup();
    render(
      <MemoryRouter>
        <Routes>
          <Route path="/" element={<FactoryConfigurationNotice organizationId="org" factory={syncedFactory} />} />
          <Route path="/org/workspaces/team-k7m2xqab/agent" element={<p>Sync settings</p>} />
        </Routes>
      </MemoryRouter>,
    );

    const badge = screen.getByRole("link", { name: "GitHub sync" });
    expect(badge).toHaveAttribute("href", "/org/workspaces/team-k7m2xqab/agent#github-sync");
    await user.hover(badge);
    expect(await screen.findByRole("tooltip")).toHaveTextContent(
      "This workspace is synced with acme/workspace - main.",
    );

    await user.click(badge);
    expect(await screen.findByText("Sync settings")).toBeVisible();
  });

  it.each<{
    name: string;
    organizationId?: string;
    factory?: FactoriesFactory;
    context: FactoriesLayoutContextValue | null;
    expectedUrl: string;
  }>([
    {
      name: "uses the layout organization and route with context only",
      context: layoutContext,
      expectedUrl: "/context-org/workspaces/context-p8n3yrbc/agent#github-sync",
    },
    {
      name: "prefers the explicit organization and layout route when inputs conflict",
      organizationId: "explicit-org",
      factory: syncedFactory,
      context: layoutContext,
      expectedUrl: "/explicit-org/workspaces/context-p8n3yrbc/agent#github-sync",
    },
    {
      name: "preserves an explicit empty organization instead of using context",
      organizationId: "",
      context: layoutContext,
      expectedUrl: "//workspaces/context-p8n3yrbc/agent#github-sync",
    },
    {
      name: "falls back to an empty organization and the workspace route without context",
      factory: syncedFactory,
      context: null,
      expectedUrl: "//workspaces/team-k7m2xqab/agent#github-sync",
    },
  ])("$name", ({ organizationId, factory, context, expectedUrl }) => {
    render(
      <MemoryRouter>
        <FactoriesLayoutContext.Provider value={context}>
          <FactoryConfigurationNotice organizationId={organizationId} factory={factory} />
        </FactoriesLayoutContext.Provider>
      </MemoryRouter>,
    );

    expect(screen.getByRole("link", { name: "GitHub sync" })).toHaveAttribute("href", expectedUrl);
  });

  it.each([
    { name: "without context", context: null },
    { name: "with enabled context sync", context: layoutContext },
  ])("hides disabled explicit sync $name", ({ context }) => {
    render(
      <MemoryRouter>
        <FactoriesLayoutContext.Provider value={context}>
          <FactoryConfigurationNotice factory={{ ...syncedFactory, configurationSource: { enabled: false } }} />
        </FactoriesLayoutContext.Provider>
      </MemoryRouter>,
    );

    expect(screen.queryByRole("link", { name: "GitHub sync" })).not.toBeInTheDocument();
  });
});
