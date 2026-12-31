import { useState } from "react";
import type { OrganizationsIntegration } from "@/api-client";
import { showErrorToast } from "@/lib/toast";

type RefreshIntegration = () => Promise<OrganizationsIntegration | null | undefined>;

export function useGitHubAppFormCheck(refreshIntegration: RefreshIntegration) {
  const [checkingForm, setCheckingForm] = useState(false);

  const checkForm = async () => {
    setCheckingForm(true);
    try {
      const { status } = (await refreshIntegration()) ?? {};
      const action = status?.browserAction;
      if (status?.githubAppSetupRestartNeeded || !action?.expiresAt || !(Date.parse(action.expiresAt) > Date.now())) {
        return null;
      }
      return action;
    } catch {
      showErrorToast("SuperPlane could not check GitHub App setup. Try again.");
      return undefined;
    } finally {
      setCheckingForm(false);
    }
  };

  return { checkForm, checkingForm };
}
