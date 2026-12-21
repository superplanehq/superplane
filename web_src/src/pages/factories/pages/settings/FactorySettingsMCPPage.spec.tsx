import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, describe, expect, it, vi } from "bun:test";

import type { FactoriesFactoryAgentResource } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { FEATURE_SUPERPLANE_MCP_SERVER, FEATURE_WORKSPACE_SKILLS } from "@/lib/experimentalFeatures";
import {
  HEADER_MCP_RESOURCE,
  OAUTH_CONNECTED_RESOURCE,
  OAUTH_NEEDS_RECONNECT_RESOURCE,
  OAUTH_NOT_CONNECTED_RESOURCE,
  OAUTH_VENDOR_REJECTED_RESOURCE,
} from "../../__fixtures__/agentResourceFixtures";
import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import {
  defaultFactoriesFixture,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
} from "../../__fixtures__/factoryPageResponses";
import { renderSuperplaneMcpServer } from "./FactorySettingsMCPPage.spec.fixtures";

const agentPath = `workspaces/${PRIMARY_FACTORY_KEY}/agent`;
const settingsAgentPath = `workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/agent`;
const mcpConfigurePath = `workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/mcp`;
const agentPageFeatures = [FEATURE_WORKSPACE_SKILLS];

function renderMCPConnection(resource: FactoriesFactoryAgentResource) {
  render(
    <FactoriesHarness
      pathSuffix={`${mcpConfigurePath}/${resource.id}`}
      factoriesFixture={{
        ...defaultFactoriesFixture,
        agentResourcesByFactoryId: { [PRIMARY_FACTORY_ID]: [resource] },
      }}
      experimentalFeatures={agentPageFeatures}
    />,
  );

  return screen.findByTestId("workspace-page-header-subtitle", {}, { timeout: 8000 });
}

describe("FactorySettingsMCPPage", () => {
  beforeAll(() => {
    client.setConfig({ baseUrl: "http://localhost" });
    Element.prototype.scrollIntoView ??= vi.fn();
  });

  it("shows the Agent rail when workspace features are off", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/general`}
        factoriesFixture={defaultFactoriesFixture}
      />,
    );

    const sidebar = await screen.findByTestId("factory-settings-sidebar", {}, { timeout: 8000 });
    expect(within(sidebar).queryByTestId("factory-settings-nav-workspace-agent")).not.toBeInTheDocument();
    expect(screen.getByTestId("factories-nav-agent")).toHaveAttribute("aria-label", "Agent");
    expect(within(sidebar).getByTestId("factory-settings-nav-workspace-superplane-mcp-server")).toHaveTextContent(
      "MCP Server",
    );
  }, 10000);

  it("shows the Agent rail when the user can update factories", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/general`}
        factoriesFixture={defaultFactoriesFixture}
      />,
    );

    const sidebar = await screen.findByTestId("factory-settings-sidebar", {}, { timeout: 8000 });
    expect(within(sidebar).queryByTestId("factory-settings-nav-workspace-agent")).not.toBeInTheDocument();
    expect(screen.getByTestId("factories-nav-agent")).toHaveAttribute("aria-label", "Agent");
    expect(within(sidebar).getByTestId("factory-settings-nav-workspace-superplane-mcp-server")).toHaveTextContent(
      "MCP Server",
    );
  }, 10000);

  it("shows the Agent rail when only skills is on", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/general`}
        factoriesFixture={defaultFactoriesFixture}
        experimentalFeatures={[FEATURE_WORKSPACE_SKILLS]}
      />,
    );

    await screen.findByTestId("factory-settings-sidebar", {}, { timeout: 8000 });
    expect(screen.getByTestId("factories-nav-agent")).toHaveAttribute("aria-label", "Agent");
  }, 10000);

  it("opens Agent and MCP servers when experimental flags are off", async () => {
    render(<FactoriesHarness pathSuffix={settingsAgentPath} factoriesFixture={defaultFactoriesFixture} />);

    expect(await screen.findByTestId("factory-settings-agent", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(await screen.findByTestId("agent-resources-connections-empty")).toBeInTheDocument();
    expect(await screen.findByTestId("agent-setup-steps")).toBeInTheDocument();
    expect(await screen.findByTestId("agent-cross-repo")).toBeInTheDocument();
    expect(screen.queryByTestId("factory-settings-skills")).not.toBeInTheDocument();
  }, 10000);

  it("redirects the legacy agent-resources route to MCP", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/agent-resources`}
        factoriesFixture={defaultFactoriesFixture}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(await screen.findByTestId("factory-settings-agent", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("factory-settings-sidebar")).not.toBeInTheDocument();
    expect(screen.getByTestId("factories-nav-agent")).toHaveAttribute("aria-current", "page");
  }, 10000);

  it("redirects the settings Agent address and keeps the add dialog query", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`${settingsAgentPath}?dialog=add`}
        factoriesFixture={defaultFactoriesFixture}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(await screen.findByTestId("mcp-add-picker", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("factory-settings-sidebar")).not.toBeInTheDocument();
  }, 10000);

  it("redirects the legacy skills tab to Skills", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/agent-resources?tab=skills`}
        factoriesFixture={defaultFactoriesFixture}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(await screen.findByTestId("factory-settings-skills", {}, { timeout: 8000 })).toBeInTheDocument();
  }, 10000);

  it("shows the MCP servers empty state", async () => {
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={defaultFactoriesFixture}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(await screen.findByTestId("workspace-page-header-title", {}, { timeout: 8000 })).toHaveTextContent(
      "SuperPlane Agent",
    );
    const empty = await screen.findByTestId("agent-resources-connections-empty");
    expect(empty).not.toHaveTextContent("No MCP servers yet");
    expect(screen.getByTestId("agent-resources-add-connection")).toHaveTextContent("Connect");
    expect(screen.queryByTestId("agent-default-model")).not.toBeInTheDocument();
    expect(await screen.findByTestId("agent-setup-steps")).toBeInTheDocument();
    expect(await screen.findByTestId("agent-cross-repo")).toBeInTheDocument();
  }, 10000);

  it("lists a header MCP server with a connected status", async () => {
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          agentResourcesByFactoryId: { [PRIMARY_FACTORY_ID]: [HEADER_MCP_RESOURCE] },
        }}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(await screen.findByTestId("agent-resources-connections-list", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.getByText("Docs")).toBeInTheDocument();
    expect(screen.getByTestId(`agent-resource-status-${HEADER_MCP_RESOURCE.id}`)).toHaveTextContent("Connected");
    expect(screen.getByTestId(`agent-resource-tools-${HEADER_MCP_RESOURCE.id}`)).toHaveTextContent("2/2 tools");
    expect(screen.queryByText("Header")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Configure")).toHaveAttribute("href", expect.stringContaining("/agent/mcp/"));
  }, 10000);

  it("renders each server as its own compact card", async () => {
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          agentResourcesByFactoryId: {
            [PRIMARY_FACTORY_ID]: [HEADER_MCP_RESOURCE, OAUTH_NOT_CONNECTED_RESOURCE],
          },
        }}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    const list = await screen.findByTestId("agent-resources-connections-list", {}, { timeout: 8000 });
    const docsCard = screen.getByTestId(`agent-resource-row-${HEADER_MCP_RESOURCE.id}`);
    const mobbinCard = screen.getByTestId(`agent-resource-row-${OAUTH_NOT_CONNECTED_RESOURCE.id}`);
    expect(list.tagName).toBe("UL");
    expect(docsCard).not.toBe(mobbinCard);
    expect(within(docsCard).getByText("Docs")).toBeInTheDocument();
    expect(within(docsCard).getByTestId(`agent-resource-status-${HEADER_MCP_RESOURCE.id}`)).toHaveTextContent(
      "Connected",
    );
    expect(within(docsCard).getByTestId(`agent-resource-tools-${HEADER_MCP_RESOURCE.id}`)).toHaveTextContent(
      "2/2 tools",
    );
    expect(within(docsCard).queryByText(/mcp\.example\.com/)).not.toBeInTheDocument();
    expect(within(mobbinCard).getByText("Not connected")).toBeInTheDocument();
    expect(within(mobbinCard).queryByText(/api\.mobbin\.com/)).not.toBeInTheDocument();
    expect(within(docsCard).getByTestId(`agent-resource-configure-${HEADER_MCP_RESOURCE.id}`)).toBeInTheDocument();
  }, 10000);

  it("shows tools on the configure page without descriptions", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`${mcpConfigurePath}/${HEADER_MCP_RESOURCE.id}`}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          agentResourcesByFactoryId: { [PRIMARY_FACTORY_ID]: [HEADER_MCP_RESOURCE] },
        }}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(await screen.findByTestId("mcp-connection-tools", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(await screen.findByTestId("mcp-tools-list")).toHaveTextContent("search");
    expect(screen.queryByText("Search the catalog.")).not.toBeInTheDocument();
    expect(screen.queryByTestId("factory-settings-sidebar")).not.toBeInTheDocument();
    expect(screen.getByTestId("factories-nav-agent")).toHaveAttribute("aria-current", "page");
  }, 10000);

  it("hides tools when sign-in is not connected", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`${mcpConfigurePath}/${OAUTH_NOT_CONNECTED_RESOURCE.id}`}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          agentResourcesByFactoryId: { [PRIMARY_FACTORY_ID]: [OAUTH_NOT_CONNECTED_RESOURCE] },
        }}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(await screen.findByTestId("mcp-connection-settings", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("mcp-connection-tools")).not.toBeInTheDocument();
  }, 10000);

  it("shows the connected color and trimmed URL in the subtitle", async () => {
    const url = "https://api.mobbin.com/mcp";
    const subtitle = await renderMCPConnection({ ...OAUTH_CONNECTED_RESOURCE, url: `  ${url}  ` });

    expect(subtitle.textContent).toBe(`Connected · ${url}`);
    expect(within(subtitle).getByText("Connected")).toHaveClass("text-emerald-600", "dark:text-emerald-500");
  }, 10000);

  it.each([
    ["reconnect is required", OAUTH_NEEDS_RECONNECT_RESOURCE],
    ["the vendor rejected OAuth", OAUTH_VENDOR_REJECTED_RESOURCE],
  ])(
    "shows the reconnect status and color when %s",
    async (_state, resource) => {
      const subtitle = await renderMCPConnection(resource);

      expect(within(subtitle).getByText("Reconnection needed")).toHaveClass("text-amber-600", "dark:text-amber-500");
    },
    10000,
  );

  it("omits a blank URL and its separator from the subtitle", async () => {
    const subtitle = await renderMCPConnection({ ...OAUTH_CONNECTED_RESOURCE, url: "  " });

    expect(subtitle.textContent).toBe("Connected");
    expect(within(screen.getByTestId("mcp-connection-settings")).getByText("—")).toBeInTheDocument();
  }, 10000);

  it("edits and saves a new URL for a header MCP server", async () => {
    const user = userEvent.setup();
    await renderMCPConnection(HEADER_MCP_RESOURCE);

    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(await screen.findByTestId("agent-resource-connection-dialog")).toBeInTheDocument();
    expect(screen.getByTestId("agent-resource-auth")).toHaveTextContent("Header");
    expect(screen.queryByTestId("agent-resource-url-reconnect-warning")).not.toBeInTheDocument();

    const urlInput = screen.getByTestId("agent-resource-url");
    await user.clear(urlInput);
    await user.type(urlInput, "https://docs.internal.example.com/mcp");
    await user.click(screen.getByTestId("agent-resource-save"));

    expect(await screen.findByTestId("mcp-connection-settings")).toHaveTextContent(
      "https://docs.internal.example.com/mcp",
    );
    expect(screen.queryByTestId("agent-resource-connection-dialog")).not.toBeInTheDocument();
  }, 10000);

  it("edits and saves a new URL for a catalog OAuth server", async () => {
    const user = userEvent.setup();
    await renderMCPConnection({
      ...OAUTH_NOT_CONNECTED_RESOURCE,
      id: "resource-sentry",
      name: "sentry",
      url: "https://mcp.sentry.dev/mcp",
    });

    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(await screen.findByTestId("agent-resource-connection-dialog")).toBeInTheDocument();
    expect(screen.queryByTestId("mcp-catalog-setup-dialog")).not.toBeInTheDocument();
    expect(screen.getByTestId("agent-resource-name")).toHaveValue("sentry");
    expect(screen.getByTestId("agent-resource-url")).toHaveValue("https://mcp.sentry.dev/mcp");
    expect(screen.getByTestId("agent-resource-auth")).toHaveTextContent("Sign-in");
    expect(screen.queryByTestId("agent-resource-url-reconnect-warning")).not.toBeInTheDocument();

    const urlInput = screen.getByTestId("agent-resource-url");
    await user.clear(urlInput);
    await user.type(urlInput, "https://sentry.internal.example.com/mcp");
    expect(screen.queryByTestId("agent-resource-url-reconnect-warning")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("agent-resource-save"));

    expect(await screen.findByTestId("mcp-connection-settings")).toHaveTextContent(
      "https://sentry.internal.example.com/mcp",
    );
    expect(screen.queryByTestId("agent-resource-connection-dialog")).not.toBeInTheDocument();
  }, 10000);

  it("warns and disconnects when changing the URL of a connected catalog OAuth server", async () => {
    const user = userEvent.setup();
    await renderMCPConnection({
      ...OAUTH_CONNECTED_RESOURCE,
      id: "resource-sentry-connected",
      name: "sentry",
      url: "https://mcp.sentry.dev/mcp",
    });

    expect(await screen.findByTestId("mcp-connection-tools", {}, { timeout: 8000 })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(await screen.findByTestId("agent-resource-connection-dialog")).toBeInTheDocument();
    expect(screen.queryByTestId("mcp-catalog-setup-dialog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("agent-resource-url-reconnect-warning")).not.toBeInTheDocument();

    const urlInput = screen.getByTestId("agent-resource-url");
    await user.clear(urlInput);
    await user.type(urlInput, "https://sentry.company.example.com/mcp");
    expect(screen.getByTestId("agent-resource-url-reconnect-warning")).toHaveTextContent(
      "Saving a new URL disconnects this server. Sign in again after you save.",
    );

    await user.click(screen.getByTestId("agent-resource-save"));
    expect(await screen.findByTestId("mcp-connection-settings")).toHaveTextContent(
      "https://sentry.company.example.com/mcp",
    );
    expect(screen.getByTestId("workspace-page-header-subtitle")).toHaveTextContent(
      "Not connected · https://sentry.company.example.com/mcp",
    );
    expect(screen.queryByTestId("mcp-connection-tools")).not.toBeInTheDocument();
  }, 10000);

  it("opens the form when a header server uses a catalog OAuth URL", async () => {
    const user = userEvent.setup();
    await renderMCPConnection({
      ...HEADER_MCP_RESOURCE,
      id: "resource-custom-sentry",
      name: "custom-sentry",
      url: "https://mcp.sentry.dev/mcp",
    });

    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(await screen.findByTestId("agent-resource-connection-dialog")).toBeInTheDocument();
    expect(screen.queryByTestId("mcp-catalog-setup-dialog")).not.toBeInTheDocument();
    expect(screen.getByTestId("agent-resource-name")).toHaveValue("custom-sentry");
    expect(screen.getByTestId("agent-resource-auth")).toHaveTextContent("Header");
  }, 10000);

  it("keeps header auth when editing a header connection", async () => {
    const user = userEvent.setup();
    await renderMCPConnection(HEADER_MCP_RESOURCE);

    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(await screen.findByTestId("agent-resource-connection-dialog")).toBeInTheDocument();
    expect(screen.getByTestId("agent-resource-auth")).toHaveTextContent("Header");
  }, 10000);

  it("shows Connect nav when only SuperPlane MCP Server is on", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/general`}
        factoriesFixture={defaultFactoriesFixture}
        experimentalFeatures={[FEATURE_SUPERPLANE_MCP_SERVER]}
      />,
    );

    const sidebar = await screen.findByTestId("factory-settings-sidebar", {}, { timeout: 8000 });
    expect(within(sidebar).getByTestId("factory-settings-nav-workspace-superplane-mcp-server")).toHaveTextContent(
      "MCP Server",
    );
    expect(within(sidebar).queryByTestId("factory-settings-nav-workspace-agent")).not.toBeInTheDocument();
    expect(screen.getByTestId("factories-nav-agent")).toHaveAttribute("aria-label", "Agent");
  }, 10000);

  it("hides inbound MCP on the Agent page", async () => {
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={defaultFactoriesFixture}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(await screen.findByTestId("factory-settings-agent", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("superplane-mcp-server")).not.toBeInTheDocument();
  }, 10000);

  it("shows how to connect when no SuperPlane MCP clients exist", async () => {
    renderSuperplaneMcpServer();

    expect(
      await screen.findByText(
        "Connect from Grok Build, Claude, Codex, OpenCode, or any other external service.",
        {},
        { timeout: 8000 },
      ),
    ).toBeInTheDocument();
    expect(await screen.findByTestId("superplane-mcp-clients-empty", {}, { timeout: 8000 })).toHaveTextContent(
      "No clients connected yet",
    );
    await userEvent.setup().click(screen.getByTestId("superplane-mcp-connect-client"));
    expect(await screen.findByTestId("superplane-mcp-connect-dialog")).toBeInTheDocument();
    expect(screen.getByTestId("superplane-mcp-server-url")).toHaveTextContent("/mcp");
    expect(
      within(screen.getByTestId("superplane-mcp-client-tools"))
        .getAllByRole("tab")
        .map((tab) => tab.textContent),
    ).toEqual(["Grok Build", "Claude Code", "VS Code", "Codex", "OpenCode"]);
    expect(screen.getByTestId("superplane-mcp-config-copy-cursor")).toBeInTheDocument();
    expect(screen.queryByTestId("agent-resources-add-connection")).not.toBeInTheDocument();
    expect(screen.queryByTestId("agent-resources-connections-empty")).not.toBeInTheDocument();
  }, 10000);

  it("shows Claude Code and VS Code setup after the matching tab", async () => {
    const user = userEvent.setup();
    renderSuperplaneMcpServer();

    expect(await screen.findByTestId("superplane-mcp-clients-empty", {}, { timeout: 8000 })).toBeInTheDocument();
    await user.click(screen.getByTestId("superplane-mcp-connect-client"));
    expect(await screen.findByTestId("superplane-mcp-connect-dialog")).toBeInTheDocument();
    await user.click(screen.getByTestId("superplane-mcp-client-tool-claudeCode"));
    expect(screen.getByText("Run this command in a terminal.")).toBeInTheDocument();
    expect(screen.getByTestId("superplane-mcp-config-copy-claudeCode")).toBeInTheDocument();

    await user.click(screen.getByTestId("superplane-mcp-client-tool-vscode"));
    expect(screen.getByText("Open MCP settings in VS Code.")).toBeInTheDocument();
    expect(screen.getByTestId("superplane-mcp-config-copy-vscode")).toBeInTheDocument();

    await user.click(screen.getByTestId("superplane-mcp-client-tool-codex"));
    expect(screen.getByText("Open Codex CLI or the IDE extension.")).toBeInTheDocument();
    const copyButton = screen.getByTestId("superplane-mcp-config-copy-codex");
    expect(copyButton).toHaveAttribute("aria-label", "Copy command");

    const writeText = vi.fn(() => Promise.resolve());
    const previousClipboard = navigator.clipboard;
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    try {
      await user.click(copyButton);
      expect(writeText).toHaveBeenCalledWith(`codex mcp add superplane --url ${window.location.origin}/mcp`);
    } finally {
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: previousClipboard,
      });
    }
  }, 10000);

  it("shows OpenCode setup and copies the configuration", async () => {
    const user = userEvent.setup();
    renderSuperplaneMcpServer();

    expect(await screen.findByTestId("superplane-mcp-clients-empty", {}, { timeout: 8000 })).toBeInTheDocument();
    await user.click(screen.getByTestId("superplane-mcp-connect-client"));
    expect(await screen.findByTestId("superplane-mcp-connect-dialog")).toBeInTheDocument();
    await user.click(screen.getByTestId("superplane-mcp-client-tool-opencode"));
    expect(screen.getByText("Open opencode.json.")).toBeInTheDocument();
    expect(screen.getByText("Add the superplane server under mcp. Keep other servers.")).toBeInTheDocument();
    expect(screen.getByText("Run opencode mcp auth superplane and sign in.")).toBeInTheDocument();
    const copyButton = screen.getByTestId("superplane-mcp-config-copy-opencode");
    expect(copyButton).toHaveAttribute("aria-label", "Copy MCP configuration");

    const writeText = vi.fn(() => Promise.resolve());
    const previousClipboard = navigator.clipboard;
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    try {
      await user.click(copyButton);
      expect(writeText).toHaveBeenCalledWith(
        JSON.stringify(
          {
            mcp: {
              superplane: {
                type: "remote",
                url: `${window.location.origin}/mcp`,
                enabled: true,
              },
            },
          },
          null,
          2,
        ),
      );
    } finally {
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: previousClipboard,
      });
    }
  }, 10000);
});
