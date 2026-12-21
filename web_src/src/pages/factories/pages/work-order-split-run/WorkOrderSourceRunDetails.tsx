import { useFactoryStageRun } from "@/hooks/useFactoryStageRuns";
import { useMe } from "@/hooks/useMe";
import { useOptionalFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { stageRunTime } from "../../lib/stageRunPresentation";
import type { SplitRunRunRef } from "./splitRunSource";

export function WorkOrderSourceRunDetails({ run }: { run: SplitRunRunRef }) {
  const layout = useOptionalFactoriesLayout();
  if (!layout) return null;
  return <SourceRunStart organizationId={layout.organizationId} factoryId={layout.factoryId} runId={run.runId} />;
}

function SourceRunStart({
  organizationId,
  factoryId,
  runId,
}: {
  organizationId: string;
  factoryId: string;
  runId: string;
}) {
  const query = useFactoryStageRun(organizationId, factoryId, runId);
  const me = useMe(false, organizationId);
  const run = query.data;
  if (!run) return null;
  const actor = run.initiatorId && run.initiatorId === me.data?.id ? "you" : run.initiatorName;
  const time = stageRunTime(run.run?.createdAt);
  return <> · {actor ? `Started by ${actor} at ${time}` : `Started at ${time}`}</>;
}
