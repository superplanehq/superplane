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

  it("names the current provider when webhook setup is required and an earlier attempt failed", () => {
    render(
      <MemoryRouter>
        <FactoryConfigurationSyncError
          source={{
            enabled: true,
            status: "failed",
            webhookStatus: "missing",
            source: { provider: "bitbucket" },
            diagnosticAttempt: { source: { provider: "github" } },
          }}
          settingsUrl="/workspace/agent#github-sync"
        />
      </MemoryRouter>,
    );

    expect(screen.getByRole("heading", { name: "Bitbucket automatic sync is unavailable" })).toBeVisible();
    expect(screen.getByRole("link", { name: "Sync now" })).toHaveAttribute("href", "/workspace/agent#github-sync");
  });

  it.each([
    { currentProvider: "github", attemptSource: { provider: "bitbucket" }, expectedSource: "failed attempt" },
    { currentProvider: "bitbucket", attemptSource: undefined, expectedSource: "current" },
  ])("names the $expectedSource provider in the failure warning", ({ currentProvider, attemptSource }) => {
    render(
      <MemoryRouter>
        <FactoryConfigurationSyncError
          source={{
            enabled: true,
            status: "failed",
            webhookStatus: "ready",
            source: { provider: currentProvider },
            diagnosticAttempt: { source: attemptSource },
          }}
          settingsUrl="/workspace/agent#github-sync"
        />
      </MemoryRouter>,
    );

    expect(screen.getByRole("heading", { name: "Bitbucket configuration sync failed" })).toBeVisible();
    expect(screen.getByRole("link", { name: "View sync errors" })).toHaveAttribute(
      "href",
      "/workspace/agent#github-sync",
    );
  });
});
