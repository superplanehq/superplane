import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { FEATURE_WORKSPACE_SKILLS } from "@/lib/experimentalFeatures";
import { HEADER_MCP_RESOURCE, INLINE_SKILL, OAUTH_NOT_CONNECTED_RESOURCE } from "../__fixtures__/agentResourceFixtures";
import { PRIMARY_FACTORY_ID, PRIMARY_FACTORY_KEY } from "../__fixtures__/factoryPageResponses";
import { factoryAgentPath } from "../lib/factoryPagePaths";
import { disabledAgentResourceIds } from "./disabledAgentResourceIds";
import { PlanningReviewResourcesCard } from "./PlanningReviewResourcesCard";
import { FactorySettingsLayoutContext } from "./settings/factorySettingsLayoutContext";

const useFactoryAgentResources = vi.hoisted(() => vi.fn());
const useFactoryAgentResourceTools = vi.hoisted(() => vi.fn());
const useExperimentalFeature = vi.hoisted(() => vi.fn());

vi.mock("@/hooks/useFactoryAgentResources", () => ({
  useFactoryAgentResources,
  useFactoryAgentResourceTools,
}));

vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature,
}));

function renderCard(
  props: Partial<Parameters<typeof PlanningReviewResourcesCard>[0]> & {
    onDisabledIdsChange?: (ids: string[]) => void;
  } = {},
  yamlManaged = false,
) {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <FactorySettingsLayoutContext.Provider
          value={{
            organizationId: "org-1",
            factoryId: PRIMARY_FACTORY_ID,
            factory: { configurationSource: { enabled: yamlManaged } },
          }}
        >
          <PlanningReviewResourcesCard
            organizationId="org-1"
            factoryId={PRIMARY_FACTORY_ID}
            factoryKey={PRIMARY_FACTORY_KEY}
            disabledIds={[]}
            onDisabledIdsChange={props.onDisabledIdsChange ?? vi.fn()}
            {...props}
          />
        </FactorySettingsLayoutContext.Provider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("PlanningReviewResourcesCard", () => {
  it("saves resource and tool choices while YAML sync is enabled", async () => {
    const user = userEvent.setup();
    const onDisabledIdsChange = vi.fn();
    useFactoryAgentResourceTools.mockReturnValue({
      data: [{ name: "search", readOnly: true }],
      isLoading: false,
      isError: false,
    });
    const onDisabledToolsChange = vi.fn();
    renderCard({ onDisabledIdsChange, onDisabledToolsChange }, true);
    const resource = screen.getByTestId(`planning-review-resource-${HEADER_MCP_RESOURCE.id}`);
    expect(resource).toBeChecked();
    expect(resource).toBeEnabled();
    await user.click(screen.getByTestId(`planning-review-resource-${INLINE_SKILL.id}`));
    expect(onDisabledIdsChange).toHaveBeenCalledWith([INLINE_SKILL.id]);
    await user.click(screen.getByRole("button", { name: "Tools" }));
    await user.click(screen.getByTestId("mcp-tool-enabled-search"));
    expect(onDisabledToolsChange).toHaveBeenCalledWith({ [HEADER_MCP_RESOURCE.id!]: ["search"] });
    await user.click(resource);
    expect(onDisabledIdsChange).toHaveBeenLastCalledWith([HEADER_MCP_RESOURCE.id]);
  });
  beforeEach(() => {
    useExperimentalFeature.mockReturnValue({
      has: (feature: string) => feature === FEATURE_WORKSPACE_SKILLS,
      enabledExperimentalFeatures: [FEATURE_WORKSPACE_SKILLS],
      isLoading: false,
    });
    useFactoryAgentResourceTools.mockReturnValue({ data: [], isLoading: false, isError: false });
    useFactoryAgentResources.mockImplementation((_org: string, _factory: string, kind: string) => {
      if (kind === "KIND_SKILL") {
        return { data: [INLINE_SKILL], isLoading: false, isError: false };
      }
      return { data: [HEADER_MCP_RESOURCE], isLoading: false, isError: false };
    });
  });

  it("shows MCP servers when experimental features are off", () => {
    useExperimentalFeature.mockReturnValue({
      has: () => false,
      enabledExperimentalFeatures: [],
      isLoading: false,
    });
    renderCard();
    expect(screen.getByText("docs")).toBeInTheDocument();
    expect(screen.queryByText("Review copy")).not.toBeInTheDocument();
  });

  it("shows an empty callout with a settings link", () => {
    useFactoryAgentResources.mockReturnValue({ data: [], isLoading: false, isError: false });
    renderCard();

    expect(screen.getByTestId("planning-review-resources-empty-mcp")).toHaveTextContent(
      "Add MCP servers on the Agent page.",
    );
    expect(screen.getAllByTestId("planning-review-resources-settings")[0]).toHaveAttribute(
      "href",
      factoryAgentPath("org-1", PRIMARY_FACTORY_KEY),
    );
  });

  it("lists MCP servers and skills with a manage link", async () => {
    const user = userEvent.setup();
    const onDisabledIdsChange = vi.fn();
    renderCard({ onDisabledIdsChange });

    expect(screen.getByText("docs")).toBeInTheDocument();
    expect(screen.getByText("MCP server")).toBeInTheDocument();
    expect(screen.getByText("Review copy")).toBeInTheDocument();
    expect(screen.getByText("Review UI copy.")).toBeInTheDocument();
    expect(screen.getAllByTestId("planning-review-resources-manage")[0]).toHaveAttribute(
      "href",
      factoryAgentPath("org-1", PRIMARY_FACTORY_KEY),
    );

    await user.click(screen.getByTestId(`planning-review-resource-${HEADER_MCP_RESOURCE.id}`));
    expect(onDisabledIdsChange).toHaveBeenCalledWith([HEADER_MCP_RESOURCE.id]);
  });

  it("shows the enabled tool count on the collapsed MCP row", () => {
    useFactoryAgentResourceTools.mockReturnValue({
      data: [
        { name: "search", readOnly: true },
        { name: "list_issues", readOnly: true },
        { name: "create_issue", readOnly: false },
        { name: "update_issue", readOnly: false },
      ],
      isLoading: false,
      isError: false,
    });
    renderCard({
      disabledIds: [HEADER_MCP_RESOURCE.id!],
      disabledTools: { [HEADER_MCP_RESOURCE.id ?? ""]: ["create_issue"] },
    });

    expect(screen.getByTestId(`mcp-tools-count-${HEADER_MCP_RESOURCE.id}`)).toHaveTextContent("3/4");
  });

  it("includes a workspace-disabled tool in the count when an enable override is saved", () => {
    useFactoryAgentResources.mockImplementation((_org: string, _factory: string, kind: string) => ({
      data: kind === "KIND_MCP_SERVER" ? [{ ...HEADER_MCP_RESOURCE, disabledTools: ["search"] }] : [],
      isLoading: false,
      isError: false,
    }));
    useFactoryAgentResourceTools.mockReturnValue({
      data: [{ name: "search", readOnly: true }],
      isLoading: false,
      isError: false,
    });
    renderCard({ enabledTools: { [HEADER_MCP_RESOURCE.id!]: ["search"] } });

    expect(screen.getByTestId(`mcp-tools-count-${HEADER_MCP_RESOURCE.id}`)).toHaveTextContent("1/1");
  });

  it.each([
    { status: "loading", data: [{ name: "search" }], isLoading: true, isError: false },
    { status: "error", data: [{ name: "search" }], isLoading: false, isError: true },
    { status: "empty", data: [], isLoading: false, isError: false },
  ])("hides the count but lets users open and close the $status tools panel", async ({ status, ...query }) => {
    const user = userEvent.setup();
    useFactoryAgentResourceTools.mockReturnValue(query);
    renderCard();

    expect(screen.queryByTestId(`mcp-tools-count-${HEADER_MCP_RESOURCE.id}`)).not.toBeInTheDocument();
    const button = screen.getByRole("button", { name: "Tools" });
    await user.click(button);
    expect(screen.getByTestId(`mcp-tools-${status}`)).toBeInTheDocument();
    await user.click(button);
    expect(screen.queryByTestId(`mcp-tools-${status}`)).not.toBeInTheDocument();
  });

  it("hides the count and tool controls for a disconnected MCP server with cached tools", () => {
    useFactoryAgentResources.mockImplementation((_org: string, _factory: string, kind: string) => ({
      data: kind === "KIND_MCP_SERVER" ? [OAUTH_NOT_CONNECTED_RESOURCE] : [],
      isLoading: false,
      isError: false,
    }));
    useFactoryAgentResourceTools.mockReturnValue({
      data: [{ name: "search" }],
      isLoading: false,
      isError: false,
    });
    renderCard();

    expect(screen.getByTestId(`planning-review-resource-${OAUTH_NOT_CONNECTED_RESOURCE.id}`)).toBeInTheDocument();
    expect(screen.queryByTestId(`mcp-tools-count-${OAUTH_NOT_CONNECTED_RESOURCE.id}`)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Tools" })).not.toBeInTheDocument();
  });

  it("keeps a workspace-disabled resource listed and locked", () => {
    useFactoryAgentResources.mockImplementation((_org: string, _factory: string, kind: string) => {
      if (kind === "KIND_SKILL") {
        return { data: [], isLoading: false, isError: false };
      }
      return { data: [{ ...HEADER_MCP_RESOURCE, enabled: false }], isLoading: false, isError: false };
    });
    useFactoryAgentResourceTools.mockReturnValue({ data: [{ name: "search" }], isLoading: false, isError: false });
    renderCard();

    expect(screen.getByText("Off for the workspace.")).toBeInTheDocument();
    const toggle = screen.getByTestId(`planning-review-resource-${HEADER_MCP_RESOURCE.id}`);
    expect(toggle).not.toBeChecked();
    expect(toggle).toBeDisabled();
    expect(screen.queryByTestId(`mcp-tools-count-${HEADER_MCP_RESOURCE.id}`)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Tools" })).not.toBeInTheDocument();
  });

  it("keeps system skills enabled even with a saved disabled ID", async () => {
    const user = userEvent.setup();
    const onDisabledIdsChange = vi.fn();
    useFactoryAgentResources.mockImplementation((_org: string, _factory: string, kind: string) => ({
      data: kind === "KIND_SKILL" ? [{ ...INLINE_SKILL, systemSkill: { templateId: "review-copy", version: 1 } }] : [],
      isLoading: false,
      isError: false,
    }));
    renderCard({ disabledIds: [INLINE_SKILL.id!], onDisabledIdsChange });
    const toggle = screen.getByTestId(`planning-review-resource-${INLINE_SKILL.id}`);
    expect(toggle).toBeChecked();
    expect(toggle).toBeDisabled();
    await user.click(toggle);
    expect(onDisabledIdsChange).not.toHaveBeenCalled();
  });

  it("lets an automation turn a workspace-disabled tool on", async () => {
    const user = userEvent.setup();
    const onEnabledToolsChange = vi.fn();
    useFactoryAgentResources.mockImplementation((_org: string, _factory: string, kind: string) => {
      if (kind === "KIND_SKILL") {
        return { data: [], isLoading: false, isError: false };
      }
      return {
        data: [{ ...HEADER_MCP_RESOURCE, disabledTools: ["create_issue"] }],
        isLoading: false,
        isError: false,
      };
    });
    useFactoryAgentResourceTools.mockReturnValue({
      data: [
        { name: "search", readOnly: true },
        { name: "create_issue", readOnly: false },
      ],
      isLoading: false,
      isError: false,
    });
    renderCard({ onEnabledToolsChange });

    expect(screen.getByTestId(`mcp-tools-count-${HEADER_MCP_RESOURCE.id}`)).toHaveTextContent("1/2");
    await user.click(screen.getByRole("button", { name: "Tools" }));
    const toggle = screen.getByTestId("mcp-tool-enabled-create_issue");
    expect(toggle).toBeEnabled();
    expect(toggle).not.toBeChecked();
    await user.click(toggle);
    expect(onEnabledToolsChange).toHaveBeenCalledWith({
      [HEADER_MCP_RESOURCE.id ?? ""]: ["create_issue"],
    });
  });

  it("removes the automation disable when a workspace-disabled tool is turned on", async () => {
    const user = userEvent.setup();
    const onEnabledToolsChange = vi.fn();
    const onDisabledToolsChange = vi.fn();
    useFactoryAgentResources.mockImplementation((_org: string, _factory: string, kind: string) => {
      if (kind === "KIND_SKILL") {
        return { data: [], isLoading: false, isError: false };
      }
      return {
        data: [{ ...HEADER_MCP_RESOURCE, disabledTools: ["create_issue"] }],
        isLoading: false,
        isError: false,
      };
    });
    useFactoryAgentResourceTools.mockReturnValue({
      data: [
        { name: "search", readOnly: true },
        { name: "create_issue", readOnly: false },
      ],
      isLoading: false,
      isError: false,
    });
    renderCard({
      onEnabledToolsChange,
      onDisabledToolsChange,
      disabledTools: { [HEADER_MCP_RESOURCE.id ?? ""]: ["create_issue"] },
    });

    await user.click(screen.getByRole("button", { name: "Tools" }));
    await user.click(screen.getByTestId("mcp-tool-enabled-create_issue"));
    expect(onEnabledToolsChange).toHaveBeenCalledWith({
      [HEADER_MCP_RESOURCE.id ?? ""]: ["create_issue"],
    });
    expect(onDisabledToolsChange).toHaveBeenCalledWith({});
  });
});

describe("disabledAgentResourceIds", () => {
  it("reads string ids and ignores other values", () => {
    expect(disabledAgentResourceIds(undefined)).toEqual([]);
    expect(
      disabledAgentResourceIds({
        disabledAgentResourceIds: [HEADER_MCP_RESOURCE.id ?? "", 1, ""],
      }),
    ).toEqual([HEADER_MCP_RESOURCE.id]);
  });
});
