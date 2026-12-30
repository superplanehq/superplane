import { expect, it } from "bun:test";
import { buildDuplicatedNodes } from "./duplicate-nodes";

it("copies ordinary settings but omits saved values from a bulk selection", () => {
  const marker = { "$superplane.keep": "field:opaque" };
  const { newNodes, nodeIdMap } = buildDuplicatedNodes(
    [
      { id: "render", configuration: { key: "DEMO", value: marker } },
      { id: "unknown", configuration: { "$superplane.keep": "node:opaque" } },
    ],
    ["render", "unknown"],
  );
  expect(newNodes.map((node) => node.configuration)).toEqual([{ key: "DEMO" }, undefined]);
  expect(newNodes.map((node) => node.id)).toEqual([nodeIdMap.render, nodeIdMap.unknown]);
  expect(nodeIdMap.render).not.toBe("render");
});
