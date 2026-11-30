import { useFactoryConfigurationPolicy } from "@/hooks/useFactoryConfigurationPolicy";
import { useCreateFactoryLine, useUpdateFactoryLine, type FactoryLineStep } from "@/hooks/useFactoryData";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import { useNavigate } from "react-router";
import { useOptionalFactoriesLayout } from "./layout/factoriesLayoutContext";
import { factoryLineBindingsMatch } from "./lib/factoryLineFormShared";

export function useFactoryLineEditActions(
  organizationId: string,
  factoryId: string,
  factoryHref: string,
  isCreate: boolean,
  lineId?: string,
) {
  const navigate = useNavigate();
  const { isManaged, reason } = useFactoryConfigurationPolicy();
  const layout = useOptionalFactoriesLayout();
  const savedLine = layout?.factory?.lines?.find((line) => line.id === lineId);
  const createFactoryLine = useCreateFactoryLine(organizationId, factoryId);
  const updateFactoryLine = useUpdateFactoryLine(organizationId, factoryId);

  const handleSave = async (input: { name: string; steps: FactoryLineStep[] }) => {
    if (isManaged && !canSaveManagedLine(isCreate, savedLine?.steps, input.steps)) {
      showErrorToast(reason);
      return;
    }
    try {
      if (isCreate) {
        await createFactoryLine.mutateAsync(input);
        showSuccessToast("Line created.");
      } else if (lineId) {
        await updateFactoryLine.mutateAsync({
          lineId,
          name: input.name,
          steps: input.steps,
        });
        showSuccessToast("Line updated.");
      }
      navigate(factoryHref);
    } catch (error) {
      showErrorToast(getApiErrorMessage(error, isCreate ? "Failed to create line" : "Failed to update line"));
      throw error;
    }
  };

  return {
    handleSave,
    navigateToFactory: () => navigate(factoryHref),
    isSaving: createFactoryLine.isPending || updateFactoryLine.isPending,
  };
}

function canSaveManagedLine(
  isCreate: boolean,
  savedSteps: FactoryLineStep[] | undefined,
  nextSteps: FactoryLineStep[],
) {
  return !isCreate && savedSteps !== undefined && factoryLineBindingsMatch(savedSteps, nextSteps);
}
