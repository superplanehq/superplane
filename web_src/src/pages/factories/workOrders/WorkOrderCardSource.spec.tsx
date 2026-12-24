import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import type { ComponentProps } from "react";
import { describe, expect, it, vi } from "bun:test";

import * as apiClient from "@/api-client";
import type { FactoriesFactory, FactoriesFactoryLine, FactoriesWorkOrder } from "@/api-client";
import automationIcon from "@/assets/icons/automation.svg";
import cursorIcon from "@/assets/icons/integrations/cursor.svg";
import datadogIcon from "@/assets/icons/integrations/datadog.svg";
import jiraIcon from "@/assets/icons/integrations/jira.svg";
import sentryIcon from "@/assets/icons/integrations/sentry.svg";
import superplaneMark from "@/assets/superplane-mark.svg";

import { buildWorkOrderListEntry } from "../lib/workOrderListModel";
import { CUSTOM_AUTOMATION_TEMPLATE_ID } from "../lib/customAutomation";
import { StageRunsContext, type StageRunsContextValue } from "../pages/stageRuns/stageRunsContext";
import { WorkOrderCard } from "./WorkOrderCard";

const factory: FactoriesFactory = { id: "factory-1", name: "Refunds", key: "RF" };

const baseOrder: FactoriesWorkOrder = {
  id: "wo-1",
  number: "12",
  title: "Ship refund retries",
  state: "STATE_OPEN",
  createdAt: "2024-06-01T00:00:00Z",
  updatedAt: "2024-06-02T00:00:00Z",
  lineDispatches: [],
  assignees: [],
};

const cardProps = {
  organizationId: "org-1",
  factoryKey: "RF",
  factoryLines: [{ id: "line-a", name: "hotfix" }] as FactoriesFactoryLine[],
  canDispatch: true,
  canAssign: true,
  dispatchingOrderIds: new Set<string>(),
  isAssigneesSaving: false,
  onDispatch: vi.fn(),
  onAssigneesSave: vi.fn(),
  onOpen: vi.fn(),
};

function renderCard(order: FactoriesWorkOrder, props: Partial<ComponentProps<typeof WorkOrderCard>> = {}) {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <WorkOrderCard entry={buildWorkOrderListEntry(order, factory)} {...cardProps} {...props} />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("WorkOrderCard source icon", () => {
  it.each(["shield", "sparkles"])("shows the creator's %s icon on a recognized origin link", async (icon) => {
    const href = "https://github.com/acme/payments/issues/12";
    const describeAutomation = vi.spyOn(apiClient, "factoriesDescribeFactoryCustomAutomation").mockResolvedValue({
      data: { customAutomation: { settings: { icon } } },
      request: new Request("http://localhost/automation"),
      response: new Response(),
    });

    try {
      renderCard(
        {
          ...baseOrder,
          origin: { url: href, label: "acme/payments#12" },
          createdBy: {
            automation: { appId: "audit", appName: "Security audit", templateId: CUSTOM_AUTOMATION_TEMPLATE_ID },
          },
        },
        { factoryId: factory.id },
      );

      const source = screen.getByRole("link", { name: "GitHub issues acme/payments#12" });
      await waitFor(() => expect(source.querySelector(`svg.lucide-${icon}`)).toBeInTheDocument());
      expect(source).toHaveAttribute("href", href);
      expect(describeAutomation).toHaveBeenCalledWith(
        expect.objectContaining({
          headers: { "x-organization-id": cardProps.organizationId },
          path: { factoryId: factory.id, automationId: "audit" },
        }),
      );
    } finally {
      describeAutomation.mockRestore();
    }
  });

  it("shows the automation sparkle for an SDK task and preserves its origin link", () => {
    renderCard({
      ...baseOrder,
      origin: { url: "https://example.com/superplane/javascript-sdk-demo", label: "SDK demo" },
      sourceRunId: "sdk-run",
      createdBy: {
        automation: { appId: "sdk-create", appName: "SDK - Create a task", templateId: CUSTOM_AUTOMATION_TEMPLATE_ID },
      },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon).toHaveAttribute("href", "https://example.com/superplane/javascript-sdk-demo");
    expect(icon.getAttribute("aria-label")).toBe("SDK - Create a task SDK demo");
    expect(icon.querySelector("img")?.getAttribute("src")).toBe(automationIcon);
    expect(icon.querySelector("img")?.className).toContain("dark:invert");
  });

  it("links a GitHub origin to the ticket URL", () => {
    renderCard({
      ...baseOrder,
      origin: { url: "https://github.com/acme/payments/issues/12", label: "acme/payments#12" },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon).toHaveAttribute("href", "https://github.com/acme/payments/issues/12");
    expect(icon).toHaveAttribute("target", "_blank");
    expect(icon).toHaveAttribute("rel", "noopener noreferrer");
    expect(icon).toHaveAttribute("aria-label", "GitHub issues acme/payments#12");
    expect(icon.className).toContain("size-3.5");
    expect(icon.querySelector("img")?.className).toContain("size-3");
  });

  it("shows the Jira icon for a Jira origin URL", () => {
    renderCard({
      ...baseOrder,
      origin: { url: "https://acme.atlassian.net/browse/DEV-3", label: "DEV-3" },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon.querySelector("img")).toHaveAttribute("src", jiraIcon);
    expect(icon).toHaveAttribute("href", "https://acme.atlassian.net/browse/DEV-3");
    expect(icon).toHaveAttribute("aria-label", "Jira issues DEV-3");
  });

  it("shows a Sentry icon without a link when only automation is present", () => {
    renderCard({
      ...baseOrder,
      createdBy: { automation: { appId: "sentry-intake", appName: "Sentry" } },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon.tagName).toBe("SPAN");
    expect(icon).not.toHaveAttribute("href");
    expect(icon.querySelector("img")).toHaveAttribute("src", sentryIcon);
    expect(icon.querySelector("img")?.className).toContain("dark:brightness-0");
    expect(icon.querySelector("img")?.className).toContain("dark:invert");
    expect(icon).toHaveAttribute("aria-label", "Sentry exceptions");
  });

  it("keeps the Sentry chip after the intake is gone", () => {
    renderCard({
      ...baseOrder,
      origin: { url: "https://acme.sentry.io/issues/1", label: "ISSUE-1" },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon).toHaveAttribute("href", "https://acme.sentry.io/issues/1");
    expect(icon.querySelector("img")).toHaveAttribute("src", sentryIcon);
    expect(icon).toHaveAttribute("aria-label", "Sentry exceptions ISSUE-1");
  });

  it("shows the Datadog icon for a Datadog Error Tracking origin", () => {
    const href = "https://app.datadoghq.eu/error-tracking/issue/da226b38-baac-11f1-bad1-da7ad0900005";
    renderCard({
      ...baseOrder,
      origin: { url: href, label: "da226b38-baac-11f1-bad1-da7ad0900005" },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon).toHaveAttribute("href", href);
    expect(icon.querySelector("img")).toHaveAttribute("src", datadogIcon);
    expect(icon).toHaveAttribute("aria-label", "Datadog errors da226b38-baac-11f1-bad1-da7ad0900005");
  });

  it("shows the Datadog icon when only the Datadog automation is present", () => {
    renderCard({
      ...baseOrder,
      createdBy: { automation: { appId: "datadog-intake", appName: "Datadog" } },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon.tagName).toBe("SPAN");
    expect(icon.querySelector("img")).toHaveAttribute("src", datadogIcon);
    expect(icon).toHaveAttribute("aria-label", "Datadog errors");
  });

  it("renders a SuperPlane source mark for a manual task", () => {
    renderCard({ ...baseOrder, state: "STATE_DRAFT" });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon.tagName).toBe("SPAN");
    expect(icon).not.toHaveAttribute("href");
    expect(icon.querySelector("img")).toHaveAttribute("src", superplaneMark);
    expect(icon).toHaveAttribute("aria-label", "Created manually");
  });

  it("renders the Grok Build logo for a legacy MCP task", () => {
    renderCard({
      ...baseOrder,
      mcpClient: { id: "superplane-local", name: "Cursor" },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon.tagName).toBe("SPAN");
    expect(icon).not.toHaveAttribute("href");
    expect(icon.querySelector("img")).toHaveAttribute("src", cursorIcon);
    expect(icon.querySelector("img")?.className).toContain("object-contain");
    expect(icon.querySelector("img")?.className).not.toContain("dark:invert");
    expect(icon).toHaveAttribute("aria-label", "Grok Build");
  });

  it("keeps the SuperPlane mark for an unknown MCP client", () => {
    renderCard({
      ...baseOrder,
      mcpClient: { id: "superplane-local", name: "OpenCode" },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon.tagName).toBe("SPAN");
    expect(icon.querySelector("img")).toHaveAttribute("src", superplaneMark);
    expect(icon.querySelector("img")?.className).toContain("dark:invert");
    expect(icon).toHaveAttribute("aria-label", "OpenCode");
  });

  it("names the creator on a manual source mark", () => {
    renderCard({
      ...baseOrder,
      createdBy: { user: { id: "user-1", name: "Ada Lovelace" } },
    });

    const icon = screen.getByTestId("work-order-card-source-wo-1");
    expect(icon.tagName).toBe("SPAN");
    expect(icon).toHaveAttribute("aria-label", "Created manually by Ada Lovelace");
  });

  it("does not open the task when the source icon is clicked", async () => {
    const onOpen = vi.fn();
    renderCard(
      {
        ...baseOrder,
        origin: { url: "https://github.com/acme/payments/issues/12", label: "acme/payments#12" },
      },
      { onOpen },
    );

    await userEvent.click(screen.getByTestId("work-order-card-source-wo-1"));

    expect(onOpen).not.toHaveBeenCalled();
  });

  it("places the source icon in the footer leading cluster", () => {
    renderCard({
      ...baseOrder,
      id: "wo-draft",
      state: "STATE_DRAFT",
      origin: { url: "https://github.com/acme/payments/issues/12", label: "acme/payments#12" },
    });

    const source = screen.getByTestId("work-order-card-source-wo-draft");
    const footerLeading = screen.getByTestId("work-order-card-footer-leading-wo-draft");
    const title = screen.getByText("Ship refund retries");
    const titleRow = title.parentElement;

    expect(footerLeading.contains(source)).toBe(true);
    expect(titleRow?.contains(source)).toBe(false);
  });

  it("names the board run that just created the task", () => {
    const board = { newTasks: { "wo-1": "ESLint AutoFix" } } as unknown as StageRunsContextValue;
    render(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <StageRunsContext.Provider value={board}>
            <WorkOrderCard entry={buildWorkOrderListEntry(baseOrder, factory)} {...cardProps} />
          </StageRunsContext.Provider>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(screen.getByTestId("work-order-card-footer-leading-wo-1")).toHaveTextContent(/^ESLint AutoFix · /);
  });
});
