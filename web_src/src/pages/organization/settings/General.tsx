import { useState } from "react";
import { Trash2 } from "lucide-react";
import { useLocation, useNavigate, useParams } from "react-router";
import { usePageTitle } from "@/hooks/usePageTitle";
import { useReportPageReady } from "@/hooks/useReportPageReady";
import { organizationsCreateBillingPortalSession } from "../../../api-client";
import type { OrganizationsOrganization } from "../../../api-client/types.gen";
import { Field, Fieldset, Label } from "../../../components/Fieldset/fieldset";
import { Heading } from "../../../components/Heading/heading";
import { Input } from "../../../components/Input/input";
import { useDeleteOrganization, useUpdateOrganization } from "../../../hooks/useOrganizationData";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { PermissionTooltip } from "@/components/PermissionGate";
import { usePermissions } from "@/contexts/usePermissions";
import { appDarkModeClasses } from "@/lib/appDarkModeClasses";
import { cn } from "@/lib/utils";
import { getApiErrorMessage, getApiErrorReason } from "@/lib/errors";
import { organizationSlugValidationMessage, validateOrganizationSlug } from "@/lib/organizationSlug";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { settingsCardClassName } from "./settingsPageStyles";

const SUBSCRIPTION_LIVE_REASON = "ORGANIZATION_SUBSCRIPTION_LIVE";
const ORGANIZATION_NAME_MAX_LENGTH = 255;

interface DeleteError {
  message: string;
  subscriptionLive?: boolean;
}

interface GeneralProps {
  organization: OrganizationsOrganization;
}

function getOrganizationNameValidation(name: string) {
  const trimmedName = name.trim();
  // Match the API's Unicode code point count.
  const isNameTooLong = [...trimmedName].length > ORGANIZATION_NAME_MAX_LENGTH;
  return { trimmedName, isNameTooLong };
}

function useBillingPortal(organizationId: string | undefined) {
  const [billingPortalPending, setBillingPortalPending] = useState(false);
  const [billingPortalError, setBillingPortalError] = useState<string | null>(null);

  // The billing portal session is organization-scoped, so canceling the
  // subscription also works when the organization has no workspace left.
  const openBillingPortal = async () => {
    if (!organizationId) return;
    setBillingPortalError(null);
    setBillingPortalPending(true);
    try {
      const response = await organizationsCreateBillingPortalSession(
        withOrganizationHeader({ organizationId, path: { id: organizationId }, body: {} }),
      );
      const portalUrl = response.data?.portalUrl;
      if (!portalUrl) {
        throw new Error("The billing portal did not return a URL.");
      }
      window.location.assign(portalUrl);
    } catch (error) {
      setBillingPortalError(getApiErrorMessage(error, "Could not open the billing portal. Please try again."));
    } finally {
      setBillingPortalPending(false);
    }
  };

  return { openBillingPortal, billingPortalPending, billingPortalError };
}

export function General({ organization }: GeneralProps) {
  const { organizationId } = useParams<{ organizationId: string }>();
  const navigate = useNavigate();
  const location = useLocation();
  const { canAct, isLoading: permissionsLoading } = usePermissions();
  usePageTitle(["Settings"]);
  useReportPageReady(!permissionsLoading);
  const [saveMessage, setSaveMessage] = useState<string | null>(null);
  const [name, setName] = useState(organization.metadata?.name || "");
  const [nameError, setNameError] = useState<string | null>(null);
  const [slug, setSlug] = useState(organization.metadata?.slug || "");
  const [slugError, setSlugError] = useState<string | null>(null);
  const [deleteConfirmation, setDeleteConfirmation] = useState("");
  const [deleteError, setDeleteError] = useState<DeleteError | null>(null);
  const [showDeleteForm, setShowDeleteForm] = useState(false);
  const { openBillingPortal, billingPortalPending, billingPortalError } = useBillingPortal(organizationId);

  const updateOrganizationMutation = useUpdateOrganization(organizationId || "");
  const deleteOrganizationMutation = useDeleteOrganization(organizationId || "");
  const canUpdateOrg = canAct("org", "update");
  const canDeleteOrg = canAct("org", "delete");
  const { trimmedName, isNameTooLong } = getOrganizationNameValidation(name);
  const canSave = canUpdateOrg && !isNameTooLong;

  const saveSettings = async (organizationId: string) => {
    const trimmedSlug = slug.trim();
    const currentSlug = organization.metadata?.slug || "";
    const slugChanged = trimmedSlug !== currentSlug;

    if (slugChanged) {
      const validationError = validateOrganizationSlug(trimmedSlug);
      if (validationError) {
        setSlugError(organizationSlugValidationMessage(validationError));
        return;
      }
    }
    setSlugError(null);

    try {
      setSaveMessage(null);

      await updateOrganizationMutation.mutateAsync({
        name: trimmedName,
        slug: slugChanged ? trimmedSlug : undefined,
      });

      setName((currentName) => (currentName === name ? trimmedName : currentName));
      setSaveMessage("Organization updated successfully");
      setTimeout(() => setSaveMessage(null), 3000);

      // The current route uses the old slug in its first path segment.
      // Move to the new slug so the address bar and future reloads use it.
      if (slugChanged) {
        const newPath = location.pathname.replace(`/${organizationId}/`, `/${trimmedSlug}/`);
        navigate(`${newPath}${location.search}`, { replace: true });
      }
    } catch (err) {
      const fallback = "Failed to update organization";
      const slugOnly = slugChanged && trimmedName === (organization.metadata?.name || "");
      if (slugOnly) {
        setSlugError(getApiErrorMessage(err, "Failed to update organization slug"));
      }
      setSaveMessage(slugOnly ? fallback : getApiErrorMessage(err, fallback));
      setTimeout(() => setSaveMessage(null), 3000);
    }
  };

  const handleSave = () => {
    if (!canSave || !organizationId) return;
    if (!trimmedName) {
      setSaveMessage(null);
      setNameError("Name is required.");
      return;
    }

    void saveSettings(organizationId);
  };

  const handleDelete = async () => {
    if (!canDeleteOrg) return;
    if (!organizationId) {
      console.error("Organization ID is missing");
      return;
    }
    if (deleteConfirmation !== (organization.metadata?.name || "")) {
      setDeleteError({ message: "Confirmation text does not match the organization name." });
      return;
    }

    try {
      setDeleteError(null);
      await deleteOrganizationMutation.mutateAsync();
      window.location.href = "/";
    } catch (error) {
      setDeleteError({
        message: getApiErrorMessage(error, "Failed to delete organization. Please try again."),
        subscriptionLive: getApiErrorReason(error) === SUBSCRIPTION_LIVE_REASON,
      });
    }
  };

  return (
    <div className="space-y-6 pt-6 text-left">
      <Fieldset className={cn("space-y-6", settingsCardClassName)}>
        <Field className="space-y-2">
          <Label
            htmlFor="organization-name-input"
            className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-2"
          >
            Organization Name
          </Label>
          <Input
            id="organization-name-input"
            type="text"
            value={name}
            onChange={(e) => {
              setName(e.target.value);
              setNameError(null);
            }}
            className="max-w-sm"
            disabled={!canUpdateOrg}
            aria-invalid={!!nameError || isNameTooLong}
            aria-describedby={nameError ? "organization-name-error" : "organization-name-limit"}
          />
          {nameError ? (
            <p id="organization-name-error" role="alert" className="text-sm text-red-600 dark:text-red-400">
              {nameError}
            </p>
          ) : (
            <p
              id="organization-name-limit"
              aria-live="polite"
              className={cn(
                "text-sm",
                isNameTooLong ? "text-red-600 dark:text-red-400" : "text-gray-500 dark:text-gray-400",
              )}
            >
              {isNameTooLong
                ? `Name must be ${ORGANIZATION_NAME_MAX_LENGTH} characters or fewer.`
                : `Maximum ${ORGANIZATION_NAME_MAX_LENGTH} characters.`}
            </p>
          )}
        </Field>

        <Field className="space-y-2">
          <Label
            htmlFor="organization-slug-input"
            className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-2"
          >
            Organization slug
          </Label>
          <Input
            id="organization-slug-input"
            type="text"
            value={slug}
            onChange={(e) => {
              setSlug(e.target.value);
              setSlugError(null);
            }}
            className="max-w-sm"
            disabled={!canUpdateOrg}
          />
          <p className="text-sm text-gray-500 dark:text-gray-400">
            Used in your workspace URL. Use lowercase letters, numbers, and dashes only.
          </p>
          {slugError && <p className="text-sm text-red-600 dark:text-red-400">{slugError}</p>}
        </Field>

        <Field className="space-y-4">
          <div className="flex items-center gap-4">
            <PermissionTooltip
              allowed={canUpdateOrg || permissionsLoading}
              message="You don't have permission to update this organization."
            >
              <LoadingButton
                type="button"
                onClick={handleSave}
                disabled={!canSave}
                loading={updateOrganizationMutation.isPending}
                loadingText="Saving..."
                className="max-w-48"
              >
                Save Changes
              </LoadingButton>
            </PermissionTooltip>
            {saveMessage && (
              <span
                className={`text-sm ${saveMessage.includes("successfully") ? "text-green-600 dark:text-green-400" : "text-red-600 dark:text-red-400"}`}
              >
                {saveMessage}
              </span>
            )}
          </div>
        </Field>
      </Fieldset>

      <Fieldset className={cn("space-y-4", settingsCardClassName)}>
        {!showDeleteForm ? (
          <PermissionTooltip
            allowed={canDeleteOrg || permissionsLoading}
            message="You don't have permission to delete this organization."
          >
            <button
              type="button"
              onClick={() => {
                if (!canDeleteOrg) return;
                setShowDeleteForm(true);
              }}
              className="flex items-center gap-2 text-sm text-gray-800 hover:text-red-500 dark:text-gray-100 dark:hover:text-red-400"
              disabled={!canDeleteOrg}
            >
              <Trash2 className="h-4 w-4" />
              Delete Organization...
            </button>
          </PermissionTooltip>
        ) : (
          <>
            <div>
              <Heading level={3} className="!text-lg text-red-500 dark:text-red-400">
                Delete Organization
              </Heading>
              <p className="text-sm max-w-prose text-gray-800 dark:text-red-300 mt-2 mb-6">
                This deletes the organization and removes all its workspaces, automations, memberships, and settings.
                You cannot undo this action.
              </p>
            </div>
            <Field>
              <Label
                htmlFor="delete-organization-confirmation-input"
                className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-2"
              >
                Type "{organization.metadata?.name}" to confirm
              </Label>
              <Input
                id="delete-organization-confirmation-input"
                type="text"
                value={deleteConfirmation}
                onChange={(e) => setDeleteConfirmation(e.target.value)}
                placeholder={organization.metadata?.name || "Organization name"}
                className="max-w-sm"
                disabled={!canDeleteOrg}
              />
            </Field>
            <div className="flex items-center gap-4">
              <PermissionTooltip
                allowed={canDeleteOrg || permissionsLoading}
                message="You don't have permission to delete this organization."
              >
                <LoadingButton
                  type="button"
                  onClick={handleDelete}
                  disabled={
                    deleteConfirmation !== (organization.metadata?.name || "") || !organizationId || !canDeleteOrg
                  }
                  loading={deleteOrganizationMutation.isPending}
                  loadingText="Deleting..."
                  className={cn(appDarkModeClasses.destructiveSoftAction, "gap-1")}
                >
                  <Trash2 className="h-4 w-4" />
                  Delete Organization
                </LoadingButton>
              </PermissionTooltip>
            </div>
            {deleteError && (
              <div role="alert" className="text-sm text-red-600 dark:text-red-400">
                <p>
                  {deleteError.message}
                  {deleteError.subscriptionLive && organizationId && (
                    <>
                      {" "}
                      <Button
                        type="button"
                        variant="link"
                        onClick={openBillingPortal}
                        disabled={billingPortalPending}
                        className="h-auto p-0 font-medium text-red-600 underline underline-offset-2 disabled:opacity-60 dark:text-red-400"
                      >
                        Open Billing
                      </Button>
                    </>
                  )}
                </p>
                {billingPortalError && <p className="mt-1">{billingPortalError}</p>}
              </div>
            )}
          </>
        )}
      </Fieldset>
    </div>
  );
}
