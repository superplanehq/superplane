import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "bun:test";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { WorkspaceGitHubSyncSettingsRedirect } from "./FactorySettingsRedirects";

function Destination() {
  const location = useLocation();
  return <output>{`${location.pathname}${location.search}${location.hash}`}</output>;
}

describe("GitHub sync settings bookmarks", () => {
  it("opens the Agent sync section and preserves the query", async () => {
    render(
      <MemoryRouter initialEntries={["/org/workspaces/TEAM/settings/workspace/github-sync?source=github"]}>
        <Routes>
          <Route
            path="/:organizationId/workspaces/:factoryKey/settings/workspace/github-sync"
            element={<WorkspaceGitHubSyncSettingsRedirect />}
          />
          <Route path="/:organizationId/workspaces/:factoryKey/agent" element={<Destination />} />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByRole("status")).toHaveTextContent("/org/workspaces/team/agent?source=github#github-sync");
  });
});
