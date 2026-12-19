import type { SuperplaneUsersUser } from "@/api-client";

import { getNameInitials } from "@/lib/nameInitials";

export const UNKNOWN_ORG_USER_NAME = "Unknown member";

export interface OrgUserDisplay {
  id: string;
  name: string;
  initials: string;
  avatarUrl?: string;
  deleted?: boolean;
  formerMember?: boolean;
}

export type OrgUserDisplayLookup = (
  userId: string | undefined,
  fallbackName?: string,
  deleted?: boolean,
  formerMember?: boolean,
) => OrgUserDisplay | null;

export function getUserInitials(name: string): string {
  return getNameInitials(name);
}

export function memberDisplayName(name?: string, email?: string): string {
  return name?.trim() || email?.trim() || UNKNOWN_ORG_USER_NAME;
}

export function showMemberEmail(name: string | undefined, email: string): boolean {
  const address = email.trim();
  return address !== "" && address.toLowerCase() !== name?.trim().toLowerCase();
}

export function getOrgUserDisplayFromUser(user: SuperplaneUsersUser): OrgUserDisplay | null {
  const id = user.metadata?.id;
  if (!id) {
    return null;
  }

  const name = memberDisplayName(user.spec?.displayName, user.metadata?.email);

  return {
    id,
    name,
    initials: getUserInitials(name),
    avatarUrl: user.status?.accountProviders?.[0]?.avatarUrl,
  };
}

export function buildOrgUserDisplayMap(users: SuperplaneUsersUser[]): Map<string, OrgUserDisplay> {
  const map = new Map<string, OrgUserDisplay>();

  for (const user of users) {
    const display = getOrgUserDisplayFromUser(user);
    if (display) {
      map.set(display.id, display);
    }
  }

  return map;
}

export function resolveOrgUserDisplay(
  usersById: Map<string, OrgUserDisplay>,
  userId: string | undefined,
  fallbackName?: string,
  deleted = false,
  formerMember = false,
): OrgUserDisplay | null {
  if (!userId) {
    return null;
  }

  const fromMap = usersById.get(userId);
  if (fromMap && !deleted && !formerMember) {
    return fromMap;
  }

  const trimmedName = fallbackName?.trim() ?? "";
  const name = trimmedName && trimmedName.toLowerCase() !== userId.toLowerCase() ? trimmedName : UNKNOWN_ORG_USER_NAME;

  return {
    id: userId,
    name,
    initials: getUserInitials(name),
    ...(deleted ? { deleted: true } : {}),
    ...(formerMember ? { formerMember: true } : {}),
  };
}

export function createOrgUserDisplayLookup(usersById: Map<string, OrgUserDisplay>): OrgUserDisplayLookup {
  return (userId, fallbackName, deleted, formerMember) =>
    resolveOrgUserDisplay(usersById, userId, fallbackName, deleted, formerMember);
}
