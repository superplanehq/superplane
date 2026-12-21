import { RequireExperimentalFeature } from "@/components/RequireExperimentalFeature";
import { usePermissions } from "@/contexts/usePermissions";
import { useAccount } from "@/contexts/useAccount";
import { useFactories } from "@/hooks/useFactoryData";
import { FEATURE_FACTORIES } from "@/lib/experimentalFeatures";
import { Navigate, useLocation, useParams } from "react-router";

import { factoryHomePath, WORK_ORDER_LINE_SEARCH_PARAM } from "../lib/factoryPagePaths";
import { factoryRouteSegment, resolveFactoryByKey } from "../lib/factoryKeyResolution";
import { FactoriesLayoutError, FactoriesLayoutLoading } from "../layout/FactoriesLayout";
import { PublicFactoryBoardPage } from "./PublicFactoryBoardPage";

export function FactoryLineAccessGate() {
  const { account, loading } = useAccount();

  if (loading) {
    return <div className="flex h-screen items-center justify-center" data-testid="factory-line-access-loading" />;
  }

  if (!account) {
    return <PublicFactoryBoardPage signedIn={false} />;
  }

  return <MemberLineGate />;
}

function SignedInPublicBoard() {
  const { account } = useAccount();
  return <PublicFactoryBoardPage signedIn accountName={account?.name} accountAvatarUrl={account?.avatar_url} />;
}

function MemberLineGate() {
  const { canAct, isLoading } = usePermissions();

  if (isLoading) {
    return <div className="flex h-screen items-center justify-center" data-testid="factory-line-access-loading" />;
  }

  if (!canAct("factories", "read") || !canAct("work_orders", "read")) {
    return <SignedInPublicBoard />;
  }

  return (
    <RequireExperimentalFeature featureId={FEATURE_FACTORIES}>
      <MemberLineRedirect />
    </RequireExperimentalFeature>
  );
}

function MemberLineRedirect() {
  const { organizationId = "", factoryKey, lineId = "" } = useParams();
  const { search, hash, state } = useLocation();
  const { data: factories = [], isFetching, isLoading, isPaused, isError, refetch } = useFactories(organizationId);
  const resolution = resolveFactoryByKey(factories, factoryKey, isLoading || isFetching || isPaused);
  if (resolution.status === "loading") return <FactoriesLayoutLoading />;
  const segment = factoryRouteSegment(resolution.factory);
  if (!segment) {
    return (
      <FactoriesLayoutError organizationId={organizationId} onRetry={isError ? () => void refetch() : undefined} />
    );
  }

  const params = new URLSearchParams(search);
  params.set(WORK_ORDER_LINE_SEARCH_PARAM, lineId);
  return (
    <Navigate
      to={{ pathname: factoryHomePath(organizationId, segment), search: params.toString(), hash }}
      state={state}
      replace
    />
  );
}
