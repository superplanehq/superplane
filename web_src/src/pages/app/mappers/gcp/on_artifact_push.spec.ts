import { describe, expect, it } from "bun:test";

import type { EventInfo, TriggerEventContext } from "../types";
import type { ArtifactPushData } from "./artifact_registry";
import { onArtifactPushTriggerRenderer } from "./on_artifact_push";

function event(data?: ArtifactPushData): EventInfo {
  return {
    id: "evt-1",
    createdAt: "2026-01-01T00:00:00Z",
    nodeId: "node-1",
    type: "gcp.artifactregistry.onArtifactPush",
    data,
  };
}

describe("onArtifactPushTriggerRenderer.getTitleAndSubtitle", () => {
  const cases: [string, EventInfo, string][] = [
    [
      "prefers the digest field and displays eight SHA-256 characters",
      event({
        digest: "host/project/repository/image@sha256:1234567890abcdef",
        tag: "host/project/repository/image:latest",
      }),
      "Pushed image@12345678",
    ],
    [
      "uses the tag when the digest has no path",
      event({ digest: "https://host/", tag: "host/project/repository/image:latest" }),
      "Pushed image:latest",
    ],
    [
      "keeps a twelve-character tag and trims whitespace and HTTPS",
      event({ tag: "  https://host/project/repository/image:abcdefghijkl  " }),
      "Pushed image:abcdefghijkl",
    ],
    [
      "shortens a longer tag on a nested image and strips HTTP",
      event({ tag: "http://host/project/repository/team/image:abcdefghijklm" }),
      "Pushed image:abcdefghijkl...",
    ],
    [
      "splits at the first at-sign before considering colons",
      event({ digest: "host/project/repository/image:latest@sha256:1234567890abcdef@extra" }),
      "Pushed image:latest@12345678",
    ],
    [
      "uses generic truncation for a non-SHA-256 digest",
      event({ digest: "host/project/repository/image@sha512:1234567890" }),
      "Pushed image@sha512:12345...",
    ],
    [
      "treats a colon before the final slash as part of the image path",
      event({ tag: "host/project/repository/team:variant/image" }),
      "Pushed image",
    ],
    ["uses the image name for an empty digest", event({ digest: "host/project/repository/image@" }), "Pushed image"],
    ["uses the image name for an empty tag", event({ tag: "host/project/repository/image:" }), "Pushed image"],
    [
      "keeps a short path without shortening its reference",
      event({ digest: "https://host/project/image@sha256:1234567890abcdef" }),
      "Pushed project/image@sha256:1234567890abcdef",
    ],
    [
      "uses the path when its image segment is empty",
      event({ tag: "host/project/repository/" }),
      "Pushed project/repository/",
    ],
    ["uses the default title without a slash", event({ tag: "host" }), "Pushed artifact image"],
    ["uses the default title without references", event({}), "Pushed artifact image"],
    ["uses the default title without event data", event(), "Pushed artifact image"],
    ["uses the default title without an event", undefined, "Pushed artifact image"],
  ];

  it.each(cases)("%s", (_description, event, expectedTitle) => {
    const context: TriggerEventContext = { event };
    expect(onArtifactPushTriggerRenderer.getTitleAndSubtitle(context).title).toBe(expectedTitle);
  });
});
