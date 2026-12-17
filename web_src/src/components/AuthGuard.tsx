import React, { useEffect } from "react";
import { useAccount } from "../contexts/useAccount";
import { useNavigate, useLocation } from "react-router";
import { AuthLoadingScreen } from "./AuthLoadingScreen";
import { useWorkspaceLoading } from "../hooks/useWorkspaceLoading";
import { WORKSPACE_LOADING_COPY } from "../lib/workspaceLoadingCopy";

interface AuthGuardProps {
  children: React.ReactNode;
}

const AuthGuard: React.FC<AuthGuardProps> = ({ children }) => {
  const { account, loading } = useAccount();
  const navigate = useNavigate();
  const location = useLocation();
  const overlayHandles = useWorkspaceLoading(WORKSPACE_LOADING_COPY.account, loading);
  const shouldRedirectToLogin = !loading && !account;

  useEffect(() => {
    if (!shouldRedirectToLogin) {
      return;
    }

    const redirectParam = encodeURIComponent(`${location.pathname}${location.search}`);
    navigate(`/login?redirect=${redirectParam}`, { replace: true });
  }, [location.pathname, location.search, navigate, shouldRedirectToLogin]);

  if (loading || shouldRedirectToLogin) {
    return overlayHandles ? null : <AuthLoadingScreen />;
  }

  // Account is authenticated, render the protected content
  return <>{children}</>;
};

export default AuthGuard;
