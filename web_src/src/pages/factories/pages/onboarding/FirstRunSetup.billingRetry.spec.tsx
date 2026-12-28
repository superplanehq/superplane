import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { MemoryRouter, useLocation } from "react-router";

import { billingState, defaultBillingState, refetchBilling } from "./FirstRunSetup.chrome.spec.billing";
import { pageModel } from "./FirstRunSetup.chrome.spec.fixtures";
import "./FirstRunSetup.chrome.spec.providers";
import { FirstRunSetup } from "./FirstRunSetup";
import { withFirstRunQuery } from "./firstRunTestQuery";

const factory = { id: "factory-1", key: "PAY", name: "Payments", onboarding: { vcsIntegrationId: "github-1" } };
vi.mock("../../layout/factoriesLayoutContext", () => ({
  useFactoriesLayout: () => ({ organizationId: "org-1", factoryId: factory.id, factory, factories: [factory] }),
}));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({
    canAct: (resource: string, action: string) => resource !== "org" || action !== "update",
    isLoading: false,
  }),
}));
vi.mock("@/contexts/useAccount", () => ({ useAccount: () => ({ account: { id: "account-1" } }) }));
vi.mock("@/hooks/useAccountOrganizations", () => ({ useAccountOrganizations: () => ({ data: [] }) }));
vi.mock("@/hooks/useMe", () => ({ useMe: () => ({ data: { id: "user-1" } }) }));

function SetupRoute() {
  const { search } = useLocation();
  return <output aria-label="Setup route">{search}</output>;
}

it("lets a non-admin retry billing and resume the agent step", async () => {
  Object.assign(billingState, defaultBillingState, { lookup: "failed" });
  refetchBilling.mockClear();
  const user = userEvent.setup();
  const model = pageModel({ agentProviders: ["claude"], openSection: "agent" });
  const setup = () =>
    withFirstRunQuery(
      <MemoryRouter initialEntries={["/org-1/workspaces/PAY/setup?step=agent"]}>
        <FirstRunSetup model={model} />
        <SetupRoute />
      </MemoryRouter>,
    );
  const { rerender } = render(setup());
  const retry = screen.getByRole("button", { name: "Try again" });
  expect(retry).toBeEnabled();
  await user.click(retry);
  expect(refetchBilling).toHaveBeenCalledTimes(1);

  billingState.lookup = "retrying";
  rerender(setup());
  expect(screen.getByLabelText("Setup route")).toHaveTextContent("step=agent");
  expect(screen.getByRole("button", { name: "Try again" })).toBeDisabled();
  expect(screen.queryByTestId("first-run-agent")).not.toBeInTheDocument();

  billingState.lookup = "failed";
  rerender(setup());
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(refetchBilling).toHaveBeenCalledTimes(2);

  billingState.lookup = "ready";
  rerender(setup());
  expect(await screen.findByTestId("first-run-agent")).toBeInTheDocument();
  expect(model.finish).not.toHaveBeenCalled();
});
