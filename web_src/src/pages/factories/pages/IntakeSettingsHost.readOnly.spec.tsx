import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import {
  DATADOG_INTAKE,
  SENTRY_INTAKE,
  renderHost,
  resetHostMocks,
  updateIntake,
} from "./IntakeSettingsHost.spec.fixtures";
import { useIntegrationResources } from "./intakeSettingsHostSpecMocks";

describe("YAML-managed intake lookup recovery", () => {
  beforeEach(resetHostMocks);

  it.each([SENTRY_INTAKE, DATADOG_INTAKE])(
    "retries $source.id lookups while preserving read-only settings",
    async (intake) => {
      const user = userEvent.setup();
      const refetch = vi.fn();
      useIntegrationResources.mockReturnValue({ data: [], isLoading: false, isError: true, refetch });
      const view = renderHost({ intake, yamlManaged: true });
      const retries = screen.getAllByRole("button", { name: "Try again" });
      for (const retry of retries) {
        expect(retry).toBeEnabled();
        await user.click(retry);
      }
      expect(refetch).toHaveBeenCalledTimes(retries.length);
      view.unmount();
      useIntegrationResources.mockReturnValue({
        data: [{ id: "payments", name: "Payments" }],
        isLoading: false,
        isError: false,
        refetch,
      });
      renderHost({ intake, yamlManaged: true });
      for (const option of screen.getAllByRole("option")) expect(option).toBeDisabled();
      for (const checkbox of screen.getAllByRole("checkbox")) expect(checkbox).toBeDisabled();
      expect(screen.queryByTestId("intake-source-settings-save")).not.toBeInTheDocument();
      expect(updateIntake).not.toHaveBeenCalled();
    },
  );
});
