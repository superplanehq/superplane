import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import type { ConfigurationField } from "@/api-client";
import { useIntegrationResources } from "@/hooks/useIntegrations";
import { DATADOG_ISSUE_SEARCH_FAILED_NOTICE_ID, INTEGRATION_LIST_NOTICE_TYPE } from "@/lib/integrationListNotice";
import { toTestId } from "@/lib/testID";

import { IntegrationResourceFieldRenderer } from "./IntegrationResourceFieldRenderer";

vi.mock("@/hooks/useIntegrations", () => ({
  useIntegrationResources: vi.fn(),
}));

const mockUseIntegrationResources = vi.mocked(useIntegrationResources);

const EXPRESSION_VALUE = '{{ $["node"].value }}';

function resourceField(): ConfigurationField {
  return {
    name: "channel",
    label: "Channel",
    type: "integration-resource",
    typeOptions: {
      resource: {
        type: "channel",
      },
    },
  };
}

function multiResourceField(togglable: boolean): ConfigurationField {
  return {
    name: "assignees",
    label: "Assignees",
    type: "integration-resource",
    togglable,
    typeOptions: {
      resource: {
        type: "member",
        multi: true,
      },
    },
  };
}

function ControlledRenderer({ initialValue }: { initialValue?: string }) {
  const [value, setValue] = useState<string | string[] | undefined>(initialValue);
  return (
    <>
      <span data-testid="current-value">{typeof value === "string" ? value : ""}</span>
      <IntegrationResourceFieldRenderer
        field={resourceField()}
        value={value}
        onChange={setValue}
        organizationId="org-1"
        integrationId="int-1"
        allowExpressions
      />
    </>
  );
}

beforeEach(() => {
  mockUseIntegrationResources.mockReturnValue({
    data: [
      { id: "resource-1", name: "Resource One" },
      { id: "resource-2", name: "Resource Two" },
    ],
    isLoading: false,
    error: null,
  } as unknown as ReturnType<typeof useIntegrationResources>);
});

describe("IntegrationResourceFieldRenderer", () => {
  it("passes formatted query parameters to the integration resource hook", () => {
    render(
      <IntegrationResourceFieldRenderer
        field={{
          ...resourceField(),
          typeOptions: {
            resource: {
              type: "channel",
              parameters: [
                { name: " scope ", value: " literal ", valueFrom: { field: "scope" } },
                { name: "labels", value: "", valueFrom: { field: "labels" } },
                { name: "limit", valueFrom: { field: "limit" } },
                { name: "archived", valueFrom: { field: "archived" } },
                { name: "emptyText", valueFrom: { field: "emptyText" } },
                { name: "emptyList", valueFrom: { field: "emptyList" } },
                { name: "unset", valueFrom: { field: "unset" } },
                { name: "missing", valueFrom: { field: "missing" } },
                { name: "unsupported", valueFrom: { field: "unsupported" } },
              ],
            },
          },
        }}
        allValues={{
          scope: "fallback",
          labels: ["alpha", "", 2, "beta"],
          limit: 0,
          archived: false,
          emptyText: "",
          emptyList: [""],
          unset: null,
          unsupported: {},
        }}
        value={undefined}
        onChange={vi.fn()}
        organizationId="org-1"
        integrationId="int-1"
      />,
    );

    expect(mockUseIntegrationResources).toHaveBeenLastCalledWith("org-1", "int-1", "channel", {
      scope: " literal ",
      labels: "alpha,2,beta",
      limit: "0",
      archived: "false",
    });
  });

  it("preserves a fixed value when toggling to Expression and back", async () => {
    const user = userEvent.setup();
    render(<ControlledRenderer initialValue="resource-1" />);

    expect(screen.getByTestId("current-value").textContent).toBe("resource-1");

    await user.click(screen.getByRole("tab", { name: "Expression" }));

    expect(screen.getByTestId("current-value").textContent).toBe("resource-1");
    expect(screen.getByRole("textbox")).toHaveValue("resource-1");

    await user.click(screen.getByRole("tab", { name: "Fixed" }));

    expect(screen.getByTestId("current-value").textContent).toBe("resource-1");
  });

  it("preserves an expression value when toggling to Fixed and back", async () => {
    const user = userEvent.setup();
    render(<ControlledRenderer initialValue={EXPRESSION_VALUE} />);

    expect(screen.getByRole("textbox")).toHaveValue(EXPRESSION_VALUE);

    await user.click(screen.getByRole("tab", { name: "Fixed" }));

    expect(screen.getByTestId("current-value").textContent).toBe(EXPRESSION_VALUE);

    await user.click(screen.getByRole("tab", { name: "Expression" }));

    expect(screen.getByRole("textbox")).toHaveValue(EXPRESSION_VALUE);
  });

  it("never clears the value via onChange when switching modes", async () => {
    const user = userEvent.setup();
    const handleChange = vi.fn();
    render(
      <IntegrationResourceFieldRenderer
        field={resourceField()}
        value="resource-1"
        onChange={handleChange}
        organizationId="org-1"
        integrationId="int-1"
        allowExpressions
      />,
    );

    await user.click(screen.getByRole("tab", { name: "Expression" }));
    await user.click(screen.getByRole("tab", { name: "Fixed" }));

    expect(handleChange).not.toHaveBeenCalledWith(undefined);
  });

  it("clears a togglable multi-select to an empty array, not undefined, when the last chip is removed", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <IntegrationResourceFieldRenderer
        field={multiResourceField(true)}
        value={["resource-1"]}
        onChange={onChange}
        organizationId="org-1"
        integrationId="int-1"
      />,
    );

    await user.click(screen.getByTestId("remove-resource-1"));

    expect(onChange).toHaveBeenCalledWith([]);
  });

  it("clears a non-togglable multi-select to undefined when the last chip is removed", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <IntegrationResourceFieldRenderer
        field={multiResourceField(false)}
        value={["resource-1"]}
        onChange={onChange}
        organizationId="org-1"
        integrationId="int-1"
      />,
    );

    await user.click(screen.getByTestId("remove-resource-1"));

    expect(onChange).toHaveBeenCalledWith(undefined);
  });

  it("reports a failed open-issue search without offering that notice as a service", async () => {
    const user = userEvent.setup();
    mockUseIntegrationResources.mockReturnValue({
      data: [
        { id: "checkout", name: "checkout", type: "service" },
        {
          id: DATADOG_ISSUE_SEARCH_FAILED_NOTICE_ID,
          name: "The open-issue search failed. Services found only on open issues are missing.",
          type: INTEGRATION_LIST_NOTICE_TYPE,
        },
      ],
      isLoading: false,
      error: null,
    } as unknown as ReturnType<typeof useIntegrationResources>);

    render(
      <IntegrationResourceFieldRenderer
        field={resourceField()}
        value=""
        onChange={vi.fn()}
        organizationId="org-1"
        integrationId="int-1"
      />,
    );

    expect(
      screen.getByText("The open-issue search failed. Services found only on open issues are missing."),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("combobox"));
    expect(screen.getByText("checkout")).toBeInTheDocument();
    expect(screen.queryByText(DATADOG_ISSUE_SEARCH_FAILED_NOTICE_ID)).not.toBeInTheDocument();
    expect(screen.getByTestId(toTestId("app-installation-resource-field-channel"))).toBeInTheDocument();
  });
});
