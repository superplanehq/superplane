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
        webhookError: webhookStatus === "missing" ? "" : "GitHub denied webhook setup.",
      };
      const view = render(
        <MemoryRouter>
          <FactoryConfigurationSyncError source={source} settingsUrl="/workspace/agent#github-sync" />
        </MemoryRouter>,
      );
      expect(screen.getByRole("alert")).toBeVisible();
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
});
