import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "bun:test";
import { MemoryRouter } from "react-router";
import type { FactoryConfigurationSourceState } from "../lib/factoryConfigurationSource";
import { FactoryConfigurationSyncError } from "./FactoryConfigurationSyncError";

describe("workspace automatic sync warning", () => {
  for (const webhookStatus of ["missing", "failed", "pending"]) {
    it(`offers setup recovery for ${webhookStatus} registration after YAML sync succeeds`, () => {
      const source: FactoryConfigurationSourceState = {
        enabled: true,
        status: "successful",
        webhookStatus,
        source: { provider: "bitbucket" },
        webhookError: webhookStatus === "missing" ? "" : "Bitbucket denied webhook setup.",
      };
      const view = render(
        <MemoryRouter>
          <FactoryConfigurationSyncError source={source} settingsUrl="/workspace/agent#github-sync" />
        </MemoryRouter>,
      );
      expect(screen.getByRole("alert")).toBeVisible();
      expect(screen.getByRole("alert")).toHaveTextContent("Bitbucket automatic sync is unavailable");
      expect(screen.getByRole("alert")).toHaveTextContent("Select Sync now in Repository sync settings");
      expect(screen.getByRole("link", { name: "Sync now" })).toHaveAttribute("href", "/workspace/agent#github-sync");
      view.rerender(
        <MemoryRouter>
          <FactoryConfigurationSyncError
            source={{ ...source, webhookStatus: "ready", webhookError: "" }}
            settingsUrl="/workspace/agent#github-sync"
          />
        </MemoryRouter>,
      );
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
  }

  it("names the failed attempt provider after the configuration source changes", () => {
    render(
      <MemoryRouter>
        <FactoryConfigurationSyncError
          source={{
            enabled: true,
            status: "failed",
            webhookStatus: "ready",
            source: { provider: "github" },
            diagnosticAttempt: { source: { provider: "bitbucket" } },
          }}
          settingsUrl="/workspace/agent#github-sync"
        />
      </MemoryRouter>,
    );

    expect(screen.getByRole("alert")).toHaveTextContent("Bitbucket configuration sync failed");
    expect(screen.getByRole("link", { name: "View sync errors" })).toHaveAttribute(
      "href",
      "/workspace/agent#github-sync",
    );
  });
});
