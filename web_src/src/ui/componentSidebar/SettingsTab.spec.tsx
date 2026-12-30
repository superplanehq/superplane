import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useRef, useState } from "react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "bun:test";
import { integrationKeys } from "@/hooks/useIntegrations";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { executeCommitStaging } from "@/pages/app/lib/commit-staging-flow";
import { SecondaryHeaderActions } from "@/ui/CanvasPage/HeaderSecondaryActions";
import { SettingsSaveContext, type NodeSettingsSave } from "./SettingsSaveContext";
import { SettingsTab } from "./SettingsTab";
import type { ConfigurationField } from "@/api-client";

vi.mock("./configurationView/ConfigurationView", () => ({
  ConfigurationView: () => <div data-testid="configuration-view" />,
}));

vi.mock("@/hooks/useFactoryData", () => ({
  useFactories: () => ({ data: [] }),
}));

describe("SettingsTab", () => {
  const marker = { "$superplane.keep": "field:opaque" };
  const token: ConfigurationField = {
    name: "token",
    label: "Token",
    type: "string",
    sensitive: true,
    placeholder: "Enter a token",
  };
  const object: ConfigurationField = {
    name: "auth",
    type: "object",
    typeOptions: { object: { schema: [token] } },
  };
  const list: ConfigurationField = {
    name: "requests",
    type: "list",
    typeOptions: { list: { itemDefinition: { type: "object", schema: [object] } } },
  };

  function renderSettings(fields: ConfigurationField[], initial: Record<string, unknown>) {
    const client = new QueryClient();
    const onSave = vi.fn<(configuration: Record<string, unknown>) => void>();
    const view = (configuration: Record<string, unknown>) => (
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <SettingsTab
            mode="edit"
            nodeId="node"
            nodeName="Render"
            configurationFields={fields}
            configuration={configuration}
            onSave={onSave}
          />
        </MemoryRouter>
      </QueryClientProvider>
    );
    const result = render(view(initial), { wrapper: ThemeProvider });
    return {
      ...result,
      onSave,
      receiveConfiguration: (value: Record<string, unknown>) => result.rerender(view(value)),
    };
  }

  it.each([
    { name: "a new credential", field: token, initial: {}, config: (value: unknown) => ({ token: value }) },
    {
      name: "a replacement credential",
      field: token,
      initial: { token: marker },
      config: (value: unknown) => ({ token: value }),
    },
    {
      name: "a credential in an object inside a list",
      field: list,
      initial: { requests: [{ auth: {} }] },
      config: (value: unknown) => ({ requests: [{ auth: { token: value } }] }),
    },
  ])("saves the full value of $name after blur", async ({ field, initial, config }) => {
    vi.useFakeTimers();
    try {
      const { onSave, receiveConfiguration } = renderSettings([field], initial);
      onSave.mockImplementation(() => receiveConfiguration(config(marker)));
      const input = screen.getByPlaceholderText<HTMLInputElement>(initial.token ? "Saved value" : "Enter a token");
      act(() => input.focus());
      fireEvent.change(input, { target: { value: "first-half" } });
      await act(async () => vi.advanceTimersByTime(1500));
      expect(onSave).not.toHaveBeenCalled();
      fireEvent.change(input, { target: { value: input.value + "-second-half" } });
      act(() => input.blur());
      await act(async () => vi.advanceTimersByTime(1500));
      expect(onSave.mock.calls.map(([configuration]) => configuration)).toEqual([config("first-half-second-half")]);
      expect(screen.getByLabelText<HTMLInputElement>("Token").value).toBe("");
    } finally {
      vi.useRealTimers();
    }
  });

  it("saves a credential when the panel closes with the input still focused", () => {
    const { onSave, unmount } = renderSettings([token], { token: marker });
    const input = screen.getByLabelText("Token");
    act(() => input.focus());
    fireEvent.change(input, { target: { value: "complete-token" } });
    unmount();
    expect(onSave.mock.calls.map(([configuration]) => configuration)).toEqual([{ token: "complete-token" }]);
  });

  it("stages the full credential before Commit even if the input keeps focus", async () => {
    const client = new QueryClient();
    const commit = vi.fn();
    const fields = [token];
    function CanvasEditor() {
      const [configuration, setConfiguration] = useState<Record<string, unknown>>({ token: marker });
      const [hasPendingSettings, setHasPendingSettings] = useState(false);
      const saveRef = useRef<NodeSettingsSave>(null);
      const staged = useRef<Record<string, unknown> | undefined>(undefined);
      return (
        <SettingsSaveContext.Provider value={{ saveRef, hasPendingSettings, setHasPendingSettings }}>
          <SecondaryHeaderActions
            isEditing
            runsSidebarState={{
              isRunsSidebarOpen: false,
              showRunsSidebarToggle: false,
              handleRunsSidebarToggle: vi.fn(),
              openRunsSidebar: vi.fn(),
              closeRunsSidebar: vi.fn(),
            }}
            versionsSidebarState={{
              isVersionsSidebarOpen: false,
              showVersionsSidebarToggle: false,
              handleVersionsSidebarToggle: vi.fn(),
              openVersionsSidebar: vi.fn(),
              closeVersionsSidebar: vi.fn(),
            }}
            onCommitStaging={() => {
              void executeCommitStaging({
                queryClient: client,
                activeCanvasVersionId: "version",
                commitMessage: "Update token",
                consoleMutationGenerationRef: { current: 0 },
                draftCanvasSpecsRef: { current: new Map() },
                setDraftCanvasSpec: vi.fn(),
                setStagingResetNonce: vi.fn(),
                flushNodeSettings: async () => {
                  await saveRef.current?.flush();
                },
                ensureVersionActionDraftReady: async () => true,
                commitCanvasStagingMutation: {
                  mutateAsync: async () => {
                    commit(staged.current);
                    return {};
                  },
                },
              });
            }}
          />
          <SettingsTab
            mode="edit"
            nodeId="node"
            nodeName="Render"
            configurationFields={fields}
            configuration={configuration}
            onSave={async (next) => {
              await Promise.resolve();
              staged.current = next;
              setConfiguration({ token: marker });
            }}
          />
        </SettingsSaveContext.Provider>
      );
    }
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <CanvasEditor />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const input = screen.getByLabelText("Token");
    act(() => input.focus());
    fireEvent.change(input, { target: { value: "complete-token" } });
    const commitButton = screen.getByRole("button", { name: "Commit" });
    expect(commitButton).toBeEnabled();
    fireEvent.click(commitButton);
    expect(input).toHaveFocus();
    await waitFor(() => expect(commit).toHaveBeenCalledWith({ token: "complete-token" }));
  });

  it("still autosaves ordinary text while the input has focus", async () => {
    vi.useFakeTimers();
    try {
      const { onSave } = renderSettings([{ ...token, sensitive: false, placeholder: "Enter a value" }], {});
      const input = screen.getByPlaceholderText("Enter a value");
      act(() => input.focus());
      fireEvent.change(input, { target: { value: "ordinary-value" } });
      await act(async () => vi.advanceTimersByTime(1500));
      expect(onSave.mock.calls.map(([configuration]) => configuration)).toEqual([{ token: "ordinary-value" }]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps a new field edit when the previous save returns a protected value", async () => {
    const fields: ConfigurationField[] = [
      token,
      { name: "key", label: "Key", type: "string", typeOptions: { string: { allowExpressions: false } } },
    ];
    const { onSave, receiveConfiguration } = renderSettings(fields, { key: "initial", token: marker });
    fireEvent.change(screen.getByLabelText("Token"), { target: { value: "replacement" } });
    await waitFor(() => expect(onSave).toHaveBeenCalled(), { timeout: 2000 });
    receiveConfiguration({ key: "initial", token: "replacement" });
    fireEvent.change(screen.getByDisplayValue("initial"), { target: { value: "newer edit" } });
    receiveConfiguration({ key: "initial", token: marker });
    expect(screen.getByDisplayValue("newer edit")).toBeInTheDocument();
    expect(screen.getByLabelText<HTMLInputElement>("Token").value).toBe("");
  });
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
