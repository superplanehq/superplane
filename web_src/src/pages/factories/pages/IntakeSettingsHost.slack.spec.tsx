import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { renderHost, resetHostMocks, updateIntake } from "./IntakeSettingsHost.spec.fixtures";
import { useConnectedIntegrations, useIntegrationResources } from "./intakeSettingsHostSpecMocks";
import { intakeSourcesFromFactoryIntakes } from "./lineIntakeModel";

it("reopens saved Slack scopes and clears channels when the connection changes", async () => {
  resetHostMocks();
  useConnectedIntegrations.mockReturnValue({
    data: ["Support", "Engineering"].map((name) => ({
      metadata: { id: name, name, integrationName: "slack" },
      status: { state: "ready" },
    })),
  });
  const channelsByConnection: Record<string, { id: string; name: string }[]> = {
    Support: [{ id: "C42", name: "support" }],
    Engineering: [
      { id: "C43", name: "engineering" },
      { id: "C44", name: "incidents" },
    ],
  };
  useIntegrationResources.mockImplementation((_org, id, type) => ({
    data: type === "joined-channel" ? channelsByConnection[id] : [],
  }));
  const user = userEvent.setup();

  const legacy = openSlackSettings("Support", "C42");
  expect(screen.getByRole("radio", { name: "Selected channels" })).toBeChecked();
  expect(screen.getByRole("button", { name: "Remove #support" })).toBeInTheDocument();
  await user.click(screen.getByRole("radio", { name: "All channels" }));
  await user.click(save());
  await expectSavedBinding("Support", "*");
  legacy.unmount();

  const all = openSlackSettings("Support", "*");
  expect(screen.getByRole("radio", { name: "All channels" })).toBeChecked();
  await user.click(screen.getByRole("radio", { name: "Selected channels" }));
  expect(save()).toBeDisabled();
  await selectChannel(user, "#support");
  await user.click(screen.getByRole("combobox", { name: "Slack connection" }));
  await user.click(await screen.findByRole("option", { name: "Engineering" }));
  expect(screen.queryByRole("button", { name: "Remove #support" })).not.toBeInTheDocument();
  expect(save()).toBeDisabled();
  await selectChannel(user, "#engineering");
  await selectChannel(user, "#incidents");
  await user.click(save());
  await expectSavedBinding("Engineering", "C43,C44");
  all.unmount();

  openSlackSettings("Engineering", "C43,C44");
  expect(screen.getByRole("radio", { name: "Selected channels" })).toBeChecked();
  expect(screen.getByRole("button", { name: "Remove #engineering" })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Remove #incidents" })).toBeInTheDocument();
});

function openSlackSettings(integrationId: string, resourceId: string) {
  const [intake] = intakeSourcesFromFactoryIntakes([
    { id: "slack-intake", source: "SOURCE_SLACK_MENTIONS", integrationId, resourceId },
  ]);
  return renderHost({ intake });
}

function save() {
  return screen.getByTestId("intake-source-settings-save");
}

async function selectChannel(user: ReturnType<typeof userEvent.setup>, name: string) {
  await user.click(screen.getByRole("combobox", { name: "Search channels" }));
  await user.click(await screen.findByRole("option", { name }));
}

async function expectSavedBinding(integrationId: string, resourceId: string) {
  await waitFor(() =>
    expect(updateIntake).toHaveBeenLastCalledWith(expect.objectContaining({ integrationId, resourceId })),
  );
}
