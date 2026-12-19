import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { ThemeProvider } from "@/contexts/ThemeProvider";
import { TooltipProvider } from "@/ui/tooltip";

import { ACCOUNT_REDESIGN_NOTIFICATIONS, ACCOUNT_REDESIGN_SECURE_PROFILE } from "./accountProfileRedesignMocks";
import { AccountNotificationsRedesignPage } from "./AccountNotificationsRedesignPage";
import { AccountProfileAssociatedAccountsCard } from "./AccountProfileAssociatedAccountsCard";
import { AccountProfileRedesignPlayground } from "./AccountProfileRedesignPlayground";

vi.mock("@/lib/toast", () => ({
  showSuccessToast: vi.fn(),
  showErrorToast: vi.fn(),
}));

function renderPlayground(page: "profile" | "security" = "profile") {
  return render(
    <ThemeProvider>
      <TooltipProvider>
        <AccountProfileRedesignPlayground
          initialPage={page}
          initialProfile={page === "security" ? ACCOUNT_REDESIGN_SECURE_PROFILE : undefined}
        />
      </TooltipProvider>
    </ThemeProvider>,
  );
}

describe("AccountProfileRedesignPlayground", () => {
  beforeEach(() => {
    Element.prototype.hasPointerCapture ??= () => false;
    Element.prototype.setPointerCapture ??= () => undefined;
    Element.prototype.releasePointerCapture ??= () => undefined;
    Element.prototype.scrollIntoView ??= () => undefined;
  });

  it("shows Account copy and the redesigned Account nav", () => {
    renderPlayground();

    expect(screen.getByTestId("workspace-page-header-title")).toHaveTextContent("Account");
    expect(
      screen.getByText("Preferences, profile information, and security for your SuperPlane account."),
    ).toBeInTheDocument();
    expect(screen.getByTestId("account-redesign-associated-accounts")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Link GitHub" })).toBeInTheDocument();
    expect(screen.getByTestId("account-redesign-nav-account-profile")).toHaveTextContent("Account");
    expect(screen.queryByTestId("account-redesign-nav-account-security")).not.toBeInTheDocument();
    expect(screen.getByTestId("account-redesign-nav-account-notifications")).toHaveTextContent("Notifications");
    expect(screen.queryByTestId("account-redesign-nav-account-preferences")).not.toBeInTheDocument();
    expect(screen.queryByTestId("account-redesign-nav-account-general")).not.toBeInTheDocument();
    expect(screen.queryByText("Leave workspace")).not.toBeInTheDocument();
    expect(screen.queryByText("Delete account")).not.toBeInTheDocument();
    expect(screen.queryByTestId("account-redesign-danger")).not.toBeInTheDocument();
    expect(screen.getByTestId("account-redesign-appearance")).toBeInTheDocument();
    expect(screen.getByTestId("account-redesign-theme")).toBeInTheDocument();
    expect(screen.getByTestId("account-redesign-security")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Security & access" })).toBeInTheDocument();
    expect(screen.queryByTestId("account-redesign-user-id")).not.toBeInTheDocument();
    expect(screen.queryByText(/User ID/)).not.toBeInTheDocument();
  });

  it("validates an empty profile name after editing and keeps blank saves disabled", async () => {
    const user = userEvent.setup();
    render(
      <ThemeProvider>
        <TooltipProvider>
          <AccountProfileRedesignPlayground initialProfile={{ ...ACCOUNT_REDESIGN_SECURE_PROFILE, name: "" }} />
        </TooltipProvider>
      </ThemeProvider>,
    );

    const input = screen.getByLabelText("Name");
    const save = screen.getByTestId("account-redesign-save");
    expect(screen.queryAllByText("Name is required.").length).toBe(0);
    expect(save).toBeDisabled();
    await user.type(input, " ");
    expect(screen.getByText("Name is required.")).toBeInTheDocument();
    expect(save).toBeDisabled();
    await user.type(input, "Ada");
    expect(screen.queryAllByText("Name is required.").length).toBe(0);
    expect(save).toBeEnabled();
  });

  it("keeps Save disabled until the name changes, then saves", async () => {
    const user = userEvent.setup();
    renderPlayground();

    const save = screen.getByTestId("account-redesign-save");
    expect(save).toBeDisabled();

    await user.clear(screen.getByTestId("account-redesign-name"));
    await user.type(screen.getByTestId("account-redesign-name"), "Ada Byron");
    expect(save).toBeEnabled();

    await user.click(save);
    expect(save).toBeDisabled();
  });

  it("lets the user switch the profile email across sign-in methods", async () => {
    const user = userEvent.setup();
    render(
      <ThemeProvider>
        <TooltipProvider>
          <AccountProfileRedesignPlayground initialPage="profile" initialProfile={ACCOUNT_REDESIGN_SECURE_PROFILE} />
        </TooltipProvider>
      </ThemeProvider>,
    );

    await user.click(screen.getByTestId("account-redesign-email"));
    await user.click(await screen.findByRole("option", { name: /ada@users.noreply.github.com/ }));
    expect(screen.getByTestId("account-redesign-identity")).toHaveTextContent("ada@users.noreply.github.com");
  });

  it("hides the Sign in methods card when the account has no password", () => {
    render(
      <ThemeProvider>
        <TooltipProvider>
          <AccountProfileRedesignPlayground
            initialPage="security"
            initialProfile={{ ...ACCOUNT_REDESIGN_SECURE_PROFILE, passwordSet: false }}
          />
        </TooltipProvider>
      </ThemeProvider>,
    );

    expect(screen.queryByTestId("account-redesign-password")).not.toBeInTheDocument();
    expect(screen.queryByTestId("account-redesign-signin")).not.toBeInTheDocument();
  });

  it("shows Security & access with password and tokens only", () => {
    renderPlayground();

    expect(screen.getByRole("heading", { name: "Security & access" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Sign in methods" })).toBeInTheDocument();
    expect(screen.getByTestId("account-redesign-password")).toHaveTextContent("Password is set.");
    expect(screen.queryByTestId("account-redesign-sso-github")).not.toBeInTheDocument();
    expect(screen.queryByTestId("account-redesign-sso-google")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sign in with Google" })).not.toBeInTheDocument();
    expect(
      screen.getByText("This token acts as you. Organization API keys act as the organization."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("account-redesign-sessions")).not.toBeInTheDocument();
    expect(screen.queryByText("Two-factor authentication")).not.toBeInTheDocument();
  });

  it("links and removes GitHub from Associated accounts", async () => {
    const user = userEvent.setup();
    renderPlayground();

    expect(screen.getByTestId("account-redesign-associated-accounts")).toHaveTextContent(
      "Link accounts from other services. Each account has its own use. This does not change how you sign in.",
    );
    expect(screen.getByTestId("account-redesign-associated-github")).toHaveTextContent(
      "Velocity uses your GitHub account to credit your pull requests.",
    );

    await user.click(screen.getByRole("button", { name: "Link GitHub" }));
    expect(screen.getByTestId("account-redesign-associated-github")).toHaveTextContent(
      "Linked as ada-lovelace. Velocity uses this account to credit your pull requests.",
    );
    expect(screen.queryByRole("button", { name: "Link another GitHub account" })).not.toBeInTheDocument();

    await user.click(
      within(screen.getByTestId("account-redesign-associated-github")).getByRole("button", { name: "Remove" }),
    );
    expect(
      screen.getByText(
        "Velocity reports will no longer credit pull requests from this GitHub account. Your sign-in methods do not change.",
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Remove account" }));

    expect(screen.getByRole("button", { name: "Link GitHub" })).toBeInTheDocument();
  });

  it("shows and removes multiple associated GitHub accounts independently", async () => {
    const user = userEvent.setup();
    const onRemoveGithub = vi.fn();
    render(
      <AccountProfileAssociatedAccountsCard
        githubAccounts={[
          { providerId: "101", username: "forestileao" },
          { providerId: "202", username: "forestigamer" },
        ]}
        onLinkGithub={vi.fn()}
        onRemoveGithub={onRemoveGithub}
      />,
    );

    expect(screen.getByText(/Linked as forestileao/)).toBeInTheDocument();
    expect(screen.getByText(/Linked as forestigamer/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Link another GitHub account" })).not.toBeInTheDocument();

    const secondAccount = screen.getByTestId("account-redesign-associated-github-202");
    await user.click(within(secondAccount).getByRole("button", { name: "Remove" }));
    await user.click(screen.getByRole("button", { name: "Remove account" }));
    expect(onRemoveGithub).toHaveBeenCalledWith("202");
  });

  it("keeps a linked GitHub account removable when GitHub cannot link", () => {
    render(
      <AccountProfileAssociatedAccountsCard
        githubAccounts={[{ providerId: "101", username: "forestileao" }]}
        onRemoveGithub={vi.fn()}
      />,
    );

    expect(
      within(screen.getByTestId("account-redesign-associated-github")).getByRole("button", { name: "Remove" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Link Bitbucket" })).not.toBeInTheDocument();
  });

  it("states pull request credit for a linked Bitbucket account", async () => {
    const user = userEvent.setup();
    render(
      <AccountProfileAssociatedAccountsCard
        githubAccounts={[]}
        bitbucketAccounts={[{ providerId: "bb-1", username: "ada-bitbucket" }]}
        onLinkGithub={vi.fn()}
        onRemoveGithub={vi.fn()}
        onLinkBitbucket={vi.fn()}
        onRemoveBitbucket={vi.fn()}
      />,
    );

    expect(screen.getByTestId("account-redesign-associated-bitbucket")).toHaveTextContent(
      "Linked as ada-bitbucket. Velocity uses this account to credit your pull requests.",
    );
    expect(screen.queryByRole("button", { name: "Link another Bitbucket account" })).not.toBeInTheDocument();

    await user.click(
      within(screen.getByTestId("account-redesign-associated-bitbucket")).getByRole("button", { name: "Remove" }),
    );
    expect(
      screen.getByText(
        "Velocity reports will no longer credit pull requests from this Bitbucket account. Your sign-in methods do not change.",
      ),
    ).toBeInTheDocument();
  });

  it("turns task emails off and hides events", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const notifications = { ...ACCOUNT_REDESIGN_NOTIFICATIONS };

    const { rerender } = render(
      <AccountNotificationsRedesignPage
        email="ada@example.com"
        workspaces={[{ id: "ws-1", name: "Semaphore" }]}
        notifications={notifications}
        onChange={onChange}
        onSave={() => undefined}
      />,
    );

    expect(screen.getByText("Choose which task emails and browser alerts SuperPlane sends you.")).toBeInTheDocument();
    expect(screen.getByText("Status changes on your tasks")).toBeInTheDocument();
    expect(screen.getByText("Agent questions on your tasks")).toBeInTheDocument();
    expect(screen.queryByText("Added as a task owner")).not.toBeInTheDocument();

    await user.click(screen.getByRole("switch", { name: "Send task emails" }));
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ emailEnabled: false }));

    rerender(
      <AccountNotificationsRedesignPage
        email="ada@example.com"
        workspaces={[{ id: "ws-1", name: "Semaphore" }]}
        notifications={{ ...notifications, emailEnabled: false }}
        onChange={onChange}
        onSave={() => undefined}
      />,
    );

    expect(screen.getByTestId("account-redesign-notifications-off")).toHaveTextContent("Task emails are off.");
    expect(screen.queryByText("Added as a task owner")).not.toBeInTheDocument();
  });

  it("keeps browser notifications off by default", () => {
    render(
      <AccountNotificationsRedesignPage
        email="ada@example.com"
        workspaces={[{ id: "ws-1", name: "Semaphore" }]}
        notifications={ACCOUNT_REDESIGN_NOTIFICATIONS}
        onChange={() => undefined}
        onSave={() => undefined}
      />,
    );

    expect(screen.getByTestId("account-redesign-notifications-browser-off")).toHaveTextContent(
      "Browser notifications are off.",
    );
    expect(screen.queryByTestId("account-redesign-notifications-browser-events")).not.toBeInTheDocument();
  });

  it("asks for permission when browser notifications are already on", async () => {
    const user = userEvent.setup();
    const requestPermission = vi.fn(async () => "granted" as NotificationPermission);
    class FakeNotification {
      static permission: NotificationPermission = "default";
      static requestPermission = requestPermission;
    }
    Object.defineProperty(window, "Notification", {
      configurable: true,
      value: FakeNotification,
    });

    render(
      <AccountNotificationsRedesignPage
        email="ada@example.com"
        workspaces={[{ id: "ws-1", name: "Semaphore" }]}
        notifications={{ ...ACCOUNT_REDESIGN_NOTIFICATIONS, browserEnabled: true }}
        onChange={() => undefined}
        onSave={() => undefined}
      />,
    );

    expect(screen.getByTestId("account-redesign-notifications-browser-allow")).toHaveTextContent(
      "This browser needs permission before SuperPlane can show alerts.",
    );
    await user.click(screen.getByRole("button", { name: "Allow notifications" }));
    expect(requestPermission).toHaveBeenCalled();
  });

  it("filters the settings nav", async () => {
    const user = userEvent.setup();
    renderPlayground();

    await user.type(screen.getByTestId("account-redesign-find"), "sec");
    expect(screen.getByTestId("account-redesign-nav-account-profile")).toBeInTheDocument();
    expect(screen.queryByTestId("account-redesign-nav-account-notifications")).not.toBeInTheDocument();
  });
});
