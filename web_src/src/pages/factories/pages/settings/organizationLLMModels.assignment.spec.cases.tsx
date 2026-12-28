import { QueryClient } from "@tanstack/react-query";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { factoriesListFactoryOwnerEligibility, factoriesListFactoryCodexUsage } from "@/api-client";
import { modelsPage, renderPage } from "./organizationLLMModels.spec.render";

export function mockCodexMemberUsage() {
  vi.mocked(factoriesListFactoryCodexUsage)
    .mockReset()
    .mockResolvedValue({
      data: {
        members: [
          {
            userId: "other",
            displayName: "Other member",
            email: "other@example.com",
            observedAt: new Date().toISOString(),
            limits: [
              {
                limitId: "codex",
                primary: {
                  usedPercent: 25,
                  windowDurationMins: "300",
                  resetsAt: new Date(Date.now() + 3600000).toISOString(),
                },
              },
            ],
          },
        ],
      },
    } as never);
}

export function assignmentSettingsCases({
  saveAssignment,
  setCanUpdate,
}: {
  saveAssignment: ReturnType<typeof vi.fn>;
  setCanUpdate: (value: boolean) => void;
}) {
  it("saves an ordered rotation and preserves its members when disabled", async () => {
    vi.mocked(factoriesListFactoryOwnerEligibility).mockResolvedValue({
      data: {
        members: [
          { userId: "ana", eligible: true },
          { userId: "ben", eligible: true },
          { userId: "chen", eligible: true },
        ],
      },
    } as never);
    vi.mocked(factoriesListFactoryCodexUsage).mockResolvedValue({
      data: {
        members: [
          { userId: "ana", displayName: "Ana" },
          { userId: "ben", displayName: "Ben" },
          { userId: "chen", displayName: "Chen" },
        ],
      },
    } as never);
    renderPage("AGENT_HARNESS_CODEX", true);
    const user = userEvent.setup();
    const rotation = await screen.findByRole("switch", { name: "Round robin" });
    await waitFor(() => expect(rotation).toBeEnabled());
    await user.click(rotation);
    const save = screen.getByRole("button", { name: "Save assignment" });
    expect(save).toBeDisabled();
    for (const name of ["Chen", "Ana", "Ben"]) {
      await user.click(screen.getByRole("checkbox", { name: `Include ${name}` }));
    }
    await user.click(screen.getByRole("button", { name: "Move Chen down" }));
    await user.click(screen.getByRole("button", { name: "Move Ben up" }));
    expect(
      within(screen.getByRole("list", { name: "Rotation order" }))
        .getAllByRole("listitem")
        .map((row) => row.textContent),
    ).toEqual([expect.stringContaining("Ana"), expect.stringContaining("Ben"), expect.stringContaining("Chen")]);
    await user.click(save);
    await waitFor(() =>
      expect(saveAssignment).toHaveBeenLastCalledWith({
        codexAssignmentMode: "round_robin",
        codexAssignmentMemberIds: ["ana", "ben", "chen"],
      }),
    );
    await user.click(screen.getByRole("switch", { name: "Round robin" }));
    await user.click(save);
    await waitFor(() =>
      expect(saveAssignment).toHaveBeenLastCalledWith({
        codexAssignmentMode: "",
        codexAssignmentMemberIds: ["ana", "ben", "chen"],
      }),
    );
  });

  it("requires an eligible member and update permission to enable rotation", async () => {
    vi.mocked(factoriesListFactoryOwnerEligibility).mockResolvedValue({ data: { members: [] } } as never);
    const first = renderPage("AGENT_HARNESS_CODEX", true);
    await screen.findByText("Connect at least one member to enable round robin.");
    expect(screen.getByRole("switch", { name: "Round robin" })).toBeDisabled();
    first.unmount();
    setCanUpdate(false);
    vi.mocked(factoriesListFactoryOwnerEligibility).mockResolvedValue({
      data: { members: [{ userId: "other", eligible: true }] },
    } as never);
    renderPage("AGENT_HARNESS_CODEX", true);
    expect(await screen.findByRole("switch", { name: "Round robin" })).toBeDisabled();
    expect(saveAssignment).not.toHaveBeenCalled();
  });

  it("can disable rotation after all selected members disconnect", async () => {
    vi.mocked(factoriesListFactoryOwnerEligibility).mockResolvedValue({
      data: { members: [{ userId: "other", eligible: false }] },
    } as never);
    renderPage("AGENT_HARNESS_CODEX", true, undefined, {
      codexAssignmentMode: "round_robin",
      codexAssignmentMemberIds: ["other"],
    });
    const user = userEvent.setup();
    expect(await screen.findByRole("switch", { name: "Round robin" })).toBeEnabled();
    await user.click(screen.getByRole("switch", { name: "Round robin" }));
    await user.click(screen.getByRole("button", { name: "Save assignment" }));
    await waitFor(() =>
      expect(saveAssignment).toHaveBeenCalledWith({ codexAssignmentMode: "", codexAssignmentMemberIds: ["other"] }),
    );
  });

  it("clears an unsaved assignment when the workspace changes", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = renderPage("AGENT_HARNESS_CODEX", true, client);
    const user = userEvent.setup();
    const rotation = await screen.findByRole("switch", { name: "Round robin" });
    await waitFor(() => expect(rotation).toBeEnabled());
    await user.click(rotation);
    await user.click(screen.getByRole("checkbox", { name: "Include Other member" }));
    expect(screen.getByRole("button", { name: "Save assignment" })).toBeEnabled();
    view.rerender(modelsPage("AGENT_HARNESS_CODEX", true, client, undefined, "another-workspace"));
    expect(screen.getByRole("switch", { name: "Round robin" })).not.toBeChecked();
    expect(screen.getByRole("button", { name: "Save assignment" })).toBeDisabled();
    expect(saveAssignment).not.toHaveBeenCalled();
  });
}
