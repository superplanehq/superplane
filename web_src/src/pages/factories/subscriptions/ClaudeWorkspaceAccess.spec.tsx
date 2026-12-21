import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";
import { experimentalFeaturesKeys } from "@/hooks/useExperimentalFeatures";
import { organizationKeys } from "@/hooks/useOrganizationData";
import { showErrorToast } from "@/lib/toast";
import { TooltipProvider } from "@/ui/tooltip";
import { unmockedSrc } from "@/test/unmockedModule";
import { WorkOrderAssigneePicker } from "../WorkOrderAssigneePicker";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { IntakeOwnerCreationDialog } from "../pages/IntakeOwnerCreationDialog";
import { PullRequestImportPicker } from "../pages/PullRequestImportPicker";
import { SubscriptionActionProvider } from "./SubscriptionActionProvider";

const describeOrganization = vi.fn();
const importPullRequest = vi.fn(async () => ({ id: "imported-task" }));
vi.mock("@/api-client/sdk.gen", () => ({
  ...unmockedSrc<Record<string, unknown>>("api-client/sdk.gen.ts"),
  organizationsDescribeOrganization: describeOrganization,
}));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ currentUserId: "alice", canAct: () => true }),
}));
vi.mock("@/lib/toast", () => ({ showErrorToast: vi.fn() }));
vi.mock("@/hooks/useFactoryOwnerEligibility", () => {
  const data = {
    subscription: true,
    members: [
      { userId: "alice", eligible: true },
      { userId: "bob", eligible: false },
    ],
  };
  return { useFactoryOwnerEligibility: () => ({ data, refetch: async () => ({ isSuccess: true, data }) }) };
});
vi.mock("@/hooks/useFactoryPullRequestImports", () => ({
  useImportFactoryPullRequest: () => ({ mutateAsync: importPullRequest }),
  useSearchFactoryPullRequestImports: () => ({
    data: [{ title: "Update docs", url: "https://github.com/acme/app/pull/42" }],
  }),
}));

const fieldName = /Default task owner/;
const flag = "claude_code_byos";
const layout = {
  organizationId: "org",
  factoryId: "workspace",
  factoryKey: "W",
  factory: { onboarding: { codexSubscription: true, subscriptionProvider: "claude" } },
  factories: [],
  openCreateWorkOrder: vi.fn(),
};

function mountWorkspace(children: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(organizationKeys.details("org"), { spec: { enabledExperimentalFeatures: [flag] } });
  client.setQueryData(experimentalFeaturesKeys.registry(), { features: [{ id: flag, released: false }] });
  client.setQueryData(organizationKeys.users("org"), {
    users: ["Alice", "Bob"].map((name) => ({ metadata: { id: name.toLowerCase() }, spec: { displayName: name } })),
  });
  render(
    <MemoryRouter>
      <QueryClientProvider client={client}>
        <FactoriesLayoutContext.Provider value={layout}>
          <SubscriptionActionProvider>
            <TooltipProvider>{children}</TooltipProvider>
          </SubscriptionActionProvider>
        </FactoriesLayoutContext.Provider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
  return client;
}

async function failOrganizationRefresh(client: QueryClient) {
  describeOrganization.mockRejectedValue(new Error("Organization lookup failed"));
  await act(async () => client.invalidateQueries({ queryKey: organizationKeys.details("org") }));
  describeOrganization.mockResolvedValue({ data: { organization: { spec: { enabledExperimentalFeatures: [flag] } } } });
}

it("keeps the assignee picker scoped and resumes PR import after a failed organization refresh", async () => {
  const onChange = vi.fn();
  const onOpenTask = vi.fn();
  const client = mountWorkspace(
    <>
      <WorkOrderAssigneePicker organizationId="org" selectedIds={[]} onChange={onChange} />
      <PullRequestImportPicker organizationId="org" factoryId="workspace" lineId="line" onOpenTask={onOpenTask} />
    </>,
  );
  const user = userEvent.setup();
  expect(await screen.findByRole("option", { name: "Bob" })).toHaveAttribute("aria-disabled", "true");
  await failOrganizationRefresh(client);
  expect(await screen.findByText("Could not check model access.")).toBeInTheDocument();
  expect(screen.queryByRole("option", { name: "Bob" })).not.toBeInTheDocument();
  const trigger = screen.getByRole("button", { name: "Import pull request" });
  await user.click(trigger);
  expect(showErrorToast).toHaveBeenCalledWith(expect.stringContaining("Could not check model access."));
  expect(screen.queryByRole("textbox", { name: "Search pull requests" })).not.toBeInTheDocument();
  expect(importPullRequest).not.toHaveBeenCalled();
  expect(await screen.findByRole("option", { name: "Bob" })).toHaveAttribute("aria-disabled", "true");
  await user.click(trigger);
  await user.click(await screen.findByRole("button", { name: /Update docs/ }));
  await waitFor(() => expect(onOpenTask).toHaveBeenCalledWith("imported-task", expect.anything()));
});

it("keeps a missing manual intake owner required until the organization refresh recovers", async () => {
  const onCreate = vi.fn(async () => {});
  const client = mountWorkspace(
    <IntakeOwnerCreationDialog organizationId="org" factoryId="workspace" onCreate={onCreate} onClose={vi.fn()} />,
  );
  const user = userEvent.setup();
  expect(await screen.findByRole("combobox", { name: fieldName })).toBeEnabled();
  await failOrganizationRefresh(client);
  expect(await screen.findByRole("button", { name: fieldName })).toBeDisabled();
  const submit = screen.getByRole("button", { name: "Create intake" });
  expect(submit).toBeDisabled();
  await user.click(submit);
  expect(onCreate).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Try again" }));
  await user.click(await screen.findByRole("combobox", { name: fieldName }));
  await user.click(await screen.findByRole("option", { name: "Alice" }));
  await user.click(submit);
  await waitFor(() => expect(onCreate).toHaveBeenCalledWith("alice"));
});
