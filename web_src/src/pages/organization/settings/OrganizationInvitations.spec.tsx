import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "bun:test";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { InvitationLinkDialog, InviteMemberDialog } from "./OrganizationInvitations";
import type { InvitationManager } from "./useOrganizationInvitationManager";

const accountState = vi.hoisted(() => ({ installationAdmin: false }));

vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({ account: { installation_admin: accountState.installationAdmin } }),
}));

function managerWithoutEmail(createInvitation: InvitationManager["createInvitation"]): InvitationManager {
  return {
    invitations: { data: { invitationEmailEnabled: false, invitationDurationDays: 7 } },
    canAssignRoles: true,
    canInvite: true,
    busy: false,
    sendingBlocked: false,
    createPending: false,
    actionError: null,
    visibleLink: {
      id: "invitation-1",
      email: "invitee@example.com",
      url: "https://example.com/invitations/token",
    },
    createInvitation,
    copyLink: async () => true,
  } as unknown as InvitationManager;
}

function renderDialog(node: ReactNode) {
  return render(<MemoryRouter>{node}</MemoryRouter>);
}

beforeEach(() => {
  accountState.installationAdmin = false;
});

it("tells a member to accept the link when email is not configured", () => {
  const createInvitation = vi.fn(async () => true);
  renderDialog(
    <InviteMemberDialog
      organizationId="org-1"
      open
      onOpenChange={() => {}}
      manager={managerWithoutEmail(createInvitation)}
      roles={[]}
      rolesLoading={false}
      onCreated={() => {}}
    />,
  );

  expect(screen.getByRole("status", { name: "Email delivery" })).toHaveTextContent(
    "The member must accept the invitation link.",
  );
  expect(screen.queryByRole("link", { name: "Configure email" })).not.toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Email address"), { target: { value: "invitee@example.com" } });
  fireEvent.click(screen.getByRole("button", { name: "Create invitation" }));
  expect(createInvitation).toHaveBeenCalledWith({ email: "invitee@example.com", role: "org_operator" });
});

it("links an installation admin to SMTP settings when email is not configured", () => {
  accountState.installationAdmin = true;
  renderDialog(<InvitationLinkDialog manager={managerWithoutEmail(async () => true)} open onOpenChange={() => {}} />);

  expect(screen.getByRole("status", { name: "Email delivery" })).toHaveTextContent(
    "SuperPlane cannot send invitation email.",
  );
  expect(screen.getByRole("link", { name: "Configure email" })).toHaveAttribute("href", "/admin/settings?tab=email");
});
