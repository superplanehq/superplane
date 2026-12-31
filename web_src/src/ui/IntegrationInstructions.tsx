import ReactMarkdown from "react-markdown";
import { Download, ExternalLink } from "lucide-react";
import type { OrganizationsBrowserAction } from "@/api-client";
import { Button } from "@/components/ui/button";
import { followBrowserAction, isTeamsManifestDownload } from "@/lib/browserAction";
import { getIntegrationTypeDisplayName } from "@/lib/integrationDisplayName";
import { cn } from "@/lib/utils";

const DEFAULT_INSTRUCTIONS_CLASSES =
  "rounded-md border border-orange-950/15 bg-orange-100 p-4 text-sm text-gray-800 dark:border-blue-800 dark:bg-blue-950/30 dark:text-gray-200 [&_a]:!underline [&_a]:underline-offset-2 [&_a]:decoration-2 [&_a]:decoration-current [&_ol]:list-decimal [&_ol]:ml-5 [&_ol]:space-y-1 [&_ul]:list-disc [&_ul]:ml-5 [&_ul]:space-y-1";
const SETTINGS_INSTRUCTIONS_CLASSES =
  "rounded-lg border border-border bg-card p-4 text-sm text-card-foreground [&_a]:!underline [&_a]:underline-offset-2 [&_a]:decoration-current [&_ol]:ml-5 [&_ol]:list-decimal [&_ol]:space-y-1 [&_ul]:ml-5 [&_ul]:list-disc [&_ul]:space-y-1";

export interface IntegrationInstructionsProps {
  /** Markdown description (e.g. setup steps) */
  description?: string | null;
  browserAction?: OrganizationsBrowserAction;
  providerName?: string;
  onFollowAction?: () => void;
  actionDisabled?: boolean;
  actionLaunched?: boolean;
  /** Optional class name for the wrapper */
  className?: string;
  /** Use the neutral settings card palette instead of the setup callout palette. */
  tone?: "default" | "settings";
}

function SetupActionButton({
  browserAction,
  providerName,
  onFollowAction,
  actionDisabled,
  actionLaunched,
}: IntegrationInstructionsProps) {
  if (!browserAction?.url) return null;
  const isDownload = isTeamsManifestDownload(browserAction);
  const provider = providerName === "teams" ? "Azure Portal" : getIntegrationTypeDisplayName(undefined, providerName);

  return (
    <Button
      type="button"
      variant={actionLaunched ? "link" : "default"}
      disabled={actionDisabled}
      onClick={onFollowAction ?? (() => followBrowserAction(browserAction, providerName))}
    >
      {isDownload ? <Download className="size-4" /> : <ExternalLink className="size-4" />}
      {isDownload ? "Download Teams manifest" : `Open ${provider || "provider"}`}
    </Button>
  );
}

/**
 * Shared block for integration setup/configuration instructions.
 * Setup flows use a callout palette. Settings pages can use the neutral card palette.
 */
export function IntegrationInstructions({
  description,
  browserAction,
  providerName,
  onFollowAction,
  actionDisabled,
  actionLaunched,
  className,
  tone = "default",
}: IntegrationInstructionsProps) {
  const steps = browserAction?.description || description;
  if (!steps?.trim() && !browserAction?.url) return null;

  const normalizedDescription = steps?.replace(/\r\n/g, "\n").replace(/\n(?!\n)/g, "  \n");
  const isSettingsTone = tone === "settings";

  return (
    <div className={cn(isSettingsTone ? SETTINGS_INSTRUCTIONS_CLASSES : DEFAULT_INSTRUCTIONS_CLASSES, className)}>
      <div className="space-y-3">
        <div className="flex-1 min-w-0">
          <ReactMarkdown
            components={{
              h1: ({ children }) => <h1 className="text-base font-semibold mt-2 mb-2">{children}</h1>,
              h2: ({ children }) => <h2 className="text-base font-semibold mt-2 mb-2">{children}</h2>,
              h3: ({ children }) => <h3 className="text-sm font-semibold mt-2 mb-1">{children}</h3>,
              h4: ({ children }) => <h4 className="text-sm font-medium mt-2 mb-1">{children}</h4>,
              p: ({ children }) => <p className="mb-2 last:mb-0">{children}</p>,
              blockquote: ({ children }) => (
                <blockquote
                  className={cn(
                    "mb-2 rounded-md border p-3 text-sm last:mb-0",
                    isSettingsTone
                      ? "border-border bg-muted/50"
                      : "border-orange-950/15 bg-orange-50/80 dark:border-blue-700/40 dark:bg-blue-950/40",
                  )}
                >
                  {children}
                </blockquote>
              ),
              ul: ({ children }) => <ul className="list-disc ml-5 space-y-1 mb-2">{children}</ul>,
              ol: ({ children }) => <ol className="list-decimal ml-5 space-y-1 mb-2">{children}</ol>,
              li: ({ children }) => <li>{children}</li>,
              a: ({ children, href }) => (
                <a
                  className="!underline underline-offset-2 decoration-2 decoration-current"
                  target="_blank"
                  rel="noopener noreferrer"
                  href={href}
                >
                  {children}
                </a>
              ),
              code: ({ children }) => (
                <code className={cn("rounded px-1 text-xs", isSettingsTone ? "bg-muted" : "bg-black/10")}>
                  {children}
                </code>
              ),
              strong: ({ children }) => <strong className="font-semibold">{children}</strong>,
              em: ({ children }) => <em className="italic">{children}</em>,
            }}
          >
            {normalizedDescription}
          </ReactMarkdown>
        </div>
        <SetupActionButton
          browserAction={browserAction}
          providerName={providerName}
          onFollowAction={onFollowAction}
          actionDisabled={actionDisabled}
          actionLaunched={actionLaunched}
        />
      </div>
    </div>
  );
}
