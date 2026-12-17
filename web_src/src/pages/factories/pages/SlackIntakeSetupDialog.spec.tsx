import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";

import { SlackIntakeSetupDialog } from "./SlackIntakeSetupDialog";

const mocks = vi.hoisted(() => ({ createIntake: vi.fn(), resources: vi.fn() }));

vi.mock("@/hooks/useFactoryIntakeData", () => ({
  useCreateFactoryIntake: () => ({ mutateAsync: mocks.createIntake, isPending: false }),
}));

vi.mock("@/hooks/useIntegrations", () => ({
  useConnectedIntegrations: () => ({
    data: [
      { metadata: { id: "slack-1", name: "Support Slack", integrationName: "slack" }, status: { state: "ready" } },
    ],
    refetch: vi.fn(),
  }),
  useAvailableIntegrations: () => ({ data: [{ name: "slack", label: "Slack" }] }),
  useCreateIntegration: () => ({ mutateAsync: vi.fn(), reset: vi.fn() }),
  useIntegrationResources: mocks.resources,
}));

vi.mock("@/ui/IntegrationCreateDialog", () => ({ IntegrationCreateDialog: () => null }));

it("creates Slack intake only after selecting a connection and channel", async () => {
  mocks.createIntake.mockResolvedValue({});
  mocks.resources.mockReturnValue({
    data: [{ id: "C42", name: "support" }],
    isSuccess: true,
    refetch: vi.fn(),
  });
  const user = userEvent.setup();
  const onClose = vi.fn();
  render(<SlackIntakeSetupDialog organizationId="org-1" factoryId="factory-1" onClose={onClose} />);

  const submit = screen.getByRole("button", { name: "Add intake" });
  expect(submit).toBeDisabled();
  await user.click(screen.getByRole("combobox", { name: "Slack connection" }));
  await user.click(await screen.findByRole("option", { name: "Support Slack" }));
  expect(submit).toBeDisabled();

  await user.click(screen.getByRole("combobox", { name: "Slack channel" }));
  await user.click(await screen.findByRole("option", { name: "#support" }));
  await user.click(submit);

  expect(mocks.resources).toHaveBeenCalledWith("org-1", "slack-1", "joined-channel");
  expect(mocks.createIntake).toHaveBeenCalledWith(
    expect.objectContaining({
      source: "SOURCE_SLACK_MENTIONS",
      integrationId: "slack-1",
      resourceId: "C42",
    }),
  );
  await waitFor(() => expect(onClose).toHaveBeenCalled());
});

it("selects the authorized Slack connection when the user returns from Slack", () => {
  mocks.resources.mockReturnValue({
    data: [{ id: "C42", name: "support" }],
    isSuccess: true,
    refetch: vi.fn(),
  });
  render(
    <SlackIntakeSetupDialog
      organizationId="org-1"
      factoryId="factory-1"
      initialIntegrationId="slack-1"
      onClose={vi.fn()}
    />,
  );

  expect(screen.getByRole("combobox", { name: "Slack connection" })).toHaveTextContent("Support Slack");
  expect(screen.getByRole("combobox", { name: "Slack channel" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "Add intake" })).toBeDisabled();
});
