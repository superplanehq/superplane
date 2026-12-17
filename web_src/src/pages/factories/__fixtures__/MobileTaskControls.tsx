import { useQueryClient } from "@tanstack/react-query";
import { useLocation, useSearchParams } from "react-router";
import { canvasKeys } from "@/hooks/useCanvasData";
import { REFUND_LINE_HOTFIX_ID } from "./factoryPageResponses";

export function LocationProbe() {
  const location = useLocation();
  return <div data-testid="mobile-task-location">{`${location.pathname}${location.search}`}</div>;
}

export function TestLineSwitch() {
  const [, setSearchParams] = useSearchParams();
  return (
    <button
      type="button"
      data-testid="mobile-task-test-line"
      onClick={() => setSearchParams({ lineId: REFUND_LINE_HOTFIX_ID })}
    >
      Switch test line
    </button>
  );
}

export function TestDefaultsSave() {
  const client = useQueryClient();
  return (
    <button
      onClick={() =>
        client.setQueryData(canvasKeys.detail("org-1", "app-refund-implementer"), {
          spec: {
            nodes: [{ component: "runnerOpenRouter", configuration: { model: "saved-model", thinkingLevel: "low" } }],
          },
        })
      }
    >
      Save defaults
    </button>
  );
}
