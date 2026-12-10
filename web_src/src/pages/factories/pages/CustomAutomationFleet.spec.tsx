import { load } from "js-yaml";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { Editor, SourceEditor } from "./customAutomationEditorTestSupport";

const saveAutomation = vi.fn();
const automation = {
  automation: { id: "automation", name: "Review" },
  settings: { fleetId: "e1-large-amd64", steps: [{ name: "Lint", type: "TYPE_BASH" as const, command: "make lint" }] },
};

vi.mock("@/hooks/useIntegrations", () => ({ useConnectedIntegrations: () => ({ data: [] }) }));
vi.mock("@/hooks/useCustomAutomationEditorAgent", () => ({ useCustomAutomationEditorAgent: () => ({ ready: false }) }));
vi.mock("@/hooks/useFactoryCustomAutomationData", () => ({
  useFactoryCustomAutomation: () => ({ data: automation }),
  useCreateFactoryCustomAutomation: () => ({}),
  useUpdateFactoryCustomAutomation: () => ({ mutateAsync: saveAutomation }),
}));
vi.mock("@/hooks/useComponentData", () => ({ useComponent: () => ({}) }));
vi.mock("@/hooks/useSelectableLLMModels", () => ({ useSelectableLLMModels: () => ({}) }));
vi.mock("@/hooks/useByokRunnerModelDefault", () => ({ useByokRunnerModelDefault: () => undefined }));
vi.mock("@/hooks/useExperimentalFeature", () => ({ useExperimentalFeature: () => ({ has: () => false }) }));
vi.mock("@/hooks/useFactoryAgentResources", () => ({ useFactoryAgentResources: () => ({}) }));
vi.mock("../layout/factoriesLayoutContext", () => ({
  useFactoriesLayout: () => ({ organizationId: "org", factoryId: "factory", routeSegment: "workspace" }),
}));

vi.mock("@/hooks/useOrganizationRunnerFleets", () => ({
  useOrganizationRunnerFleets: () => ({ data: { fleets: [{ id: "e1-large-amd64" }, { id: "team-builds" }] } }),
}));

const reviewSource = `apiVersion: v2
kind: Automation
name: Review
triggers: [{uses: manual}]
steps: [{name: Review, bash: make lint}]
`;

it("saves the fleet and run limit in YAML and reopens them in the visual editor", async () => {
  const save = vi.fn();
  const user = userEvent.setup();
  const view = render(<SourceEditor source={reviewSource} save={save} />);
  await user.click(screen.getByRole("combobox", { name: "Runner fleet" }));
  await user.click(screen.getByRole("option", { name: "team-builds" }));
  fireEvent.change(screen.getByRole("spinbutton", { name: "Maximum simultaneous runs" }), { target: { value: "7" } });
  await user.click(screen.getByRole("button", { name: "Save" }));
  expect(save).toHaveBeenLastCalledWith({
    ...(load(reviewSource) as object),
    fleet: "team-builds",
    max_simultaneous_runs: 7,
  });
  view.unmount();
  render(<SourceEditor source={reviewSource + "fleet: team-builds\nmax_simultaneous_runs: 7\n"} save={save} />);
  expect(screen.getByRole("combobox", { name: "Runner fleet" })).toHaveTextContent("team-builds");
  expect(screen.getByRole("spinbutton", { name: "Maximum simultaneous runs" })).toHaveValue(7);
});

it.each([
  ["root-only", "timeout: 1h\n", { timeout: "2h" }],
  ["agent-only", "agent: {timeout: 1h, thinking_level: high}\n", { agent: { timeout: "2h", thinking_level: "high" } }],
  ["matching root and agent", "timeout: 1h\nagent: {timeout: 1h}\n", { timeout: "2h", agent: { timeout: "2h" } }],
] as const)(
  "saves a changed duration in the authored %s timeout fields",
  async (_location, timeoutSource, expected) => {
    const save = vi.fn();
    render(<SourceEditor source={reviewSource + timeoutSource} save={save} />);
    const duration = screen.getByRole("spinbutton", { name: "Maximum run duration (minutes)" });
    expect(duration).toHaveValue(60);
    fireEvent.change(duration, { target: { value: "120" } });
    await userEvent.setup().click(screen.getByRole("button", { name: "Save" }));
    expect(save).toHaveBeenCalledWith({ ...(load(reviewSource) as object), ...expected });
  },
);

it("sends the selected fleet through the legacy form API", async () => {
  const user = userEvent.setup();
  render(<Editor />);
  await user.click(screen.getByRole("combobox", { name: "Runner fleet" }));
  await user.click(screen.getByRole("option", { name: "team-builds" }));
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(saveAutomation).toHaveBeenCalledWith(
      expect.objectContaining({ settings: expect.objectContaining({ fleetId: "team-builds" }) }),
    ),
  );
});
