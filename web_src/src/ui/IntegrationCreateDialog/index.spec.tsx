import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, spyOn, vi } from "bun:test";

import { unmockedSrc } from "@/test/unmockedModule";
import { IntegrationCreateDialog } from ".";

const updateIntegration = vi.fn();

vi.mock("@/hooks/useIntegrations", () => ({
  ...unmockedSrc<Record<string, unknown>>("hooks/useIntegrations"),
  useUpdateIntegration: () => ({ isPending: false, mutateAsync: (data: unknown) => updateIntegration(data) }),
}));

vi.mock("@/lib/toast", () => ({ showErrorToast: vi.fn(), showSuccessToast: vi.fn() }));

describe("IntegrationCreateDialog", () => {
  beforeEach(() => updateIntegration.mockReset());
  afterEach(() => vi.restoreAllMocks());

  it("sends users to the integration page instead of attaching a GitHub App that needs a restart", async () => {
    const onCreated = vi.fn();
    updateIntegration.mockResolvedValueOnce({
      data: {
        integration: {
          metadata: { id: "github-1", name: "GitHub" },
          status: { state: "pending", githubAppSetupRestartNeeded: true },
        },
      },
    });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          integrationDefinition={{ name: "github" }}
          initialIntegration={{ metadata: { id: "github-1" } }}
          onCreateIntegration={vi.fn()}
          onCreated={onCreated}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>,
    );

    await userEvent.setup().click(screen.getByRole("button", { name: "Connect" }));
    expect(await screen.findByRole("link", { name: "Open integration page" })).toHaveAttribute(
      "href",
      "/org-1/settings/integrations/github-1",
    );
    expect(onCreated).not.toHaveBeenCalled();
  });

  it("restarts GitHub App setup in the canvas and attaches only after installation", async () => {
    const user = userEvent.setup();
    const onCreated = vi.fn();
    const metadata = { id: "github-1", name: "GitHub" };
    const browserAction = {
      url: "https://github.com/settings/apps/new",
      method: "POST",
      formFields: { manifest: "{}", state: "new-state" },
      expiresAt: new Date(Date.now() + 60_000).toISOString(),
    };
    const pending = { metadata, status: { state: "pending", browserAction } };
    const describeIntegration = spyOn(await import("@/hooks/useIntegrations"), "describeIntegration");
    describeIntegration
      .mockResolvedValueOnce(pending)
      .mockResolvedValueOnce(pending)
      .mockResolvedValueOnce({ metadata, status: { state: "ready" } });
    const submit = spyOn(HTMLFormElement.prototype, "submit").mockImplementation(function (this: HTMLFormElement) {
      expect(this.target).toBe("_blank");
      this.remove();
    });
    updateIntegration.mockResolvedValueOnce({ data: { integration: pending } });

    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          integrationDefinition={{ name: "github" }}
          initialIntegration={{ metadata, status: { state: "pending", githubAppSetupRestartNeeded: true } }}
          canRestartGitHubAppSetup
          onCreateIntegration={vi.fn()}
          onCreated={onCreated}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>,
    );

    await user.click(screen.getByRole("button", { name: "Restart GitHub App setup" }));
    expect(updateIntegration).toHaveBeenCalledWith({ restartGithubAppSetup: true });
    expect(onCreated).not.toHaveBeenCalled();
    await user.click(await screen.findByRole("button", { name: "Open GitHub" }));
    expect(submit).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Check connection" }));
    expect(await screen.findByRole("alert")).toBeVisible();
    expect(onCreated).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Check connection" }));
    expect(onCreated).toHaveBeenCalledWith("github-1", "GitHub");
  });

  it("does not offer canvas restart without integration update permission", () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          integrationDefinition={{ name: "github" }}
          initialIntegration={{
            metadata: { id: "github-1" },
            status: { state: "pending", githubAppSetupRestartNeeded: true },
          }}
          canRestartGitHubAppSetup={false}
          onCreateIntegration={vi.fn()}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>,
    );

    expect(screen.getByRole("dialog")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Restart GitHub App setup" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Open integration page" })).not.toBeInTheDocument();
  });

  it.each([false, true])(
    "opens factory Slack setup and keeps credentials after a sync error (popup blocked: %s)",
    async (popupBlocked) => {
      const user = userEvent.setup();
      const popup = { location: { replace: vi.fn() }, close: vi.fn(), opener: window };
      const launch = spyOn(window, "open").mockReturnValue(popupBlocked ? null : (popup as unknown as Window));
      const steps = "Create a Slack app and copy its credentials.";
      const browserAction = { url: "https://api.slack.com/apps", description: steps, openInNewTab: true };
      const create = vi.fn().mockResolvedValue({
        integration: { metadata: { id: "slack-1" }, status: { state: "pending", browserAction } },
      });
      updateIntegration
        .mockResolvedValueOnce({
          data: { integration: { status: { state: "error", stateDescription: "Invalid Slack token", browserAction } } },
        })
        .mockResolvedValueOnce({ data: { integration: { status: { state: "ready" } } } });
      const onCreated = vi.fn();
      const onOpenChange = vi.fn();
      render(
        <QueryClientProvider client={new QueryClient()}>
          <IntegrationCreateDialog
            open
            appearance="factories"
            organizationId="org-1"
            defaultName="slack"
            integrationDefinition={{
              name: "slack",
              instructions: steps,
              configuration: [
                { name: "botToken", label: "Bot Token", type: "string", sensitive: true },
                { name: "signingSecret", label: "Signing Secret", type: "string", sensitive: true },
              ],
            }}
            onCreateIntegration={create}
            onCreated={onCreated}
            onOpenChange={onOpenChange}
          />
        </QueryClientProvider>,
      );
      expect(screen.getByText(steps)).toBeVisible();
      expect(screen.queryByTestId("string-field-bottoken")).not.toBeInTheDocument();
      expect(screen.queryByTestId("string-field-signingsecret")).not.toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Open Slack" }));
      expect(launch).toHaveBeenCalledWith("about:blank", "_blank");
      if (popupBlocked) {
        expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
        await user.click(await screen.findByRole("button", { name: "Open Slack" }));
        expect(launch).toHaveBeenLastCalledWith(browserAction.url, "_blank", "noopener,noreferrer");
      } else {
        expect(popup.opener).toBeNull();
        expect(popup.location.replace).toHaveBeenCalledWith(browserAction.url);
        expect(popup.close).not.toHaveBeenCalled();
      }
      expect(create).toHaveBeenCalledTimes(1);
      expect(screen.getByText(steps)).toBeVisible();

      const token = screen.getByTestId("string-field-bottoken");
      const secret = screen.getByTestId("string-field-signingsecret");
      const save = screen.getByRole("button", { name: "Save" });
      await user.type(token, "test-token");
      expect(save).toBeDisabled();
      await user.type(secret, "test-secret");
      await user.click(save);
      expect(await screen.findByRole("alert")).toHaveTextContent("Invalid Slack token");
      expect(token).toHaveValue("test-token");
      expect(secret).toHaveValue("test-secret");
      expect(onOpenChange).not.toHaveBeenCalled();
      expect(onCreated).not.toHaveBeenCalled();
      await user.click(save);
      expect(onCreated).toHaveBeenCalledWith("slack-1", "slack");
      expect(onOpenChange).toHaveBeenCalledWith(false);
    },
  );

  it("resumes a saved manual action without a new-tab flag and advances to same-tab OAuth", async () => {
    const user = userEvent.setup();
    const launch = spyOn(window, "open").mockReturnValue(null);
    const assign = spyOn(window.location, "assign").mockImplementation(() => {});
    const applicationForm = "https://linear.app/settings/api/applications/new?distribution=private";
    const authorize = "https://linear.app/oauth/authorize";
    updateIntegration.mockResolvedValueOnce({
      data: { integration: { status: { state: "pending", browserAction: { url: authorize } } } },
    });
    const onOpenChange = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          defaultName="linear"
          integrationDefinition={{ name: "linear" }}
          initialIntegration={{
            metadata: { id: "linear-1" },
            status: { browserAction: { url: applicationForm, method: "GET" } },
          }}
          onCreateIntegration={vi.fn()}
          onOpenChange={onOpenChange}
        />
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: "Open Linear" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(launch).toHaveBeenCalledWith(applicationForm, "_blank", "noopener,noreferrer");
    expect(assign).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Open Linear" }));
    expect(assign).toHaveBeenCalledWith(authorize);
  });

  it("saves a setup step that has instructions without a provider URL", async () => {
    const user = userEvent.setup();
    const onCreated = vi.fn();
    updateIntegration.mockResolvedValueOnce({ data: { integration: { status: { state: "ready" } } } });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          defaultName="aws"
          integrationDefinition={{ name: "aws" }}
          initialIntegration={{
            metadata: { id: "aws-1" },
            status: { browserAction: { description: "Configure your IAM role." } },
          }}
          onCreateIntegration={vi.fn()}
          onCreated={onCreated}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(onCreated).toHaveBeenCalledWith("aws-1", "aws");
  });

  it("confirms Teams installation only on Save after the ZIP download", async () => {
    const user = userEvent.setup();
    spyOn(window, "open").mockReturnValue(null);
    const download = spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    const manifest = { url: "data:application/zip;base64,UEs=" };
    updateIntegration
      .mockResolvedValueOnce({ data: { integration: { status: { state: "pending", browserAction: manifest } } } })
      .mockResolvedValueOnce({ data: { integration: { status: { state: "ready", browserAction: manifest } } } });
    const onCreated = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          defaultName="teams"
          integrationDefinition={{
            name: "teams",
            configuration: [{ name: "appId", type: "string", label: "App ID", required: true }],
          }}
          onCreateIntegration={vi.fn().mockResolvedValue({
            integration: {
              metadata: { id: "teams-1" },
              status: { state: "pending", browserAction: { url: "https://portal.azure.com", openInNewTab: true } },
            },
          })}
          onCreated={onCreated}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: "Connect" }));
    await user.click(await screen.findByRole("button", { name: "Open Azure Portal" }));
    await user.type(screen.getByTestId("string-field-appid"), "test-app");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(updateIntegration).toHaveBeenLastCalledWith({ configuration: { appId: "test-app" } });

    await user.click(await screen.findByRole("button", { name: "Download Teams manifest" }));
    expect(download).toHaveBeenCalledTimes(1);
    expect(updateIntegration).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(updateIntegration).toHaveBeenLastCalledWith({ configuration: { installed: "true" } });
    expect(onCreated).toHaveBeenCalledWith("teams-1", "teams");
  });

  it("shows key validation errors and lets the user correct the key", async () => {
    const user = userEvent.setup();
    const message = "Unable to verify the API key. Check the key and try again.";
    const create = vi
      .fn()
      .mockRejectedValueOnce({ message })
      .mockResolvedValueOnce({
        integration: { metadata: { id: "key-1", name: "my-key" }, status: { state: "ready" } },
      });
    const onCreated = vi.fn();
    const onOpenChange = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          defaultName="my-key"
          integrationDefinition={{
            name: "claude",
            label: "Anthropic",
            configuration: [{ name: "apiKey", label: "API key", type: "string", required: true, sensitive: true }],
          }}
          onCreateIntegration={create}
          onCreated={onCreated}
          onOpenChange={onOpenChange}
        />
      </QueryClientProvider>,
    );
    const key = screen.getByTestId("string-field-apikey");
    await user.type(key, "invalid-key");
    await user.click(screen.getByRole("button", { name: "Connect" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(onCreated).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalledWith(false);

    await user.clear(key);
    await user.type(key, "corrected-key");
    await user.click(screen.getByRole("button", { name: "Connect" }));

    await waitFor(() => expect(onCreated).toHaveBeenCalledWith("key-1", "my-key"));
    expect(create.mock.calls[1][0].configuration.apiKey).toBe("corrected-key");
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("keeps the dialog open while setup fails and retries on the same connection", async () => {
    const user = userEvent.setup();
    const reason = "API Token provided has no Bitbucket scopes.";
    const failed = {
      metadata: { id: "bitbucket-1", name: "bitbucket" },
      status: { state: "error", stateDescription: reason },
    };
    const create = vi.fn().mockResolvedValueOnce({ integration: failed });
    updateIntegration.mockResolvedValueOnce({ data: { integration: failed } });
    const onCreated = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          defaultName="bitbucket"
          integrationDefinition={{
            name: "bitbucket",
            label: "Bitbucket",
            configuration: [{ name: "token", label: "Token", type: "string", required: true, sensitive: true }],
          }}
          onCreateIntegration={create}
          onCreated={onCreated}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>,
    );

    await user.type(screen.getByTestId("string-field-token"), "unscoped-token");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(reason);

    await user.click(screen.getByRole("button", { name: "Connect" }));
    await waitFor(() => expect(updateIntegration).toHaveBeenCalledTimes(1));
    expect(create).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("alert")).toHaveTextContent(reason);
    expect(onCreated).not.toHaveBeenCalled();
  });

  it("updates a connection that failed setup instead of creating it again", async () => {
    const user = userEvent.setup();
    const create = vi.fn();
    updateIntegration.mockResolvedValueOnce({
      data: { integration: { metadata: { id: "bitbucket-1", name: "bitbucket" }, status: { state: "ready" } } },
    });
    const onCreated = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <IntegrationCreateDialog
          open
          organizationId="org-1"
          defaultName="bitbucket"
          initialIntegration={{ metadata: { id: "bitbucket-1" } }}
          integrationDefinition={{
            name: "bitbucket",
            label: "Bitbucket",
            configuration: [{ name: "token", label: "Token", type: "string", required: true, sensitive: true }],
          }}
          onCreateIntegration={create}
          onCreated={onCreated}
          onOpenChange={vi.fn()}
        />
      </QueryClientProvider>,
    );

    await user.type(screen.getByTestId("string-field-token"), "scoped-token");
    await user.click(screen.getByRole("button", { name: "Connect" }));

    await waitFor(() => expect(onCreated).toHaveBeenCalledWith("bitbucket-1", "bitbucket"));
    expect(create).not.toHaveBeenCalled();
    expect(updateIntegration).toHaveBeenCalledTimes(1);
    expect(updateIntegration.mock.calls[0][0]).toMatchObject({
      name: "bitbucket",
      configuration: { token: "scoped-token" },
    });
  });
});
