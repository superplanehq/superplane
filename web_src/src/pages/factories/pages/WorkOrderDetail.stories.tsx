import type { Meta, StoryObj } from "@storybook/react-vite";

import type { FactoriesWorkOrder } from "@/api-client";
import { FactoriesHarness } from "../__fixtures__/FactoriesHarness";
import {
  defaultFactoriesFixture,
  DRAFT_WORK_ORDER,
  OPEN_WORK_ORDER,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
  RUNNING_WORK_ORDER,
  CLOSED_WORK_ORDER,
} from "../__fixtures__/factoryPageResponses";
import { WorkOrderDetailPage } from "./WorkOrderDetailPage";

/**
 * Task Detail — full detail view inside the FactoriesLayout.
 * Storybook Overview includes a Mission picker. The live page does not.
 */
const meta = {
  title: "Factories/Pages/Task Detail",
  component: WorkOrderDetailPage,
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof WorkOrderDetailPage>;

export default meta;

type Story = StoryObj<typeof meta>;

function detailPath(orderNumber?: string) {
  return `workspaces/${PRIMARY_FACTORY_KEY}/task/${orderNumber ?? OPEN_WORK_ORDER.number}`;
}

export const Open: Story = {
  render: () => <FactoriesHarness pathSuffix={detailPath()} factoriesFixture={defaultFactoriesFixture} />,
};

export const WithSubtasks: Story = {
  render: () => {
    const parent: FactoriesWorkOrder = {
      id: "deployment-status",
      number: "201",
      key: "RF-201",
      title: "Show deployment status",
      state: "STATE_DRAFT",
    };
    const api: FactoriesWorkOrder = {
      id: "status-api",
      number: "202",
      key: "RF-202",
      title: "Expose deployment status in the API",
      state: "STATE_OPEN",
    };
    const frontend: FactoriesWorkOrder = {
      id: "status-ui",
      number: "203",
      key: "RF-203",
      title: "Display deployment status on the board",
      state: "STATE_DRAFT",
    };
    const orders: FactoriesWorkOrder[] = [
      {
        ...parent,
        description: "Let the release team see the latest deployment status from the board.",
        relationshipSummary: { subtaskCount: 2 },
        relationships: { children: [api, frontend] },
      },
      { ...api, relationships: { parent, blocking: [frontend] } },
      {
        ...frontend,
        relationships: { parent, blockedBy: [api] },
        relationshipSummary: { openBlockerCount: 1 },
      },
    ];
    return (
      <FactoriesHarness
        mode="app"
        pathSuffix={detailPath(parent.number)}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          workOrdersByFactoryId: { ...defaultFactoriesFixture.workOrdersByFactoryId, [PRIMARY_FACTORY_ID]: orders },
        }}
      />
    );
  },
};

export const Running: Story = {
  render: () => (
    <FactoriesHarness pathSuffix={detailPath(RUNNING_WORK_ORDER.number)} factoriesFixture={defaultFactoriesFixture} />
  ),
};

export const Closed: Story = {
  render: () => (
    <FactoriesHarness pathSuffix={detailPath(CLOSED_WORK_ORDER.number)} factoriesFixture={defaultFactoriesFixture} />
  ),
};

/** Draft order with no mission — Overview shows Attach to mission. */
export const NoMission: Story = {
  name: "No mission",
  render: () => (
    <FactoriesHarness pathSuffix={detailPath(DRAFT_WORK_ORDER.number)} factoriesFixture={defaultFactoriesFixture} />
  ),
};
