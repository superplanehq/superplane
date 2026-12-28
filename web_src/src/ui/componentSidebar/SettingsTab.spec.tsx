import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "bun:test";
import { integrationKeys } from "@/hooks/useIntegrations";
import { SettingsTab } from "./SettingsTab";

vi.mock("./configurationView/ConfigurationView", () => ({
  ConfigurationView: () => <div data-testid="configuration-view" />,
}));

vi.mock("@/hooks/useFactoryData", () => ({
  useFactories: () => ({ data: [] }),
}));

describe("SettingsTab", () => {
  it("groups Grok Build Cloud Agent models and clears the saved model when the user selects Auto", async () => {
    const user = userEvent.setup();
    const client = new QueryClient();
    const saved: Record<string, unknown>[] = [];
    client.setQueryData(integrationKeys.resources("org", "connection", "model"), [
      { id: "", name: "Auto (Recommended)" },
      { id: "composer-2", name: "composer-2" },
      { id: "gpt-5", name: "gpt-5" },
    ]);
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <SettingsTab
            mode="edit"
            domainId="org"
            nodeName="Launch Cloud Agent"
            integrationName="cursor"
            integrationRef={{ id: "connection" }}
            integrations={[{ metadata: { id: "connection", integrationName: "cursor" } }]}
            configuration={{ model: "retired-model" }}
            configurationFields={[
              { name: "model", type: "integration-resource", typeOptions: { resource: { type: "model" } } },
            ]}
            onSave={(configuration) => {
              saved.push(configuration);
            }}
          />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await user.click(screen.getByRole("button", { name: /retired-model/ }));
    const others = screen.getByRole("group", { name: "Other Models" });
    expect(within(others).getByRole("menuitem", { name: "gpt-5" })).toBeInTheDocument();
    const cursor = screen.getByRole("group", { name: "Grok Build Models" });
    await user.click(within(cursor).getByRole("menuitem", { name: "composer-2" }));
    await waitFor(() => expect(saved.at(-1)?.model).toBe("composer-2"));

    await user.click(screen.getByRole("button", { name: "composer-2" }));
    await user.click(screen.getByRole("menuitem", { name: "Auto" }));
    await waitFor(() => expect(saved.at(-1)?.model).toBeUndefined());
  });

  it("renders customField in read-only mode", () => {
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <MemoryRouter>
          <SettingsTab
            mode="edit"
            nodeName="Wait node"
            configuration={{}}
            configurationFields={[]}
            onSave={vi.fn()}
            readOnly
            customField={() => <div data-testid="custom-field">Wait controls</div>}
          />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(screen.getByTestId("configuration-view")).toBeInTheDocument();
    expect(screen.getByTestId("custom-field")).toBeInTheDocument();
    expect(screen.queryByTestId("save-node-button")).not.toBeInTheDocument();
  });
});
