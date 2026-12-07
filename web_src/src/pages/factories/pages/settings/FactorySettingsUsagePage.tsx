import { usePageTitle } from "@/hooks/usePageTitle";
import { useFactoryUsage } from "@/hooks/useFactoryUsage";
import { useUpdateFactory } from "@/hooks/useFactoryData";
import { useBillingProductEnabled } from "@/hooks/useBillingProductEnabled";
import { useResumeTeamAction, useSettingPlanAccess } from "@/hooks/useSettingPlanAccess";
import { TeamUpgradeAction } from "@/pages/organization/settings/TeamUpgradeAction";
import { usePermissions } from "@/contexts/usePermissions";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/ui/switch";
import { getApiErrorMessage } from "@/lib/errors";
import { centsToDollarInput, parseDollarInputToCents } from "@/lib/hostedCredit";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import { formatUsdCents, parseWorkOrderMetric } from "../../lib/workOrderUsage";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { FactorySettingsPageFrame } from "./FactorySettingsCard";
import { HostedCreditSummary } from "@/pages/organization/settings/HostedCreditSummary";
import {
  WorkspaceUsageByMachineTypeTable,
  WorkspaceUsageByModelTable,
  WorkspaceUsageTotals,
} from "./WorkspaceUsageBreakdown";
import { useFactorySettingsLayout } from "./factorySettingsLayoutContext";
import { useEffect, useState } from "react";
import type { FactoriesDescribeFactoryUsageResponse } from "@/api-client";

export function FactorySettingsUsagePage() {
  const { organizationId, factoryId, factory } = useFactorySettingsLayout();
  const { data, isLoading, error } = useFactoryUsage(organizationId, factoryId);

  usePageTitle(["Spending", "Settings", factory.name ?? "Workspace"]);

  return (
    <FactorySettingsPageFrame
      title="Spending"
      subtitle="LLM tokens, VM seconds, and estimated spend for this workspace."
    >
      <FactorySettingsUsageBody data={data} error={error} isLoading={isLoading} />
    </FactorySettingsPageFrame>
  );
}

function FactorySettingsUsageBody({
  data,
  error,
  isLoading,
}: {
  data: FactoriesDescribeFactoryUsageResponse | undefined;
  error: unknown;
  isLoading: boolean;
}) {
  if (isLoading) {
    return <p className="text-[13px] text-muted-foreground">Loading usage...</p>;
  }
  if (error || !data) {
    return <p className="text-[13px] text-destructive">Unable to load usage.</p>;
  }

  return <FactorySettingsUsageReport data={data} />;
}

function FactorySettingsUsageReport({ data }: { data: FactoriesDescribeFactoryUsageResponse }) {
  const billingProductEnabled = useBillingProductEnabled();

  return (
    <div className="flex flex-col gap-4">
      <WorkspaceUsageTotals
        periodDays={data.periodDays ?? 30}
        totalTokens={parseWorkOrderMetric(data.totalTokens)}
        totalCostCents={parseWorkOrderMetric(data.totalCostCents)}
        totalDurationSeconds={parseWorkOrderMetric(data.totalDurationSeconds)}
      />
      {billingProductEnabled ? <HostedSpendLimitCard /> : null}
      {billingProductEnabled ? (
        <HostedCreditSummary
          remainingCreditCents={data.remainingCreditCents}
          grantTotalCents={data.grantTotalCents}
          hostedBilledCents={data.hostedBilledCents}
          remainingCreditWarning={data.remainingCreditWarning}
          cardClassName={`${factoryCardClassName} p-4`}
          labelClassName="workspace-section-label"
          valueClassName="workspace-page-title mt-1"
        />
      ) : null}
      <WorkspaceUsageByModelTable byModel={data.byModel ?? []} />
      <WorkspaceUsageByMachineTypeTable byMachineType={data.byMachineType ?? []} />
    </div>
  );
}

export function HostedSpendLimitCard() {
  const { organizationId, factoryId, factory } = useFactorySettingsLayout();
  const { data } = useFactoryUsage(organizationId, factoryId);
  const { canAct } = usePermissions();
  const canUpdate = canAct("factories", "update");
  const access = useSettingPlanAccess(organizationId, "budgets");
  const updateFactory = useUpdateFactory(organizationId, factoryId);
  const currentBudget = factory.hostedSpendBudgetCents;
  const hasLimit = currentBudget != null;
  const [noLimit, setNoLimit] = useState(!hasLimit);
  const [dollars, setDollars] = useState(() => budgetDollars(currentBudget));
  const limitCents = parseDollarInputToCents(dollars);
  const canSaveLimit = limitCents !== null;

  useEffect(() => {
    setNoLimit(currentBudget == null);
    setDollars(budgetDollars(currentBudget));
  }, [currentBudget]);

  useResumeTeamAction("set-budget", canUpdate && access.granted, () => setNoLimit(false));

  const save = async (budget: number | null) => {
    try {
      await updateFactory.mutateAsync({
        hostedSpendBudgetCents: budget,
      });
      if (budget === null) setNoLimit(true);
      showSuccessToast("Hosted spend limit saved.");
    } catch (error) {
      showErrorToast(getApiErrorMessage(error, "Unable to save hosted spend limit."));
    }
  };

  const handleNoLimitChange = (checked: boolean) => {
    if (checked && hasLimit) {
      void save(null);
      return;
    }
    setNoLimit(checked);
  };
  const canEdit = canUpdate && !access.restricted && !access.loading;
  const canClear = canUpdate && hasLimit;

  return (
    <div className={`${factoryCardClassName} p-4`}>
      <p className="workspace-section-title">Hosted spend limit</p>
      {access.restricted && canUpdate && <WorkspaceBudgetOffer organizationId={organizationId} hasLimit={hasLimit} />}
      <div className="mt-3 flex items-center justify-between gap-3">
        <Label htmlFor="hosted-spend-no-limit" className="text-[13px]">
          No limit
        </Label>
        <Switch
          id="hosted-spend-no-limit"
          checked={noLimit}
          disabled={updateFactory.isPending || !(canEdit || canClear)}
          onCheckedChange={handleNoLimitChange}
        />
      </div>
      {!noLimit ? (
        <div className="mt-3">
          <Label htmlFor="hosted-spend-limit-usd" className="text-[13px]">
            Limit in USD
          </Label>
          <Input
            id="hosted-spend-limit-usd"
            className="mt-1"
            value={dollars}
            placeholder="50.00"
            onChange={(event) => setDollars(event.target.value)}
            disabled={!canEdit || updateFactory.isPending}
          />
          <p className="mt-2 text-[13px] text-muted-foreground">
            Enter an amount in USD. SuperPlane-hosted runs stop when this workspace reaches the limit.
          </p>
        </div>
      ) : (
        <p className="mt-2 text-[13px] text-muted-foreground">
          This workspace can use remaining organization hosted credit.
        </p>
      )}
      <WorkspaceRemainingBudget data={data} />
      {canEdit && !noLimit && (
        <Button
          className="mt-3"
          type="button"
          onClick={() => {
            if (limitCents !== null) void save(limitCents);
          }}
          disabled={updateFactory.isPending || !canSaveLimit}
        >
          {updateFactory.isPending ? "Saving..." : "Save hosted spend limit"}
        </Button>
      )}
    </div>
  );
}

function budgetDollars(budget?: string) {
  return budget == null ? "" : centsToDollarInput(Number(budget));
}

function WorkspaceBudgetOffer({ organizationId, hasLimit }: { organizationId: string; hasLimit: boolean }) {
  return (
    <div className="mt-3">
      <TeamUpgradeAction
        organizationId={organizationId}
        feature="budgets"
        label={hasLimit ? "Change spend limit" : "Set spend limit"}
        resumeAction="set-budget"
        fallback={<p>Your plan does not include workspace spend limits.</p>}
      />
    </div>
  );
}

function WorkspaceRemainingBudget({ data }: { data?: FactoriesDescribeFactoryUsageResponse }) {
  return (
    <>
      {data?.factoryRemainingCreditWarning ? (
        <p className="mt-3 text-[13px] text-amber-700 dark:text-amber-400">
          Hosted credit for this workspace is low. SuperPlane-hosted runs stop when remaining credit is empty.
        </p>
      ) : null}
      {data?.hostedSpendBudgetCents != null ? (
        <p className="mt-3 text-[13px] text-muted-foreground">
          Remaining in this workspace: {formatUsdCents(parseWorkOrderMetric(data.factoryRemainingCreditCents))} of{" "}
          {formatUsdCents(parseWorkOrderMetric(data.hostedSpendBudgetCents))}.
        </p>
      ) : null}
    </>
  );
}
