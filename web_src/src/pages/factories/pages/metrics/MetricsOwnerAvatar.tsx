import { UserRound } from "lucide-react";
import { Avatar } from "@/components/Avatar/avatar";
import { getUserInitials } from "@/lib/orgUserDisplay";

export function MetricsOwnerAvatar({ owner }: { owner?: { name: string; avatarUrl?: string } }) {
  if (!owner) return <UserRound aria-hidden className="size-6 shrink-0 p-1 text-muted-foreground" />;
  return (
    <Avatar
      aria-hidden
      src={owner.avatarUrl}
      initials={getUserInitials(owner.name)}
      className="size-6 bg-muted text-muted-foreground"
    />
  );
}
