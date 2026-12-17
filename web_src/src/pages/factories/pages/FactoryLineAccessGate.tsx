import { RequireExperimentalFeature } from "@/components/RequireExperimentalFeature";
import { usePermissions } from "@/contexts/usePermissions";
import { useAccount } from "@/contexts/useAccount";
import { FEATURE_FACTORIES } from "@/lib/experimentalFeatures";
import { Navigate, useLocation, useParams } from "react-router";

import { factoryHomePath, WORK_ORDER_LINE_SEARCH_PARAM } from "../lib/factoryPagePaths";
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
  const { organizationId = "", factoryKey = "", lineId = "" } = useParams();
  const { search, hash, state } = useLocation();

  if (isLoading) {
    return <div className="flex h-screen items-center justify-center" data-testid="factory-line-access-loading" />;
  }

  if (!canAct("factories", "read") || !canAct("work_orders", "read")) {
    return <SignedInPublicBoard />;
  }

  const params = new URLSearchParams(search);
  params.set(WORK_ORDER_LINE_SEARCH_PARAM, lineId);
  return (
    <RequireExperimentalFeature featureId={FEATURE_FACTORIES}>
      <Navigate
        to={{ pathname: factoryHomePath(organizationId, factoryKey), search: params.toString(), hash }}
        state={state}
        replace
      />
    </RequireExperimentalFeature>
  );
}
