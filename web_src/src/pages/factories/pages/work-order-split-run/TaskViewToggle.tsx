import { MessageSquare, ListTree } from "lucide-react";
import { Button } from "@/components/ui/button";

type TaskView = "chat" | "timeline";

export function TaskViewToggle({ view, onChange }: { view: TaskView; onChange: (view: TaskView) => void }) {
  return (
    <div role="group" aria-label="Task view" className="inline-flex rounded-md border p-0.5">
      <Button
        size="sm"
        variant={view === "chat" ? "secondary" : "ghost"}
        aria-pressed={view === "chat"}
        onClick={() => onChange("chat")}
      >
        <MessageSquare className="size-4" aria-hidden /> Chat
      </Button>
      <Button
        size="sm"
        variant={view === "timeline" ? "secondary" : "ghost"}
        aria-pressed={view === "timeline"}
        onClick={() => onChange("timeline")}
      >
        <ListTree className="size-4" aria-hidden /> Timeline
      </Button>
    </div>
  );
}
