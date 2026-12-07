import type { ReactNode } from "react";
import { useResumeTeamAction, useSettingPlanAccess } from "@/hooks/useSettingPlanAccess";
import { TeamUpgradeAction } from "../TeamUpgradeAction";

export function MachinePlanAction({
  organizationId,
  label,
  resumeAction,
  onResume,
  children,
}: {
  organizationId: string;
  label: string;
  resumeAction?: string;
  onResume?: () => void;
  children: ReactNode;
}) {
  const access = useSettingPlanAccess(organizationId, "own_machines");
  useResumeTeamAction(resumeAction, access.granted, onResume);
  if (access.loading) return <span role="status">Checking fleet access…</span>;
  if (!access.restricted) return children;
  return (
    <TeamUpgradeAction
      organizationId={organizationId}
      feature="own_machines"
      label={label}
      resumeAction={resumeAction}
      fallback={<span>Your plan does not include your own machines.</span>}
    />
  );
}
