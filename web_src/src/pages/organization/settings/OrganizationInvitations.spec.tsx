import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "bun:test";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { InvitationLinkDialog, InviteMemberDialog } from "./OrganizationInvitations";
import type { InvitationManager } from "./useOrganizationInvitationManager";

const emailWarning =
  "SuperPlane cannot send invitation email. An installation admin configures email in Installation Admin, Settings, Email.";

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

it("tells the inviter to create a link when email is not configured", () => {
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

  expect(screen.getByRole("status", { name: "Email delivery" })).toHaveTextContent(emailWarning);
  fireEvent.change(screen.getByLabelText("Email address"), { target: { value: "invitee@example.com" } });
  fireEvent.click(screen.getByRole("button", { name: "Create invitation" }));
  expect(createInvitation).toHaveBeenCalledWith({ email: "invitee@example.com", role: "org_operator" });
});

it("tells the inviter to copy the link when email is not configured", () => {
  renderDialog(<InvitationLinkDialog manager={managerWithoutEmail(async () => true)} open onOpenChange={() => {}} />);

  expect(screen.getByRole("status", { name: "Email delivery" })).toHaveTextContent(
    "Email is not configured. Copy this link and send it to the member.",
  );
  expect(screen.getByLabelText("Invitation link for invitee@example.com")).toHaveValue(
    "https://example.com/invitations/token",
  );
});
