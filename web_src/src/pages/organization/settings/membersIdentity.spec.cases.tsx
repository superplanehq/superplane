import { screen } from "@testing-library/react";
import { expect, it } from "bun:test";

export function organizationOwner(id = "user-1", displayName = "Ada Lovelace") {
  return {
    metadata: { id, email: "very.long.email.address.that.should.not.truncate@example.com" },
    spec: { displayName },
    status: { isOwner: true, roles: [{ roleName: "org_admin", roleDisplayName: "Admin" }] },
  };
}

export function memberIdentityCases(
  renderOwner: (owner: ReturnType<typeof organizationOwner>, canAssignRoles: boolean) => void,
) {
  it("uses a single email for a nameless member and keeps another owner's role editable", async () => {
    const owner = organizationOwner("user-1", "  ");
    renderOwner(owner, true);
    const { email } = owner.metadata;
    await screen.findByText(email);
    expect(screen.getAllByText(email)).toHaveLength(1);
    expect(screen.getByRole("button", { name: `Role for ${email}` })).toBeEnabled();
  });

  it.each([
    { viewer: "self", ownerId: "user-viewer", canAssignRoles: true },
    { viewer: "read-only viewer", ownerId: "user-1", canAssignRoles: false },
  ])("explains the assigned role of an owner for $viewer", async ({ ownerId, canAssignRoles }) => {
    renderOwner(organizationOwner(ownerId), canAssignRoles);
    await screen.findByText("Owner");
    expect(screen.getByText("Assigned role: Admin")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Role for Ada Lovelace" })).not.toBeInTheDocument();
  });
}
