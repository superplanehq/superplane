import { cn } from "@/lib/utils";

import { SurveyOptionButton } from "../PlanningSessionSurveyForm";
import { STAGE_SURVEY_STYLE } from "./redesign/stageChatStyle";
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
  const style = STAGE_SURVEY_STYLE;
  return (
    <div
      className={style.wrapper}
      data-testid="task-chat-question"
      data-state={open ? "open" : "closed"}
      data-pending={pending ? "true" : undefined}
    >
      <div className={cn(style.card, "space-y-3 pb-3")}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className={style.counter}>
            {question.automationName ? `Question from ${question.automationName}` : "Question"}
          </p>
          {pending ? <TaskChatPendingBadge label="Needs your answer" /> : null}
        </div>
        {question.questions.map((item, index) => {
          const editable = open && !item.answered;
          return (
            <div key={`${item.prompt}-${index}`}>
              <p className={cn(style.question, "whitespace-pre-wrap")}>{item.prompt}</p>
              <div className={style.options}>
                {item.options.map((option, optionIndex) => (
                  <SurveyOptionButton
                    key={option.label}
                    badge={String.fromCharCode(65 + optionIndex)}
                    option={optionButtonLabel(option)}
                    recommended={editable && item.recommendedOption === option.label}
                    selected={item.answered === option.label}
                    disabled={!editable || !(option.startsWork ? canAct : canAnswer) || busy}
                    onSelect={() => messageId && onAnswer(messageId, option.label, index)}
                    formStyle={style}
                  />
                ))}
              </div>
              {!editable && !item.answered ? (
                <p className="mt-1.5 text-xs text-muted-foreground">Not answered.</p>
              ) : null}
            </div>
          );
        })}
      </div>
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
