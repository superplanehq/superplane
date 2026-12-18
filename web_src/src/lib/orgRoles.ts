export type OrgRoleOption = {
  value: string;
  label: string;
  description: string;
};

// Keep these descriptions in step with the Desc* role constants in pkg/models/constants.go.
export const ORG_ROLE_OPTIONS: OrgRoleOption[] = [
  { value: "org_operator", label: "Operator", description: "Create tasks and interact with them." },
  {
    value: "org_maintainer",
    label: "Maintainer",
    description: "Create and edit automations, integrations, and models.",
  },
  { value: "org_admin", label: "Admin", description: "Manage members, billing, and organization settings." },
];

export function orgRoleDescription(role: string | undefined): string | undefined {
  return ORG_ROLE_OPTIONS.find((option) => option.value === role)?.description;
}
