import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, spyOn } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";

import { FactoryConfigurationNotice, FactoryConfigurationReadOnlyTooltip } from "./FactoryConfigurationNotice";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui/dropdownMenu";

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
    expect(screen.getByRole("tooltip")).toHaveTextContent(
      "YAML manages these settings. Edit the YAML file in GitHub to change them.",
    );

    await user.click(badge);
    expect(await screen.findByText("Sync settings")).toBeVisible();
  });

  it("explains locked controls without showing a message over labels, whitespace, or enabled actions", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesLayoutContext.Provider
        value={{
          organizationId: "org",
          factoryId: "factory",
          factoryKey: "team",
          factory: null,
          factories: [],
          configurationSource: { enabled: true },
          openCreateWorkOrder: () => {},
        }}
      >
        <FactoryConfigurationReadOnlyTooltip>
          <section aria-label="Automation settings" data-testid="settings-space">
            <label htmlFor="locked-name">Automation name</label>
            <Input id="locked-name" value="Implement" disabled />
            <Switch aria-label="Enabled" checked disabled />
            <fieldset disabled>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button>
                    <span>Choose option</span>
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent>
                  <DropdownMenuItem>Option one</DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </fieldset>
            <Button>Try again</Button>
          </section>
        </FactoryConfigurationReadOnlyTooltip>
      </FactoriesLayoutContext.Provider>,
    );

    await user.hover(screen.getByText("Automation name"));
    expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
    const space = screen.getByTestId("settings-space");
    const name = screen.getByLabelText("Automation name");
    const measureName = spyOn(name, "getBoundingClientRect");
    await user.hover(space);
    expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
    expect(measureName).not.toHaveBeenCalled();
    await user.hover(name);
    expect(await screen.findByRole("tooltip")).toHaveTextContent("YAML manages these settings.");
    measureName.mockClear();
    fireEvent.pointerMove(name, { clientX: 10, clientY: 5 });
    expect(measureName).not.toHaveBeenCalled();
    await user.hover(screen.getByRole("switch", { name: "Enabled" }));
    expect(await screen.findByRole("tooltip")).toHaveTextContent("YAML manages these settings.");
    const option = screen.getByText("Choose option");
    await user.hover(option);
    expect(await screen.findByRole("tooltip")).toHaveTextContent("YAML manages these settings.");
    fireEvent.pointerDown(option, { button: 0, ctrlKey: false });
    expect(screen.queryAllByRole("menu")).toHaveLength(0);
    await user.hover(screen.getByRole("button", { name: "Try again" }));
    expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
  });
});
