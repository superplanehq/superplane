import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import {
  DATADOG_INTAKE,
  permissions,
  renderHost,
  resetHostMocks,
  SENTRY_INTAKE,
  updateIntake,
} from "./IntakeSettingsHost.spec.fixtures";
import { useIntegrationResources } from "./intakeSettingsHostSpecMocks";

const lookups = [
  { name: "Sentry projects", intake: SENTRY_INTAKE, resource: "project", partial: false },
  { name: "Datadog services", intake: DATADOG_INTAKE, resource: "service", partial: false },
  { name: "Datadog environments", intake: DATADOG_INTAKE, resource: "environment", partial: false },
  { name: "partial Datadog services", intake: DATADOG_INTAKE, resource: "service", partial: true },
];

describe.each([
  { reason: "YAML owns settings", yamlManaged: true, canUpdate: true },
  { reason: "update permission is unavailable", yamlManaged: false, canUpdate: false },
])("intake lookup recovery when $reason", ({ yamlManaged, canUpdate }) => {
  beforeEach(() => {
    resetHostMocks();
    updateIntake.mockClear();
  });

  // The existing readOnly suite covers YAML lookup errors and recovered options.
  it.each(yamlManaged ? lookups.filter(({ partial }) => partial) : lookups)(
    "retries $name while settings remain locked",
    async ({ intake, resource, partial }) => {
      permissions.canUpdate = canUpdate;
      const resources = useIntegrationResources.getMockImplementation();
      const refetch = vi.fn();
      useIntegrationResources.mockImplementation((...args: unknown[]) => {
        if (args[1] === intake.integrationId && args[2] === resource) {
          return {
            data: partial
              ? [
                  { id: "checkout", name: "checkout" },
                  { id: "issue-search-failed", type: "list-notice" },
                ]
              : [],
            isLoading: false,
            isError: !partial,
            refetch,
          };
        }
        return resources?.(...args);
      });
      renderHost({ intake, yamlManaged });
      const user = userEvent.setup();
      const retry = screen.getByRole("button", { name: "Try again" });
      expect(retry).toBeEnabled();
      await user.hover(retry);
      expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
      await user.click(retry);
      expect(refetch).toHaveBeenCalledTimes(1);
      for (const control of screen.getAllByRole("checkbox")) expect(control).toBeDisabled();
      for (const option of screen.queryAllByRole("option")) expect(option).toBeDisabled();
      expect(screen.queryByTestId("intake-source-settings-save")).not.toBeInTheDocument();
      expect(updateIntake).not.toHaveBeenCalled();
    },
  );
});
