import type { CreateWithAgentView } from "../createWithAgentTypes";
import { PlanningSessionSurveyForm } from "../PlanningSessionSurveyForm";
import { STAGE_SURVEY_STYLE } from "./redesign/stageChatStyle";
import { useStageBoardLayout } from "./taskRuns/taskRunsContext";

type WorkOrderIntentSurveyProps = {
  survey: NonNullable<CreateWithAgentView["survey"]>;
  onSubmit: (text: string) => void;
  disabled?: boolean;
};

export function WorkOrderIntentSurvey({ survey, onSubmit, disabled }: WorkOrderIntentSurveyProps) {
  const stageBoard = useStageBoardLayout();
  return (
    <fieldset disabled={disabled} className="min-w-0">
      <PlanningSessionSurveyForm
        key={survey.id ?? survey.questions[0]?.prompt ?? "survey"}
        survey={survey}
        onSubmit={onSubmit}
        formStyle={stageBoard ? STAGE_SURVEY_STYLE : undefined}
      />
    </fieldset>
  );
}
