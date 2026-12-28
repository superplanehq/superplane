package tasks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const (
	planningAttachTimeout = 30 * time.Second
	planningReplyTimeout  = 5 * time.Minute
	planningPollInterval  = time.Second
)

var (
	errPlanningSessionMissing = errors.New("no planning session is attached; check that this is a draft in a workspace with Planning configured")
	errPlanningStartFailed    = errors.New("the Planning run failed before a session opened; retry Planning in the task console by saving a model in the Planning failure alert")
)

type planningTaskFlags struct {
	workspace string
	taskID    string
}

type planningTask struct {
	workspaceID string
	taskID      string
}

func newPlanningCommands(options core.BindOptions) []*cobra.Command {
	questions := &taskConversationCommand{}
	history := &taskConversationCommand{history: true}
	message := &taskMessageCommand{}
	answer := &taskAnswerCommand{}
	questionsCmd := &cobra.Command{Use: "questions", Short: "Show the task's open questions", Args: cobra.NoArgs}
	historyCmd := &cobra.Command{Use: "history", Short: "Show the task conversation in chronological order", Args: cobra.NoArgs}
	messageCmd := &cobra.Command{
		Use:   "message",
		Short: "Send a message to the task",
		Long: `Send a message to the planning agent or post a task comment when planning is not active for the task.

In planning, use --wait to wait up to 30 seconds for a session to attach, then up to five
minutes for an agent reply, survey, or plan publication for that message.
Read the plan artifact before dispatch.
If the message was accepted but the wait failed, use tasks history to inspect it.`,
		Args: cobra.NoArgs,
	}
	answerCmd := &cobra.Command{
		Use:   "answer",
		Short: "Answer the task's open questions",
		Long: `Read the survey ID and questions with tasks questions -o json.
Pass one --answer per question, in order. Use a listed choice or custom text.
Pass --answer '' to skip a question. A replaced or closed survey is rejected.`,
		Args: cobra.NoArgs,
	}
	messageCmd.Flags().StringVar(&message.text, "message", "", "message text (required)")
	messageCmd.Flags().BoolVar(&message.wait, "wait", false, "wait for a reply, survey, or plan publication")
	answerCmd.Flags().StringVar(&answer.surveyID, "survey", "", "current survey ID from tasks questions (required)")
	answerCmd.Flags().StringArrayVar(&answer.answers, "answer", nil, "answer in question order (repeatable); use an empty value to skip")
	questions.flags.bind(questionsCmd)
	history.flags.bind(historyCmd)
	message.flags.bind(messageCmd)
	answer.flags.bind(answerCmd)
	core.Bind(questionsCmd, questions, options)
	core.Bind(historyCmd, history, options)
	core.Bind(messageCmd, message, options)
	core.Bind(answerCmd, answer, options)
	return []*cobra.Command{questionsCmd, historyCmd, messageCmd, answerCmd}
}

func (f *planningTaskFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.workspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(cmd, &f.taskID)
}

func (f *planningTaskFlags) resolve(ctx core.CommandContext) (planningTask, error) {
	ref := taskRef(&f.taskID)
	if ref == "" {
		return planningTask{}, errTaskRequired
	}
	workspaceID, err := resolveWorkspace(ctx, &f.workspace)
	if err != nil {
		return planningTask{}, err
	}
	return planningTask{workspaceID, ref}, nil
}

func (t planningTask) conversation(ctx core.CommandContext, history bool) (*openapi_client.FactoriesGetWorkOrderConversationResponse, error) {
	request := ctx.API.FactoryAPI.FactoriesGetWorkOrderConversation(ctx.Context, t.workspaceID, t.taskID)
	if history {
		request = request.IncludeHistory(true)
	}
	response, _, err := request.Execute()
	if err != nil {
		return nil, err
	}
	return response, nil
}

func requirePlanningSession(session openapi_client.FactoriesPlanningSession) (openapi_client.FactoriesPlanningSession, error) {
	if session.GetId() == "" {
		return session, errPlanningSessionMissing
	}
	return session, nil
}

type taskConversationCommand struct {
	flags   planningTaskFlags
	history bool
}

func (c *taskConversationCommand) Execute(ctx core.CommandContext) error {
	task, err := c.flags.resolve(ctx)
	if err != nil {
		return err
	}
	conversation, err := task.conversation(ctx, c.history)
	if err != nil {
		return err
	}
	if c.history {
		return renderTaskHistory(ctx, conversation.GetHistory())
	}
	survey, _ := conversation.GetSurveyOk()
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(map[string]any{"survey": survey})
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		return writeTaskSurvey(stdout, survey, "Open questions")
	})
}

type taskMessageCommand struct {
	flags planningTaskFlags
	text  string
	wait  bool
}

func (c *taskMessageCommand) Execute(ctx core.CommandContext) error {
	text := strings.TrimSpace(c.text)
	if text == "" {
		return fmt.Errorf("--message must not be blank")
	}
	if c.wait {
		watchCtx, stop := signal.NotifyContext(ctx.Context, os.Interrupt)
		defer stop()
		ctx.Context = watchCtx
	}
	task, err := c.flags.resolve(ctx)
	if err != nil {
		return err
	}
	conversation, err := task.conversation(ctx, false)
	if err != nil {
		return err
	}
	if conversation.GetPlanningStartFailed() {
		return errPlanningStartFailed
	}
	sessionID := conversation.GetPlanningSessionId()
	if sessionID == "" && conversation.GetAwaitingPlanningSession() {
		if !c.wait {
			return fmt.Errorf("planning session is not ready; retry with --wait")
		}
		sessionID, err = task.waitForSession(ctx)
		if err != nil {
			return err
		}
	}
	if sessionID == "" {
		if c.wait {
			return fmt.Errorf("--wait requires planning; omit it to post a task comment")
		}
		return task.postComment(ctx, text)
	}

	body := openapi_client.NewFactoriesSendPlanningSessionMessageBody()
	body.SetText(text)
	response, _, err := ctx.API.FactoryAPI.FactoriesSendPlanningSessionMessage(ctx.Context, task.workspaceID, sessionID).Body(*body).Execute()
	if err != nil {
		return err
	}
	session, err := requirePlanningSession(response.GetSession())
	if err == nil && c.wait {
		session, err = task.waitForResult(ctx, session, response.GetMessageId())
	}
	if err != nil {
		return fmt.Errorf("message accepted; inspect it with superplane tasks history --workspace %q --task %q: %w",
			task.workspaceID, task.taskID, core.FormatCommandError(err))
	}
	return renderPlanningSession(ctx, session)
}

func (t planningTask) postComment(ctx core.CommandContext, text string) error {
	body := openapi_client.NewFactoriesAddWorkOrderCommentBody()
	body.SetBody(text)
	response, _, err := ctx.API.FactoryAPI.FactoriesAddWorkOrderComment(ctx.Context, t.workspaceID, t.taskID).Body(*body).Execute()
	if err != nil {
		return err
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(response.GetComment())
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		_, err := fmt.Fprintln(stdout, "Task comment posted.")
		return err
	})
}

func (t planningTask) waitForSession(ctx core.CommandContext) (string, error) {
	attachCtx, cancel := context.WithTimeout(ctx.Context, planningAttachTimeout)
	defer cancel()
	ctx.Context = attachCtx
	for {
		if err := waitForPlanningPoll(attachCtx); err != nil {
			return "", fmt.Errorf("%w: %w", errPlanningSessionMissing, err)
		}
		conversation, err := t.conversation(ctx, false)
		if err != nil {
			return "", err
		}
		if conversation.GetPlanningStartFailed() {
			return "", errPlanningStartFailed
		}
		if id := conversation.GetPlanningSessionId(); id != "" || !conversation.GetAwaitingPlanningSession() {
			return id, nil
		}
	}
}

func (t planningTask) waitForResult(ctx core.CommandContext, session openapi_client.FactoriesPlanningSession, messageID string) (openapi_client.FactoriesPlanningSession, error) {
	if messageID == "" {
		return session, fmt.Errorf("the server did not return the accepted message ID")
	}
	sessionID := session.GetId()
	replyCtx, cancel := context.WithTimeout(ctx.Context, planningReplyTimeout)
	defer cancel()
	ctx.Context = replyCtx
	for {
		if hasPlanningResult(session, messageID) {
			return session, nil
		}
		if err := t.checkPlanningRun(ctx, session); err != nil {
			return session, err
		}
		if err := waitForPlanningPoll(replyCtx); err != nil {
			return session, fmt.Errorf("waiting for a planning result: %w", err)
		}
		response, _, err := ctx.API.FactoryAPI.FactoriesDescribePlanningSession(replyCtx, t.workspaceID, sessionID).Execute()
		if err != nil {
			return session, err
		}
		session, err = requirePlanningSession(response.GetSession())
		if err != nil {
			return session, err
		}
	}
}

func hasPlanningResult(session openapi_client.FactoriesPlanningSession, messageID string) bool {
	for _, message := range session.GetMessages() {
		if message.GetInReplyToMessageId() == messageID && (message.GetRole() == "agent" || message.GetRole() == "plan") {
			return true
		}
	}
	survey := session.GetSurvey()
	return survey.GetId() != "" && survey.GetInReplyToMessageId() == messageID
}

func (t planningTask) checkPlanningRun(ctx core.CommandContext, session openapi_client.FactoriesPlanningSession) error {
	if runID := session.GetCanvasRunId(); runID != "" {
		stage, _, err := workspaces.DescribeStageRun(ctx, t.workspaceID, runID)
		if err == nil {
			switch stage.GetStatus() {
			case "failed", "cancelled":
				return fmt.Errorf("planning stage run %s: %s", runID, stage.GetStatus())
			}
		}
	}
	switch state := session.GetRunnerState(); state {
	case "failed", "canceled", "cancelled", "lost":
		return fmt.Errorf("planning runner: %s", state)
	}
	if session.GetState() == "ended" {
		return fmt.Errorf("the planning session ended without a result for this message")
	}
	return nil
}

func waitForPlanningPoll(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(planningPollInterval):
		return nil
	}
}

type taskAnswerCommand struct {
	flags    planningTaskFlags
	surveyID string
	answers  []string
}

func (c *taskAnswerCommand) Execute(ctx core.CommandContext) error {
	surveyID := strings.TrimSpace(c.surveyID)
	if surveyID == "" || len(c.answers) == 0 {
		return fmt.Errorf("--survey and at least one --answer are required")
	}
	task, err := c.flags.resolve(ctx)
	if err != nil {
		return err
	}
	conversation, err := task.conversation(ctx, false)
	if err != nil {
		return err
	}
	survey := conversation.GetSurvey()
	if survey.GetId() != surveyID || conversation.GetPlanningSessionId() == "" {
		return fmt.Errorf("the survey is no longer open; use tasks questions to see current questions")
	}
	questions := survey.GetQuestions()
	if len(c.answers) != len(questions) {
		return fmt.Errorf("expected %d --answer values, received %d; pass an empty value to skip a question", len(questions), len(c.answers))
	}
	body := openapi_client.NewFactoriesAnswerPlanningSessionSurveyBody()
	body.SetText(formatSurveyReply(questions, c.answers))
	body.SetSurveyId(surveyID)
	response, _, err := ctx.API.FactoryAPI.FactoriesAnswerPlanningSessionSurvey(ctx.Context, task.workspaceID, conversation.GetPlanningSessionId()).Body(*body).Execute()
	if err != nil {
		return err
	}
	session, err := requirePlanningSession(response.GetSession())
	if err != nil {
		return err
	}
	return renderPlanningSession(ctx, session)
}

func formatSurveyReply(questions []openapi_client.FactoriesPlanningSessionSurveyQuestion, answers []string) string {
	lines := make([]string, len(questions))
	answered := false
	for i, question := range questions {
		answer := strings.TrimSpace(answers[i])
		if answer == "" {
			answer = "skipped"
		} else {
			answered = true
		}
		lines[i] = question.GetPrompt() + " " + answer
	}
	if !answered {
		return "Skipped the survey."
	}
	return strings.Join(lines, "\n")
}

func renderPlanningSession(ctx core.CommandContext, session openapi_client.FactoriesPlanningSession) error {
	survey, _ := session.GetSurveyOk()
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(map[string]any{
			"id": session.GetId(), "state": session.GetState(), "waitState": session.GetWaitState(),
			"runnerState": session.GetRunnerState(), "canvasRunId": session.GetCanvasRunId(),
			"blockedByParallelismLimit": session.GetBlockedByParallelismLimit(),
			"messages":                  append([]openapi_client.FactoriesPlanningSessionMessage{}, session.GetMessages()...),
			"survey":                    survey,
		})
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		_, _ = fmt.Fprintf(stdout, "Planning session %s: %s\n", session.GetId(), session.GetState())
		if state := session.GetWaitState(); state != "" {
			_, _ = fmt.Fprintf(stdout, "Wait: %s\n", state)
		}
		if state := session.GetRunnerState(); state != "" {
			_, _ = fmt.Fprintf(stdout, "Runner: %s\n", state)
		}
		for _, message := range session.GetMessages() {
			_, _ = fmt.Fprintf(stdout, "\n%s: %s\n", message.GetRole(), message.GetText())
		}
		_, _ = fmt.Fprintln(stdout)
		return writeTaskSurvey(stdout, survey, "Open questions")
	})
}

func writeTaskSurvey(stdout io.Writer, survey *openapi_client.FactoriesPlanningSessionSurvey, label string) error {
	if survey == nil {
		_, err := fmt.Fprintln(stdout, "No open questions.")
		return err
	}
	_, _ = fmt.Fprintf(stdout, "%s (survey %s):\n", label, survey.GetId())
	for i, question := range survey.GetQuestions() {
		if _, err := fmt.Fprintf(stdout, "%d. %s\n   Options: %s\n", i+1, question.GetPrompt(), strings.Join(question.GetOptions(), ", ")); err != nil {
			return err
		}
		if recommendation := question.GetRecommendedOption(); recommendation != "" {
			_, _ = fmt.Fprintf(stdout, "   Recommended: %s\n", recommendation)
		}
	}
	return nil
}

func renderTaskHistory(ctx core.CommandContext, history []openapi_client.FactoriesWorkOrderConversationEntry) error {
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(map[string]any{"history": append([]openapi_client.FactoriesWorkOrderConversationEntry{}, history...)})
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		if len(history) == 0 {
			_, err := fmt.Fprintln(stdout, "No conversation history.")
			return err
		}
		for _, entry := range history {
			if survey, ok := entry.GetSurveyOk(); ok {
				if err := writeTaskSurvey(stdout, survey, "Questions"); err != nil {
					return err
				}
				continue
			}
			if _, err := fmt.Fprintf(stdout, "%s: %s\n", entry.GetRole(), entry.GetText()); err != nil {
				return err
			}
		}
		return nil
	})
}
