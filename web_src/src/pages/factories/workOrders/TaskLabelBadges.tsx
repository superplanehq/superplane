import { Badge } from "@/components/reui/badge";

export function TaskLabelBadges({ names }: { names: string[] }) {
  if (!names.length) return null;
  return (
    <div role="group" aria-label={names.join(", ")} className="mt-1 flex min-w-0 items-center gap-1">
      {names.slice(0, 2).map((name) => (
        <Badge key={name} variant="outline" className="min-w-0 shrink">
          <span className="truncate">{name}</span>
        </Badge>
      ))}
      {names.length > 2 && <Badge variant="outline">+{names.length - 2}</Badge>}
    </div>
  );
}
