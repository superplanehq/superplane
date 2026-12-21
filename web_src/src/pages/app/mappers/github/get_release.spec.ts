import { describe, expect, it } from "bun:test";

import type { ExecutionDetailsContext, ExecutionInfo, NodeInfo } from "../types";
import { getReleaseMapper } from "./get_release";

describe("getReleaseMapper.getExecutionDetails", () => {
  it.each([undefined, {}, { default: [] }])("returns no details without default outputs: %j", (outputs) => {
    expect(getReleaseMapper.getExecutionDetails(buildDetailsContext(outputs))).toEqual({});
  });

  it.each([undefined, {}])("keeps the fallback details when release data is missing or empty: %j", (data) => {
    const details = getReleaseMapper.getExecutionDetails(buildDetailsContext({ default: [{ data }] }));

    expect(details).toEqual({ "Retrieved At": "-", "Release URL": "", "Tag Name": "" });
  });

  it("shows false flags and the author login, and omits empty assets", () => {
    const createdAt = new Date().toISOString();
    const details = getReleaseMapper.getExecutionDetails(
      buildDetailsContext(
        { default: [{ data: { author: { login: "octocat" }, draft: false, prerelease: false, assets: [] } }] },
        createdAt,
      ),
    );

    expect(details).toEqual({
      "Retrieved At": new Date(createdAt).toLocaleString(),
      "Release URL": "",
      "Tag Name": "",
      Author: "octocat",
      Draft: "No",
      Prerelease: "No",
    });
  });

  it("shows the first default release details in order", () => {
    const now = Date.now();
    const createdAt = new Date(now).toISOString();
    const publishedAt = new Date(now - 60_000).toISOString();
    const releaseUrl = "https://github.com/testhq/hello/releases/tag/v1.0.0";
    const authorUrl = "https://github.com/octocat";
    const details = getReleaseMapper.getExecutionDetails(
      buildDetailsContext(
        {
          default: [
            {
              data: {
                html_url: releaseUrl,
                tag_name: "v1.0.0",
                name: "First release",
                author: { login: "octocat", html_url: authorUrl },
                draft: true,
                prerelease: true,
                published_at: publishedAt,
                assets: [{ name: "source.zip" }, { name: "source.tar.gz" }],
              },
            },
            { data: { name: "Later release", draft: false } },
          ],
        },
        createdAt,
      ),
    );

    expect(Object.entries(details)).toEqual([
      ["Retrieved At", new Date(createdAt).toLocaleString()],
      ["Release URL", releaseUrl],
      ["Tag Name", "v1.0.0"],
      ["Release Name", "First release"],
      ["Author", authorUrl],
      ["Draft", "Yes"],
      ["Prerelease", "Yes"],
      ["Published At", new Date(publishedAt).toLocaleString()],
      ["Assets", "2"],
    ]);
  });
});

function buildDetailsContext(outputs: ExecutionInfo["outputs"], createdAt = ""): ExecutionDetailsContext {
  const node: NodeInfo = {
    id: "node-1",
    name: "Get release",
    componentName: "github.getRelease",
    isCollapsed: false,
  };

  return {
    nodes: [node],
    node,
    execution: {
      id: "exec-1",
      createdAt,
      updatedAt: createdAt,
      state: "STATE_FINISHED",
      result: "RESULT_PASSED",
      resultReason: "RESULT_REASON_OK",
      resultMessage: "",
      metadata: {},
      configuration: {},
      rootEvent: undefined,
      outputs,
    },
  };
}
