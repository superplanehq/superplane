import { describe, expect, it } from "bun:test";

import type { FactoriesWorkOrder } from "@/api-client";
import automationIcon from "@/assets/icons/automation.svg";
import cursorIcon from "@/assets/icons/integrations/cursor.svg";
import dependabotIcon from "@/assets/icons/integrations/dependabot.svg";
import githubIcon from "@/assets/icons/integrations/github.svg";
import superplaneMark from "@/assets/superplane-mark.svg";

import { CREATED_MANUALLY } from "../pages/work-order-split-run/splitRunSource";
import {
  MANUAL_FILTER_VALUE,
  workOrderCardSource,
  workOrderCardSourceLabel,
  workOrderListSource,
} from "./workOrderCardSource";

const baseOrder: FactoriesWorkOrder = {
  id: "wo-1",
  number: "12",
  title: "Ship refund retries",
  state: "STATE_OPEN",
};

describe("workOrderCardSource", () => {
  it("returns the product logo for a manual task", () => {
    expect(workOrderCardSource(baseOrder)).toEqual({
      name: CREATED_MANUALLY,
      iconSrc: superplaneMark,
      iconAlt: "SuperPlane",
    });
  });

  it("carries the creator name from the order", () => {
    expect(
      workOrderCardSource({
        ...baseOrder,
        createdBy: { user: { id: "user-1", name: "Ada Lovelace" } },
      }),
    ).toEqual({
      name: CREATED_MANUALLY,
      iconSrc: superplaneMark,
      iconAlt: "SuperPlane",
      creatorName: "Ada Lovelace",
    });
  });

  it("omits creatorName when the order has no user name", () => {
    expect(
      workOrderCardSource({
        ...baseOrder,
        createdBy: { user: { id: "user-1" } },
      })?.creatorName,
    ).toBeUndefined();
  });

  it("names the automation that created the task", () => {
    expect(
      workOrderCardSource({
        ...baseOrder,
        createdBy: { automation: { appId: "canvas-eslint", appName: "ESLint AutoFix" } },
      }),
    ).toEqual({
      name: "ESLint AutoFix",
      iconSrc: automationIcon,
      iconAlt: "Automation",
    });
  });

  it("returns an intake source for a GitHub origin", () => {
    expect(
      workOrderCardSource({
        ...baseOrder,
        origin: { url: "https://github.com/acme/payments/issues/12", label: "acme/payments#12" },
      }),
    ).toEqual({
      name: "GitHub issues",
      iconSrc: githubIcon,
      iconAlt: "GitHub",
      ticket: { label: "acme/payments#12", href: "https://github.com/acme/payments/issues/12" },
    });
  });

  it("returns Dependabot alerts for a Dependabot alert origin", () => {
    const href = "https://github.com/acme/payments/security/dependabot?q=is:open+package:vitest+ecosystem:npm";
    expect(
      workOrderCardSource({
        ...baseOrder,
        title: "Fix Dependabot alerts for vitest (npm)",
        origin: { url: href, label: "Dependabot: vitest" },
      }),
    ).toEqual({
      name: "Dependabot alerts",
      iconSrc: dependabotIcon,
      iconAlt: "Dependabot",
      ticket: { label: "Dependabot: vitest", href },
    });
  });

  it("shows Grok Build on cards created by a legacy MCP client", () => {
    expect(
      workOrderCardSource({
        ...baseOrder,
        mcpClient: { id: "superplane-local", name: "Cursor" },
      }),
    ).toEqual({
      name: "Grok Build",
      iconSrc: cursorIcon,
      iconAlt: "Grok Build",
    });
  });

  it("keeps the SuperPlane mark for an unknown MCP client", () => {
    expect(
      workOrderCardSource({
        ...baseOrder,
        mcpClient: { id: "superplane-local", name: "Codex" },
      }),
    ).toEqual({
      name: "Codex",
      iconSrc: superplaneMark,
      iconAlt: "SuperPlane",
    });
  });
});

describe("workOrderListSource", () => {
  it("uses the manual sentinel for a hand-created task", () => {
    expect(workOrderListSource(baseOrder)).toEqual({
      id: MANUAL_FILTER_VALUE,
      label: CREATED_MANUALLY,
    });
  });

  it("uses the intake kind for a GitHub origin", () => {
    expect(
      workOrderListSource({
        ...baseOrder,
        origin: { url: "https://github.com/acme/payments/issues/12", label: "acme/payments#12" },
      }),
    ).toEqual({
      id: "github-issues",
      label: "GitHub issues",
    });
  });

  it("uses dependabot-alerts for a Dependabot alert origin", () => {
    expect(
      workOrderListSource({
        ...baseOrder,
        title: "Fix Dependabot alerts for vitest (npm)",
        origin: {
          url: "https://github.com/acme/payments/security/dependabot?q=is:open+package:vitest+ecosystem:npm",
          label: "Dependabot: vitest",
        },
      }),
    ).toEqual({
      id: "dependabot-alerts",
      label: "Dependabot alerts",
    });
  });

  it("keeps github-issues when an issue label mentions Dependabot", () => {
    expect(
      workOrderListSource({
        ...baseOrder,
        title: "Fix Dependabot alerts for vitest (npm)",
        origin: { url: "https://github.com/acme/payments/issues/12", label: "Dependabot: vitest" },
      }),
    ).toEqual({
      id: "github-issues",
      label: "GitHub issues",
    });
  });

  it("keeps the saved MCP filter ID when the product name changes", () => {
    expect(
      workOrderListSource({
        ...baseOrder,
        mcpClient: { id: "superplane-local", name: "Cursor" },
      }),
    ).toEqual({
      id: "mcp:Cursor",
      label: "Grok Build",
    });
  });
});

describe("workOrderCardSourceLabel", () => {
  it("names a manual source with the creator when present", () => {
    expect(
      workOrderCardSourceLabel({
        name: CREATED_MANUALLY,
        iconSrc: superplaneMark,
        iconAlt: "SuperPlane",
        creatorName: "Ada Lovelace",
      }),
    ).toBe("Created manually by Ada Lovelace");
  });

  it("falls back to Created manually when the creator is missing", () => {
    expect(
      workOrderCardSourceLabel({
        name: CREATED_MANUALLY,
        iconSrc: superplaneMark,
        iconAlt: "SuperPlane",
      }),
    ).toBe(CREATED_MANUALLY);
  });

  it("keeps intake labels unchanged", () => {
    expect(
      workOrderCardSourceLabel({
        name: "GitHub issues",
        iconSrc: githubIcon,
        iconAlt: "GitHub",
        ticket: { label: "acme/payments#12", href: "https://github.com/acme/payments/issues/12" },
      }),
    ).toBe("GitHub issues acme/payments#12");
  });
});
