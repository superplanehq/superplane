import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";

import { FactoryConfigurationNotice } from "./FactoryConfigurationNotice";

describe("FactoryConfigurationNotice", () => {
  it("shows the sync source on hover and opens sync settings on click", async () => {
    const user = userEvent.setup();
    render(
      <MemoryRouter>
        <Routes>
          <Route
            path="/"
            element={
              <FactoryConfigurationNotice
                organizationId="org"
                factory={{
                  key: "TEAM",
                  urlId: "k7m2xqab",
                  configurationSource: {
                    enabled: true,
                    source: { repository: "acme/workspace", branch: "main" },
                  },
                }}
              />
            }
          />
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
});
