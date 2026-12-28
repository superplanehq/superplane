import { describe, expect, it } from "bun:test";

import type { ExecutionDetailsContext, ExecutionInfo, NodeInfo, OutputPayload } from "../types";
import { deployReleaseMapper } from "./deploy_release";

const nodeMetadata = { projectName: "Storefront", environmentName: "Production", releaseName: "1.2.3" };

describe("deployReleaseMapper.getExecutionDetails", () => {
  it("prefers the first success payload and displays node names in place of output IDs", () => {
    const details = deployReleaseMapper.getExecutionDetails(
      buildDetailsContext(
        {
          outputs: {
            success: [
              output({
                deploymentId: "success-1",
                taskState: "Success",
                projectId: "Projects-1",
                environmentId: "Environments-1",
                releaseId: "Releases-1",
              }),
              output({ deploymentId: "success-2" }),
            ],
            failed: [output({ deploymentId: "failed-1", duration: "00:01:00" })],
          },
        },
        nodeMetadata,
      ),
    );

    expect(details).toMatchObject({
      "Deployment ID": "success-1",
      "Task State": "Success",
      Project: "Storefront",
      Environment: "Production",
      Release: "1.2.3",
      Duration: "-",
    });
  });

  it.each([
    { name: "only failures are present", success: undefined },
    {
      name: "the first success entry has no data",
      success: [output(undefined), output({ deploymentId: "success-2" })],
    },
    { name: "the first success entry has null data", success: [output(null), output({ deploymentId: "success-2" })] },
  ])("uses the first failed payload when $name", ({ success }) => {
    const details = deployReleaseMapper.getExecutionDetails(
      buildDetailsContext({
        outputs: {
          ...(success && { success }),
          failed: [
            output({ deploymentId: "failed-1", taskState: "Failed", projectId: "Projects-1" }),
            output({ deploymentId: "failed-2" }),
          ],
        },
      }),
    );

    expect(details).toMatchObject({ "Deployment ID": "failed-1", "Task State": "Failed", Project: "Projects-1" });
  });

  it("uses node metadata and the execution creation time when outputs are missing", () => {
    const createdAt = new Date();
    const details = deployReleaseMapper.getExecutionDetails(
      buildDetailsContext({ createdAt: createdAt.toISOString() }, nodeMetadata),
    );

    expect(details).toEqual({
      "Deployment ID": "-",
      "Task State": "-",
      Project: "Storefront",
      Environment: "Production",
      Release: "1.2.3",
      Created: createdAt.toLocaleString(),
      "Completed At": "-",
      Duration: "-",
    });
  });
});

function output(data: unknown): OutputPayload {
  return { type: "octopus.deployment.finished", timestamp: "", data };
}

function buildDetailsContext(
  execution: Partial<ExecutionInfo>,
  metadata?: NodeInfo["metadata"],
): ExecutionDetailsContext {
  const node: NodeInfo = {
    id: "node-1",
    name: "Deploy Release",
    componentName: "octopus.deployRelease",
    isCollapsed: false,
    metadata,
  };

  return {
    nodes: [node],
    node,
    execution: {
      id: "execution-1",
      createdAt: "",
      updatedAt: "",
      state: "STATE_FINISHED",
      result: "RESULT_PASSED",
      resultReason: "RESULT_REASON_OK",
      resultMessage: "",
      metadata: {},
      configuration: {},
      rootEvent: undefined,
      ...execution,
    },
  };
}
