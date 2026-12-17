import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, describe, expect, it, vi } from "bun:test";
import { client } from "@/api-client/client.gen";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { ReviewRequestSettingsPopup } from "./ReviewRequestSettingsPopup";
import { renderSettings, waitForPopupDismissal } from "./ReviewRequestSettingsPopup.testHelpers";

beforeAll(() => {
  client.setConfig({ baseUrl: "http://localhost" });
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.setPointerCapture ??= () => {};
  Element.prototype.releasePointerCapture ??= () => {};
  Element.prototype.scrollIntoView ??= () => {};
});
afterEach(() => vi.restoreAllMocks());

describe("Review request production settings", () => {
  it("retries failed settings loads while YAML-managed settings remain read-only", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <MemoryRouter>
          <FactoriesLayoutContext.Provider
            value={{
              organizationId: "org-1",
              factoryId: "factory-1",
              factoryKey: "RF",
              factories: [],
              factory: { configurationSource: { enabled: true } },
              openCreateWorkOrder: vi.fn(),
            }}
          >
            <ReviewRequestSettingsPopup
              organizationId="org-1"
              factoryId="factory-1"
              canvasId="review-request-app"
              graph={{ nodes: [], edges: [] }}
              error
              reviewers={[]}
              onRetry={onRetry}
              onSaveNode={vi.fn(async () => {})}
              onClose={vi.fn()}
            />
          </FactoriesLayoutContext.Provider>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(retry).toBeEnabled();
    await user.click(retry);
    expect(onRetry).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("review-request-settings-save")).toBeDisabled();
  });

  it("keeps reviewer lookup retries available while YAML manages the saved fallback", async () => {
    const user = userEvent.setup();
    const settings = renderSettings({ yamlManaged: true, failReviewers: true });
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.getByRole("combobox", { name: "Fallback reviewer" })).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Minimum severity for review" })).toBeDisabled();
    expect(screen.getByRole("textbox", { name: "Additional instructions" })).toBeDisabled();
    for (const control of screen.getAllByRole("switch")) expect(control).toBeDisabled();
    expect(screen.getByTestId("review-request-settings-save")).toBeDisabled();
    const requests = settings.reviewerRequests.length;
    expect(retry).toBeEnabled();
    await user.click(retry);
    await waitFor(() => expect(settings.reviewerRequests.length).toBeGreaterThan(requests));
  });

  it("keeps legacy settings editable and explains the canvas upgrade before enabling checks", async () => {
    const user = userEvent.setup();
    const settings = renderSettings({ legacy: true });
    const instructions = await screen.findByRole("textbox", { name: "Additional instructions" });
    expect(screen.getByRole("combobox", { name: "Minimum severity for review" })).toBeDisabled();
    fireEvent.change(instructions, { target: { value: "Prefer the security owner." } });
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(1));
    expect(savedConfiguration(settings, "select-reviewers")?.additionalInstructions).toBe("Prefer the security owner.");
    settings.reload();
    await user.click(await screen.findByRole("switch", { name: "Publish PR check" }));
    await user.click(screen.getByTestId("review-request-settings-save"));
    expect(await screen.findByRole("alert")).toHaveTextContent("admin reset");
    expect(savedConfiguration(settings, "select-reviewers")?.publishPRCheck).toBe(false);
  });
  it("saves agent settings and clears instructions through reload after a failed commit with the flag off", async () => {
    const user = userEvent.setup();
    const settings = renderSettings({ failSave: true });
    const fallback = await screen.findByRole("combobox", { name: "Fallback reviewer" });
    await waitFor(() => expect(screen.getByTestId("review-request-settings-save")).toBeEnabled());
    expect(fallback).toHaveTextContent("saved-reviewer");
    const threshold = screen.getByRole("combobox", { name: "Minimum severity for review" });
    const security = await screen.findByRole("checkbox", { name: "Security" });
    const compatibility = screen.getByRole("checkbox", { name: "API compatibility" });
    expect(security).toBeChecked();
    expect(compatibility).toBeChecked();
    await user.click(security);
    expect(compatibility).toBeDisabled();
    expect(threshold).toHaveTextContent("Caution");
    await user.click(threshold);
    await user.click(screen.getByRole("option", { name: "Critical" }));
    await waitForPopupDismissal();
    expect(screen.getByRole("tab", { name: "Configuration" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Runs" })).toBeInTheDocument();
    const instructions = screen.getByRole("textbox", { name: "Additional instructions" });
    expect(instructions).toHaveValue("");
    const value = "Prefer the security owner. Explain ownership using {{ example }} literally.";
    fireEvent.change(instructions, { target: { value } });
    fireEvent.blur(instructions);
    expect(
      settings.stored().spec?.nodes?.find((node) => node.id === "select-reviewers")?.configuration
        ?.additionalInstructions,
    ).toBeUndefined();
    const publishCheck = screen.getByRole("switch", { name: "Publish PR check" });
    expect(publishCheck).not.toBeChecked();
    await user.click(publishCheck);
    await user.click(fallback);
    await user.click(screen.getByRole("option", { name: "None" }));
    await waitForPopupDismissal();
    await user.click(screen.getByTestId("field-model-hosted-model"));
    await user.hover(screen.getByTestId("field-model-hosted-model-list"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "openai/gpt-5.4" }));
    await user.hover(screen.getByTestId("field-model-hosted-thinking"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Medium" }));
    await user.keyboard("{Escape}");
    await waitForPopupDismissal();
    await user.click(screen.getByTestId("review-request-settings-save"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not commit settings");
    expect(settings.onClose).not.toHaveBeenCalled();
    expect(instructions).toHaveValue(value);
    expect(screen.getByRole("combobox", { name: "Fallback reviewer" })).toHaveTextContent("None");
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(1));
    expect(settings.stored().spec?.nodes?.find((node) => node.id === "select-reviewers")?.configuration).toMatchObject({
      fallbackReviewer: "",
      reviewThreshold: "critical",
      reviewChecks: ["api-compatibility"],
      model: "hosted::openai::gpt-5.4",
      thinkingLevel: "medium",
      additionalInstructions: value,
      publishPRCheck: true,
      steps: [{ name: "Select reviewers", type: "prompt", prompt: "Managed reviewer policy" }],
    });
    settings.reload();
    expect(await screen.findByRole("combobox", { name: "Minimum severity for review" })).toHaveTextContent("Critical");
    expect(await screen.findByRole("checkbox", { name: "API compatibility" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Security" })).not.toBeChecked();
    expect(await screen.findByRole("combobox", { name: "Fallback reviewer" })).toHaveTextContent("None");
    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("gpt-5.4");
    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("Medium");
    expect(screen.getByRole("textbox", { name: "Additional instructions" })).toHaveValue(value);
    expect(screen.getByRole("switch", { name: "Publish PR check" })).toBeChecked();
    await user.click(screen.getByRole("switch", { name: "Publish PR check" }));
    for (const next of ["Prefer the API owner and explain the evidence.", ""]) {
      fireEvent.change(screen.getByRole("textbox", { name: "Additional instructions" }), { target: { value: next } });
      await user.click(screen.getByTestId("review-request-settings-save"));
      await waitFor(() =>
        expect(
          settings.stored().spec?.nodes?.find((node) => node.id === "select-reviewers")?.configuration
            ?.additionalInstructions,
        ).toBe(next),
      );
      settings.reload();
      expect(await screen.findByRole("textbox", { name: "Additional instructions" })).toHaveValue(next);
      expect(screen.getByRole("switch", { name: "Publish PR check" })).not.toBeChecked();
      expect(savedConfiguration(settings, "select-reviewers")?.publishPRCheck).toBe(false);
      expect(savedConfiguration(settings, "pr-check-pending")?.enabled).toBe(false);
    }
  });

  it("keeps partial selections and includes future checks after reselecting all checks", async () => {
    const user = userEvent.setup();
    const checks = [
      { name: "Blast radius", id: "risk" },
      { name: "Performance", id: "performance" },
      { name: "Security", id: "security" },
      { name: "Drift from Specification", id: "drift" },
      { name: "Reversibility", id: "reversibility" },
    ];
    const mergeCheckSteps = checks.map(({ name, id }) => ({
      name,
      type: "prompt" as const,
      prompt: `Merge check: ${id}.`,
    }));
    const settings = renderSettings({ mergeCheckSteps });
    async function expectSelectedChecks(reversibilitySelected: boolean) {
      const field = within(await screen.findByRole("group", { name: "Merge confidence checks" }));
      for (const { name } of checks) {
        const checkbox = await field.findByRole("checkbox", { name });
        if (name === "Reversibility" && !reversibilitySelected) {
          expect(checkbox).not.toBeChecked();
        } else {
          expect(checkbox).toBeChecked();
        }
      }
    }

    await expectSelectedChecks(true);
    expect(screen.queryByRole("checkbox", { name: "All checks" })).not.toBeInTheDocument();
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(1));
    expect(savedConfiguration(settings, "select-reviewers")?.reviewChecks).toEqual([]);

    settings.reload();
    await user.click(await screen.findByRole("checkbox", { name: "Reversibility" }));
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(2));
    expect(savedConfiguration(settings, "select-reviewers")?.reviewChecks).toEqual([
      "risk",
      "performance",
      "security",
      "drift",
    ]);

    settings.reload();
    await expectSelectedChecks(false);
    await user.click(screen.getByRole("checkbox", { name: "Reversibility" }));
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(3));
    expect(savedConfiguration(settings, "select-reviewers")?.reviewChecks).toEqual([]);

    mergeCheckSteps.push({ name: "API compatibility", type: "prompt", prompt: "Merge check: api-compatibility." });
    settings.reload();
    expect(await screen.findByRole("checkbox", { name: "API compatibility" })).toBeChecked();
  });

  it("uses every reported check when a custom automation is the source", async () => {
    const user = userEvent.setup();
    const settings = renderSettings({ customSource: true, savedReviewChecks: ["security"] });
    expect(await screen.findByTestId("review-request-checks-from-source")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Merge confidence checks" })).not.toBeInTheDocument();
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(1));
    expect(savedConfiguration(settings, "select-reviewers")?.reviewChecks).toEqual([]);
  });

  it("keeps saved checks when the built-in source has no enabled checks", async () => {
    const user = userEvent.setup();
    const settings = renderSettings({ mergeCheckSteps: [], savedReviewChecks: ["security"] });
    expect(await screen.findByRole("checkbox", { name: "security" })).toBeChecked();
    expect(screen.queryByTestId("review-request-checks-from-source")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(1));
    expect(savedConfiguration(settings, "select-reviewers")?.reviewChecks).toEqual(["security"]);
  });

  it("publishes review findings to selected destinations and keeps the choices through off, reload, and save", async () => {
    const user = userEvent.setup();
    const settings = renderSettings();
    const publish = await screen.findByRole("switch", { name: "Publish review findings" });
    expect(publish).not.toBeChecked();
    expect(screen.queryByRole("checkbox", { name: "PR body" })).not.toBeInTheDocument();
    await user.click(publish);
    expect(screen.getByRole("checkbox", { name: "PR body" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "PR comment" })).not.toBeChecked();
    await user.click(screen.getByRole("checkbox", { name: "PR body" }));
    expect(screen.getByRole("alert")).toHaveTextContent("Select at least one destination.");
    expect(screen.getByTestId("review-request-settings-save")).toBeDisabled();
    await user.click(screen.getByRole("checkbox", { name: "PR comment" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Additional instructions" }), {
      target: { value: "Prefer the API owner." },
    });
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(1));
    expect(savedConfiguration(settings, "select-reviewers")).toMatchObject({
      publishReviewFindings: true,
      reviewFindingsBody: false,
      reviewFindingsComment: true,
      reviewFindingsCommentActivationGeneration: 2,
    });
    expect(savedConfiguration(settings, "select-reviewers")?.additionalInstructions).toBe("Prefer the API owner.");
    expect(savedConfiguration(settings, "findings-body")).toMatchObject({
      enabled: false,
      sectionKey: "review-request",
    });
    expect(savedConfiguration(settings, "findings-comment")).toMatchObject({ enabled: true, activationGeneration: 2 });

    settings.reload();
    await user.click(await screen.findByRole("switch", { name: "Publish review findings" }));
    expect(screen.queryByRole("checkbox", { name: "PR comment" })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Additional instructions" }), { target: { value: "" } });
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(savedConfiguration(settings, "findings-comment")?.enabled).toBe(false));
    expect(savedConfiguration(settings, "select-reviewers")).toMatchObject({
      publishReviewFindings: false,
      reviewFindingsBody: false,
      reviewFindingsComment: true,
      additionalInstructions: "",
    });

    settings.reload();
    await user.click(await screen.findByRole("switch", { name: "Publish review findings" }));
    expect(screen.getByRole("checkbox", { name: "PR body" })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "PR comment" })).toBeChecked();
    await user.click(screen.getByTestId("review-request-settings-save"));
    // Enabling again starts a new activation, so earlier attempts cannot write.
    await waitFor(() =>
      expect(savedConfiguration(settings, "findings-comment")).toMatchObject({
        enabled: true,
        activationGeneration: 3,
      }),
    );
    expect(savedConfiguration(settings, "select-reviewers")?.additionalInstructions).toBe("");
  });

  it("asks for admin reset before older installations publish review findings", async () => {
    const user = userEvent.setup();
    const settings = renderSettings({ legacy: true });
    await user.click(await screen.findByRole("switch", { name: "Publish review findings" }));
    await user.click(screen.getByTestId("review-request-settings-save"));
    expect(await screen.findByRole("alert")).toHaveTextContent("admin reset");
    expect(savedConfiguration(settings, "select-reviewers")?.publishReviewFindings).toBeUndefined();
  });

  it("combines workspace repository reviewers without duplicates and preserves the saved fallback on lookup failure", async () => {
    const user = userEvent.setup();
    const settings = renderSettings();
    await screen.findByRole("combobox", { name: "Fallback reviewer" });
    await waitFor(() => expect(settings.reviewerRequests).toContain("acme/second"));
    expect(new Set(settings.reviewerRequests)).toEqual(new Set(["acme/main", "acme/second"]));
    await user.click(screen.getByRole("combobox", { name: "Fallback reviewer" }));
    expect(screen.getAllByRole("option").filter((option) => option.textContent?.toLowerCase() === "alex")).toHaveLength(
      1,
    );
    await user.click(screen.getByRole("option", { name: "sam" }));
    await waitForPopupDismissal();
    await user.click(screen.getByTestId("review-request-settings-save"));
    await waitFor(() => expect(settings.onClose).toHaveBeenCalledTimes(1));
    expect(
      settings.stored().spec?.nodes?.find((node) => node.id === "select-reviewers")?.configuration?.fallbackReviewer,
    ).toBe("sam");
    settings.view.unmount();
    settings.fetchMock.mockRestore();
    renderSettings({ failReviewers: true });
    expect(await screen.findByRole("combobox", { name: "Fallback reviewer" })).toHaveTextContent("saved-reviewer");
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load GitHub reviewers");
    expect(screen.getByRole("button", { name: "Try again" })).toBeEnabled();
  });

  it("pauses new reports without publishing unsaved fallback changes", async () => {
    const user = userEvent.setup();
    const settings = renderSettings();
    await user.click(await screen.findByRole("combobox", { name: "Fallback reviewer" }));
    await user.click(screen.getByRole("option", { name: "None" }));
    await waitForPopupDismissal();
    fireEvent.change(screen.getByRole("textbox", { name: "Additional instructions" }), {
      target: { value: "Unsaved ownership preference." },
    });
    await user.click(screen.getByRole("button", { name: "Review request menu" }));
    await user.click(screen.getByRole("menuitem", { name: "Pause Review request" }));
    await waitFor(() =>
      expect(
        settings.stored().spec?.nodes?.find((node) => node.id === "review-request-trigger")?.configuration?.enabled,
      ).toBe(false),
    );
    expect(
      settings.stored().spec?.nodes?.find((node) => node.id === "select-reviewers")?.configuration?.fallbackReviewer,
    ).toBe("saved-reviewer");
    expect(
      settings.stored().spec?.nodes?.find((node) => node.id === "select-reviewers")?.configuration
        ?.additionalInstructions,
    ).toBeUndefined();
    expect(
      within(screen.getByRole("region", { name: "Review request configuration" })).getByRole("status"),
    ).toHaveTextContent("paused");
  });

  it("shows the applied decision and retries selection from Runs after a retry error", async () => {
    const user = userEvent.setup();
    const settings = renderSettings({ failRetry: true, initialPath: "/?automationTab=runs&automationRun=run-1" });
    const summary = await screen.findByRole("region", { name: "Review decision" });
    expect(summary).toHaveTextContent("Ownership review is required for a cautious report.");
    expect(summary).toHaveTextContent("sam: Owns the changed package.");
    expect(summary).not.toHaveTextContent("Agent decision before application.");
    await user.click(screen.getByRole("button", { name: "Retry run" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not retry selection");
    await user.click(screen.getByRole("button", { name: "Retry run" }));
    await waitFor(() => expect(settings.retryRequests).toHaveLength(2));
    await waitFor(() => expect(screen.queryByRole("region", { name: "Review decision" })).not.toBeInTheDocument());
  });
});

function savedConfiguration(settings: ReturnType<typeof renderSettings>, nodeId: string) {
  return settings.stored().spec?.nodes?.find((node) => node.id === nodeId)?.configuration;
}
