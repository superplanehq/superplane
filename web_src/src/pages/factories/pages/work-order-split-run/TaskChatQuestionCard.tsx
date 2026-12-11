import { CircleHelp } from "lucide-react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

import { questionPending, type taskChatQuestionCard } from "./taskChatModel";

type QuestionCardData = NonNullable<ReturnType<typeof taskChatQuestionCard>>;

export function QuestionCard({
  messageId,
  question,
  canAct,
  canAnswer,
  busy,
  onAnswer,
}: {
  messageId?: string;
  question: QuestionCardData;
  canAct: boolean;
  canAnswer: boolean;
  busy: boolean;
  onAnswer: (messageId: string, option: string, questionIndex: number) => void;
}) {
  const open = question.state === "open";
  const pending = questionPending(question);
  return (
    <div
      className="space-y-3"
      data-testid="task-chat-question"
      data-state={open ? "open" : "closed"}
      data-pending={pending ? "true" : undefined}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p
          className={cn(
            "flex items-center gap-1.5 text-xs font-medium",
            pending ? "text-amber-900 dark:text-amber-300" : "text-sky-800 dark:text-sky-300",
          )}
        >
          <CircleHelp className="size-3.5" aria-hidden />
          {question.automationName ? `Question from ${question.automationName}` : "Question"}
        </p>
        {pending ? <TaskChatPendingBadge label="Needs your answer" /> : null}
      </div>
      {question.questions.map((item, index) => {
        const editable = open && !item.answered;
        return (
          <div key={`${item.prompt}-${index}`} className="space-y-1.5">
            <p className="whitespace-pre-wrap">{item.prompt}</p>
            <div className="flex flex-wrap gap-2">
              {item.options.map((option) => {
                const chosen = item.answered === option.label;
                if (!editable) {
                  return (
                    <span
                      key={option.label}
                      className={cn(
                        "max-w-full rounded-md border px-2 py-1 text-xs",
                        chosen
                          ? "border-sky-300 bg-white font-medium text-foreground dark:border-sky-800 dark:bg-sky-950"
                          : "border-transparent text-muted-foreground line-through",
                      )}
                    >
                      {chosen ? "✓ " : ""}
                      {option.label}
                    </span>
                  );
                }
                return (
                  <Button
                    key={option.label}
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-auto max-w-full whitespace-normal bg-white py-1 text-left dark:bg-transparent"
                    disabled={!(option.startsWork ? canAct : canAnswer) || busy}
                    onClick={() => messageId && onAnswer(messageId, option.label, index)}
                  >
                    {optionButtonLabel(option)}
                  </Button>
                );
              })}
              {!editable && !item.answered ? (
                <span className="text-xs text-muted-foreground">Not answered.</span>
              ) : null}
            </div>
          </div>
        );
      })}
    </div>
  );
}

function optionButtonLabel(option: { label: string; startsWork: boolean }) {
  if (!option.startsWork || option.label.startsWith("Start ")) {
    return option.label;
  }
  return `Start ${option.label}`;
}

/** The badge on anything that waits for the user: a question or an action to confirm. */
export function TaskChatPendingBadge({ label }: { label: string }) {
  return (
    <span className="flex items-center gap-1.5 rounded-full bg-amber-200/80 px-2 py-0.5 text-[11px] font-medium text-amber-950 dark:bg-amber-900 dark:text-amber-100">
      <span className="relative flex size-2" aria-hidden>
        <span className="absolute inline-flex size-full animate-ping rounded-full bg-amber-500 opacity-75" />
        <span className="relative inline-flex size-2 rounded-full bg-amber-600" />
      </span>
      {label}
    </span>
  );
}
