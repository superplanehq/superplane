import { describe, expect, it } from "bun:test";

import { sshMapper, SSH_STATE_REGISTRY } from "./ssh";
import type {
  ComponentBaseContext,
  ExecutionDetailsContext,
  ExecutionInfo,
  NodeInfo,
  OutputPayload,
  SubtitleContext,
} from "./types";

function buildNode(configuration: Record<string, unknown> = {}): NodeInfo {
  return {
    id: "node-1",
    name: "SSH",
    componentName: "ssh",
    isCollapsed: true,
    configuration,
    metadata: {},
  };
}

function buildOutput(data: unknown): OutputPayload {
  return {
    type: "ssh.command.executed",
    timestamp: new Date().toISOString(),
    data,
  };
}

function buildExecution({
  metadata = {},
  outputs,
  state = "STATE_FINISHED",
  result = "RESULT_PASSED",
  resultReason = "RESULT_REASON_OK",
  resultMessage = "",
  updatedAt = new Date().toISOString(),
}: {
  metadata?: Record<string, unknown>;
  outputs?: { success?: OutputPayload[]; failed?: OutputPayload[]; default?: OutputPayload[] };
  state?: ExecutionInfo["state"];
  result?: ExecutionInfo["result"];
  resultReason?: ExecutionInfo["resultReason"];
  resultMessage?: string;
  updatedAt?: string;
}): ExecutionInfo {
  return {
    id: "exec-1",
    createdAt: new Date().toISOString(),
    updatedAt,
    state,
    result,
    resultReason,
    resultMessage,
    metadata,
    configuration: {},
    rootEvent: undefined,
    outputs,
  };
}

describe("SSH_STATE_REGISTRY", () => {
  it("uses failed output payload exit codes", () => {
    const execution = buildExecution({
      outputs: {
        failed: [buildOutput({ exitCode: 23, stderr: "boom" })],
      },
    });

    expect(SSH_STATE_REGISTRY.getState(execution)).toBe("failed");
  });

  it("accepts string exit codes from metadata", () => {
    const execution = buildExecution({
      metadata: {
        result: {
          exitCode: "0",
        },
      },
    });

    expect(SSH_STATE_REGISTRY.getState(execution)).toBe("success");
  });

  it("falls back to success when no exit code can be inferred", () => {
    const execution = buildExecution({
      metadata: {},
      outputs: {},
    });

    expect(SSH_STATE_REGISTRY.getState(execution)).toBe("success");
  });
});

function buildComponentCtx(node: NodeInfo): ComponentBaseContext {
  return {
    nodes: [node],
    node,
    componentDefinition: {
      name: "ssh",
      label: "SSH Command",
      description: "",
      icon: "terminal",
      color: "blue",
    },
    lastExecutions: [],
    currentUser: undefined,
    actions: { invokeNodeExecutionHook: async () => {} },
  };
}

describe("sshMapper metadata preview", () => {
  it("shows joined commands", () => {
    const node = buildNode({
      host: "example.com",
      username: "root",
      commands: "echo hi\nls -la",
    });

    const props = sshMapper.props(buildComponentCtx(node));

    expect(props.metadata).toContainEqual({ icon: "terminal", label: "echo hi && ls -la" });
  });

  it("shows commands for leftover file-mode configs that still have them", () => {
    const node = buildNode({
      host: "example.com",
      username: "root",
      commandSource: "file",
      commandFile: "scripts/deploy.sh",
      commands: "echo leftover",
    });

    const props = sshMapper.props(buildComponentCtx(node));

    expect(props.metadata).toContainEqual({ icon: "terminal", label: "echo leftover" });
    expect(props.metadata).not.toContainEqual({ icon: "file-code", label: "scripts/deploy.sh" });
  });
});

describe("sshMapper", () => {
  it("lists retry details before the failed output details when metadata result is missing", () => {
    const node = buildNode({
      connectionRetry: { enabled: true, retries: 3 },
      executionRetry: { enabled: true, retries: 4 },
    });
    const ctx: ExecutionDetailsContext = {
      nodes: [node],
      node,
      execution: buildExecution({
        metadata: {
          host: "example.com",
          user: "root",
          attempt: 1,
          executionAttempt: 2,
        },
        outputs: {
          failed: [buildOutput({ exitCode: 7, stdout: "ok", stderr: "boom" })],
          success: [buildOutput({ exitCode: 0, stdout: "success" })],
          default: [buildOutput({ exitCode: 1, stdout: "default" })],
        },
      }),
    };

    const details = sshMapper.getExecutionDetails(ctx);
    expect(Object.keys(details)).toEqual([
      "Host",
      "Started at",
      "Finished at",
      "Connection retry",
      "Execution retry",
      "Exit code",
      "Stdout",
      "Stderr",
    ]);
    expect(details).toMatchObject({
      Host: "root@example.com",
      "Connection retry": "1 / 3",
      "Execution retry": "2 / 4",
      "Exit code": "7",
      Stdout: "ok",
      Stderr: "boom",
    });
  });

  it.each([
    {
      name: "uses lowercase fields and numeric zero from success before default",
      outputs: {
        failed: [buildOutput("invalid")],
        success: [
          buildOutput({ exitCode: 0, ExitCode: 1, stdout: "ok", Stdout: "old", stderr: "warning", Stderr: "old" }),
        ],
        default: [buildOutput({ exitCode: 2, stdout: "default" })],
      },
      expected: { "Exit code": "0", Stdout: "ok", Stderr: "warning" },
    },
    {
      name: "reads uppercase fields and converts a string exit code from default before metadata",
      outputs: { default: [buildOutput({ ExitCode: " 07 ", Stdout: "ok", Stderr: "warning" })] },
      expected: { "Exit code": "7", Stdout: "ok", Stderr: "warning" },
    },
    {
      name: "uses metadata when no output object is valid and omits empty lowercase streams",
      outputs: { failed: [buildOutput(null)], success: [buildOutput("invalid")], default: [buildOutput(1)] },
      expected: { "Exit code": "9" },
    },
    {
      name: "keeps a selected empty output object instead of falling back",
      outputs: { success: [buildOutput({})], default: [buildOutput({ exitCode: 2, stdout: "default" })] },
      expected: {},
    },
  ])("$name", ({ outputs, expected }) => {
    const node = buildNode();
    const execution = buildExecution({
      outputs,
      metadata: { result: { exitCode: 9, stdout: "", Stdout: "old", stderr: "", Stderr: "old" } },
    });

    expect(sshMapper.getExecutionDetails({ nodes: [node], node, execution })).toEqual({
      "Started at": expect.any(String),
      "Finished at": expect.any(String),
      ...expected,
    });
  });

  it("renders exit code in subtitle from the failed output payload", () => {
    const node = buildNode();
    const ctx: SubtitleContext = {
      node,
      execution: buildExecution({
        outputs: {
          failed: [buildOutput({ exitCode: 2 })],
        },
      }),
    };

    const subtitle = sshMapper.subtitle(ctx);
    expect(typeof subtitle).not.toBe("string");
  });
});
