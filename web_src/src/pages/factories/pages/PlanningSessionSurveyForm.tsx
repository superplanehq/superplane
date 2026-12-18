import { Button } from "@/components/ui/button";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "@/components/ui/input-group";
import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";
import { ArrowUp, Check, ChevronLeft, ChevronRight, CircleHelp } from "lucide-react";
import { useEffect, useId, useRef, useState, type KeyboardEvent } from "react";

import { CREATE_WITH_AGENT_COPY } from "./createWithAgentCopy";
import type { CreateWithAgentSurvey } from "./createWithAgentTypes";
import { formatPlanningSurveyReply } from "./planningSessionSurvey";
import { DEFAULT_SURVEY_STYLE, type SurveyFormStyle } from "./planningSurveyFormStyle";

const SKIPPED_ANSWER = Symbol("skipped answer");
type SurveyAnswer = string | typeof SKIPPED_ANSWER | null;

export function PlanningSessionSurveyForm({
  survey,
  onSubmit,
  formStyle = DEFAULT_SURVEY_STYLE,
}: {
  survey: CreateWithAgentSurvey;
  onSubmit: (text: string) => void;
  formStyle?: SurveyFormStyle;
}) {
  const [currentIndex, setCurrentIndex] = useState(0);
  const [answers, setAnswers] = useState<SurveyAnswer[]>(() => survey.questions.map(() => null));
  const [customInputs, setCustomInputs] = useState<string[]>(() => survey.questions.map(() => ""));
  const questionRef = useRef<HTMLParagraphElement>(null);
  const previousIndex = useRef(currentIndex);
  useEffect(() => {
    if (previousIndex.current !== currentIndex) questionRef.current?.focus();
    previousIndex.current = currentIndex;
  }, [currentIndex]);
  const question = survey.questions[currentIndex];
  const questionCount = survey.questions.length;
  const isFirst = currentIndex === 0;
  const isLast = currentIndex === questionCount - 1;
  const hasCurrentAnswer = Boolean(answers[currentIndex]);
  const submitAnswers = (selectedAnswers: SurveyAnswer[]) =>
    onSubmit(
      formatPlanningSurveyReply(
        survey.questions,
        selectedAnswers.map((answer) => (answer === SKIPPED_ANSWER ? null : answer)),
      ),
    );
  const sendReply = () => submitAnswers(answers);
  const selectAnswer = (answer: Exclude<SurveyAnswer, null>) => {
    const alreadySelected = answers[currentIndex] === answer;
    if (questionCount === 1 && alreadySelected) {
      return;
    }
    const nextAnswers = replaceAtIndex(answers, currentIndex, alreadySelected ? null : answer);
    setAnswers(nextAnswers);
    setCustomInputs((current) => replaceAtIndex(current, currentIndex, ""));
    if (questionCount === 1) {
      submitAnswers(nextAnswers);
      return;
    }
    if (!alreadySelected && !isLast) {
      setCurrentIndex((index) => index + 1);
    }
  };

  if (!question) {
    return null;
  }

  return (
    <div className={formStyle.wrapper} data-testid="create-with-agent-survey">
      <div className={formStyle.card} data-testid="create-with-agent-survey-card">
        {questionCount > 1 ? (
          <p className={formStyle.counter}>
            Question {currentIndex + 1} of {questionCount}
          </p>
        ) : null}
        <div key={question.prompt} className="sp-survey-page">
          <p ref={questionRef} tabIndex={-1} className={cn(formStyle.question, questionCount > 1 && "mt-1.5")}>
            {formStyle.questionIcon ? (
              <CircleHelp className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
            ) : null}
            {question.prompt}
          </p>
          <div className={formStyle.options}>
            {question.options.map((option, index) => (
              <SurveyOptionButton
                key={option}
                badge={String.fromCharCode(65 + index)}
                option={option}
                recommended={question.recommendedOption === option}
                selected={answers[currentIndex] === option}
                onSelect={() => selectAnswer(option)}
                formStyle={formStyle}
              />
            ))}
            <SurveyOptionButton
              badge={String.fromCharCode(65 + question.options.length)}
              option={CREATE_WITH_AGENT_COPY.skipSurvey}
              selected={answers[currentIndex] === SKIPPED_ANSWER}
              onSelect={() => selectAnswer(SKIPPED_ANSWER)}
              formStyle={formStyle}
            />
          </div>
          <SurveyAnswerComposer
            prompt={question.prompt}
            value={customInputs[currentIndex] ?? ""}
            hasCurrentAnswer={hasCurrentAnswer}
            showSend={questionCount === 1}
            onChange={(value) => {
              setCustomInputs((current) => replaceAtIndex(current, currentIndex, value));
              setAnswers((current) => replaceAtIndex(current, currentIndex, value.trim() || null));
            }}
            onKeyDown={(event) =>
              handleSurveyEnter(event, isLast, hasCurrentAnswer, () => setCurrentIndex((index) => index + 1), sendReply)
            }
            onSend={sendReply}
            formStyle={formStyle}
          />
        </div>
        {questionCount > 1 ? (
          <SurveyFormPager
            questionCount={questionCount}
            isFirst={isFirst}
            isLast={isLast}
            canSend={hasCurrentAnswer}
            onPrevious={() => setCurrentIndex((index) => index - 1)}
            onNext={() => setCurrentIndex((index) => index + 1)}
            onSend={sendReply}
            formStyle={formStyle}
          />
        ) : null}
      </div>
    </div>
  );
}

function SurveyAnswerComposer({
  prompt,
  value,
  hasCurrentAnswer,
  showSend,
  onChange,
  onKeyDown,
  onSend,
  formStyle,
}: {
  prompt: string;
  value: string;
  hasCurrentAnswer: boolean;
  showSend: boolean;
  onChange: (value: string) => void;
  onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => void;
  onSend: () => void;
  formStyle: SurveyFormStyle;
}) {
  const inputId = useId();

  return (
    <div className="mt-3">
      <Label htmlFor={inputId} className="sr-only">
        {CREATE_WITH_AGENT_COPY.otherAnswer}
      </Label>
      <InputGroup className={formStyle.input}>
        <InputGroupInput
          id={inputId}
          name="planning-survey-answer"
          type="text"
          value={value}
          placeholder={CREATE_WITH_AGENT_COPY.otherAnswer}
          aria-label={`${prompt} ${CREATE_WITH_AGENT_COPY.otherAnswer}`}
          className={formStyle.inputControl}
          onChange={(event) => onChange(event.target.value)}
          onKeyDown={onKeyDown}
        />
        {showSend ? (
          <InputGroupAddon align="inline-end" className="pr-1">
            <InputGroupButton
              type="button"
              variant="secondary"
              size="icon-sm"
              className="rounded-md"
              aria-label={CREATE_WITH_AGENT_COPY.sendAnswer}
              disabled={!hasCurrentAnswer}
              onClick={onSend}
            >
              <ArrowUp className="size-4" aria-hidden />
            </InputGroupButton>
          </InputGroupAddon>
        ) : null}
      </InputGroup>
    </div>
  );
}

export function SurveyOptionButton({
  badge,
  option,
  recommended = false,
  selected,
  disabled = false,
  onSelect,
  formStyle,
}: {
  badge: string;
  option: string;
  recommended?: boolean;
  selected: boolean;
  disabled?: boolean;
  onSelect: () => void;
  formStyle: SurveyFormStyle;
}) {
  return (
    <Button
      type="button"
      variant="ghost"
      size="sm"
      aria-pressed={selected}
      disabled={disabled}
      className={cn(formStyle.option, selected ? formStyle.optionSelected : formStyle.optionIdle)}
      onClick={onSelect}
    >
      <span className={formStyle.optionLabel}>
        <span aria-hidden className={formStyle.badge}>
          {badge}
        </span>
        <span>
          {option}
          {recommended ? (
            <span className="ml-2 text-xs text-muted-foreground">{CREATE_WITH_AGENT_COPY.recommendedOption}</span>
          ) : null}
        </span>
      </span>
      {selected ? <Check className="size-4 shrink-0" aria-hidden /> : null}
    </Button>
  );
}

function handleSurveyEnter(
  event: KeyboardEvent<HTMLInputElement>,
  isLast: boolean,
  canSend: boolean,
  onNext: () => void,
  onSend: () => void,
) {
  if (event.key !== "Enter") {
    return;
  }
  event.preventDefault();
  if (!isLast) {
    onNext();
    return;
  }
  if (canSend) {
    onSend();
  }
}

function SurveyFormPager({
  questionCount,
  isFirst,
  isLast,
  canSend,
  onPrevious,
  onNext,
  onSend,
  formStyle,
}: {
  questionCount: number;
  isFirst: boolean;
  isLast: boolean;
  canSend: boolean;
  onPrevious: () => void;
  onNext: () => void;
  onSend: () => void;
  formStyle: SurveyFormStyle;
}) {
  return (
    <div className="mt-2 flex items-center justify-between gap-2">
      {questionCount > 1 ? (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className={formStyle.previous}
          disabled={isFirst}
          onClick={onPrevious}
        >
          <ChevronLeft size={12} className="mr-1" />
          {CREATE_WITH_AGENT_COPY.previousQuestion}
        </Button>
      ) : (
        <span />
      )}
      {isLast ? (
        <LastPageActionButton questionCount={questionCount} canSend={canSend} onSend={onSend} formStyle={formStyle} />
      ) : (
        <Button type="button" variant="ghost" size="sm" className={formStyle.next} onClick={onNext}>
          {CREATE_WITH_AGENT_COPY.nextQuestion}
          <ChevronRight size={12} className="ml-1" />
        </Button>
      )}
    </div>
  );
}

function LastPageActionButton({
  questionCount,
  canSend,
  onSend,
  formStyle,
}: {
  questionCount: number;
  canSend: boolean;
  onSend: () => void;
  formStyle: SurveyFormStyle;
}) {
  return (
    <Button
      type="button"
      variant={formStyle.sendVariant}
      size="sm"
      className={formStyle.send}
      disabled={!canSend}
      onClick={onSend}
    >
      {questionCount === 1 ? CREATE_WITH_AGENT_COPY.sendAnswer : CREATE_WITH_AGENT_COPY.sendAnswers}
    </Button>
  );
}

function replaceAtIndex<T>(items: T[], index: number, value: T): T[] {
  const next = [...items];
  next[index] = value;
  return next;
}
