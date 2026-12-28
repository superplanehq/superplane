import { ExternalLink } from "lucide-react";
import { useEffect, useState } from "react";

import type { FactoriesFactoryAgentResource } from "@/api-client";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { LoadingButton } from "@/components/ui/loading-button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { IntegrationIcon } from "@/ui/componentSidebar/integrationIcons";

import { AGENT_RESOURCES_COPY, type AgentResourceInstruction } from "./agentResourceCopy";
import { DATADOG_MCP_DEFAULT_SITE_ID, DATADOG_MCP_SITES, datadogMCPSiteForURL, datadogMCPURL } from "./datadogMcpSites";
import { catalogEntryForRegion, type MCPCatalogEntry } from "./mcpCatalog";

export function MCPCatalogSetupDialog({
  open,
  entry,
  resource,
  isSaving,
  onClose,
  onSignIn,
  onSaveToken,
}: {
  open: boolean;
  entry?: MCPCatalogEntry;
  resource?: FactoriesFactoryAgentResource;
  isSaving: boolean;
  onClose: () => void;
  onSignIn: (entry: MCPCatalogEntry) => Promise<void>;
  onSaveToken: (entry: MCPCatalogEntry, token: string) => Promise<void>;
}) {
  const [token, setToken] = useState("");
  const [tokenError, setTokenError] = useState("");
  const [siteId, setSiteId] = useState(DATADOG_MCP_DEFAULT_SITE_ID);
  const [regionId, setRegionId] = useState("");

  useEffect(() => {
    setRegionId("");
  }, [open, entry?.id]);

  useEffect(() => {
    if (!open) {
      return;
    }
    setToken("");
    setTokenError("");
    setSiteId(datadogMCPSiteForURL(resource?.url)?.id ?? DATADOG_MCP_DEFAULT_SITE_ID);
  }, [open, entry?.id, resource?.url]);

  if (!entry) {
    return null;
  }

  const isHeaderAuth = entry.auth === "AUTH_HEADERS";
  const isDatadog = entry.id === "datadog";
  const title = resource && !entry.regions ? entry.label : AGENT_RESOURCES_COPY.addServerTitle(entry.label);
  const region = entry.regions?.find((region) => region.id === regionId);

  const handleSignIn = async () => {
    if (entry.regions) {
      if (region) await onSignIn(catalogEntryForRegion(entry, region));
      return;
    }
    await onSignIn(isDatadog ? { ...entry, url: datadogMCPURL(siteId) } : entry);
  };

  const handleSaveToken = async () => {
    const trimmed = token.trim();
    if (!trimmed) {
      setTokenError(AGENT_RESOURCES_COPY.tokenRequired);
      return;
    }
    setTokenError("");
    await onSaveToken(entry, trimmed);
  };

  const changeToken = (value: string) => {
    setToken(value);
    setTokenError("");
  };

  return (
    <Dialog open={open} onOpenChange={(nextOpen) => !nextOpen && !isSaving && onClose()}>
      <DialogContent data-testid="mcp-catalog-setup-dialog">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <span data-testid="mcp-catalog-setup-icon">
              <IntegrationIcon integrationName={entry.icon} iconSlug={entry.icon} className="size-5" />
            </span>
            {title}
          </DialogTitle>
          <DialogDescription data-testid="mcp-catalog-setup-instruction">
            <CatalogInstruction instruction={entry.instruction} />
          </DialogDescription>
        </DialogHeader>
        {isHeaderAuth ? <CatalogTokenField value={token} error={tokenError} onChange={changeToken} /> : null}
        {isDatadog ? (
          <CatalogEndpointSelector
            id="mcp-catalog-setup-site"
            label={AGENT_RESOURCES_COPY.datadogSiteLabel}
            helper={AGENT_RESOURCES_COPY.datadogSiteHelper}
            options={DATADOG_MCP_SITES}
            value={siteId}
            onChange={setSiteId}
          />
        ) : null}
        {entry.regions ? (
          <CatalogEndpointSelector
            id="mcp-catalog-setup-region"
            label={AGENT_RESOURCES_COPY.regionLabel}
            placeholder={AGENT_RESOURCES_COPY.regionPlaceholder}
            options={entry.regions}
            value={regionId}
            onChange={setRegionId}
            disabled={isSaving}
          />
        ) : null}
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose} disabled={isSaving}>
            {AGENT_RESOURCES_COPY.cancel}
          </Button>
          <CatalogSetupSubmit
            isHeaderAuth={isHeaderAuth}
            isSaving={isSaving}
            disabled={Boolean(entry.regions && !region)}
            onSubmit={isHeaderAuth ? handleSaveToken : handleSignIn}
          />
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function CatalogTokenField({
  value,
  error,
  onChange,
}: {
  value: string;
  error: string;
  onChange: (value: string) => void;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor="mcp-catalog-setup-token">{AGENT_RESOURCES_COPY.tokenLabel}</Label>
      <Input
        id="mcp-catalog-setup-token"
        type="password"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        autoComplete="off"
        className="ph-no-capture"
        data-testid="mcp-catalog-setup-token"
        autoFocus
      />
      {error ? <p className="text-[12px] text-destructive">{error}</p> : null}
    </div>
  );
}

function CatalogSetupSubmit({
  isHeaderAuth,
  isSaving,
  disabled,
  onSubmit,
}: {
  isHeaderAuth: boolean;
  isSaving: boolean;
  disabled: boolean;
  onSubmit: () => Promise<void>;
}) {
  return (
    <LoadingButton
      type="button"
      onClick={() => void onSubmit()}
      loading={isSaving}
      disabled={disabled}
      data-testid={isHeaderAuth ? "mcp-catalog-setup-save" : "mcp-catalog-setup-sign-in"}
    >
      {isHeaderAuth ? AGENT_RESOURCES_COPY.addConnection : AGENT_RESOURCES_COPY.signIn}
      {isHeaderAuth ? null : <ExternalLink className="size-3.5" aria-hidden />}
    </LoadingButton>
  );
}

function CatalogEndpointSelector({
  id,
  label,
  helper,
  placeholder,
  options,
  value,
  onChange,
  disabled,
}: {
  id: string;
  label: string;
  helper?: string;
  placeholder?: string;
  options: readonly { id: string; label: string }[];
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Select value={value} onValueChange={onChange} disabled={disabled}>
        <SelectTrigger id={id} data-testid={id} className="w-full">
          <SelectValue placeholder={placeholder} />
        </SelectTrigger>
        <SelectContent>
          {options.map((option) => (
            <SelectItem key={option.id} value={option.id}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {helper ? <p className="text-[12px] text-muted-foreground">{helper}</p> : null}
    </div>
  );
}

function CatalogInstruction({ instruction }: { instruction: AgentResourceInstruction }) {
  if (typeof instruction === "string") {
    return instruction;
  }
  return (
    <>
      {instruction.before}
      <a
        href={instruction.href}
        target="_blank"
        rel="external noopener noreferrer"
        className="inline-flex items-center gap-0.5 text-foreground underline underline-offset-2"
      >
        {instruction.label}
        <ExternalLink className="size-3.5" aria-hidden />
      </a>
      {instruction.after}
    </>
  );
}
