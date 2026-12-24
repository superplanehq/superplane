package tasks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/google/uuid"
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

var errPlanningSessionMissing = errors.New("no planning session is attached; check that this is a draft in a workspace with Planning configured")

type planningTaskFlags struct {
	workspace string
	taskID    string
}

type planningTask struct {
	workspaceID string
	taskID      string
}

func newPlanningCommands(options core.BindOptions) []*cobra.Command {
	session := &taskSessionCommand{}
	message := &taskMessageCommand{}
	answer := &taskAnswerCommand{}
	sessionCmd := &cobra.Command{Use: "session", Short: "Show planning messages and open questions", Args: cobra.NoArgs}
	messageCmd := &cobra.Command{
		Use:   "message",
		Short: "Send a message to the task's planning agent",
		Long: `Send one message to the task's planning agent.

Use --wait to wait up to 30 seconds for a session to attach, then up to five
minutes for a new agent reply or survey. Read the plan artifact before dispatch.
If the message was accepted but the wait failed, use tasks session to inspect it.`,
		Args: cobra.NoArgs,
	}
	answerCmd := &cobra.Command{
		Use:   "answer",
		Short: "Answer the task's open planning questions",
		Long: `Read the survey ID and questions with tasks session -o json.
Pass one --answer per question, in order. Use a listed choice or custom text.
Pass --answer '' to skip a question. A replaced or closed survey is rejected.`,
		Args: cobra.NoArgs,
	}
	messageCmd.Flags().StringVar(&message.text, "message", "", "message to the planning agent (required)")
	messageCmd.Flags().BoolVar(&message.wait, "wait", false, "wait for a new agent reply or survey")
	answerCmd.Flags().StringVar(&answer.surveyID, "survey", "", "current survey ID from tasks session (required)")
	answerCmd.Flags().StringArrayVar(&answer.answers, "answer", nil, "answer in question order (repeatable); use an empty value to skip")
	session.flags.bind(sessionCmd)
	message.flags.bind(messageCmd)
	answer.flags.bind(answerCmd)
	core.Bind(sessionCmd, session, options)
	core.Bind(messageCmd, message, options)
	core.Bind(answerCmd, answer, options)
	return []*cobra.Command{sessionCmd, messageCmd, answerCmd}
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
	if _, err := uuid.Parse(ref); err == nil {
		return planningTask{workspaceID, ref}, nil
	}
	response, _, err := ctx.API.FactoryAPI.FactoriesDescribeWorkOrder(ctx.Context, workspaceID, ref).Execute()
	if err != nil {
		return planningTask{}, err
	}
	order := response.GetOrder()
	if order.GetId() == "" {
		return planningTask{}, fmt.Errorf("the server did not return a task ID for %q", ref)
	}
	return planningTask{workspaceID, order.GetId()}, nil
}

func (t planningTask) findSession(ctx core.CommandContext) (openapi_client.FactoriesPlanningSession, error) {
	response, httpResponse, err := ctx.API.FactoryAPI.
		FactoriesFindPlanningSessionByWorkOrder(ctx.Context, t.workspaceID, t.taskID).Execute()
	if httpResponse != nil && httpResponse.StatusCode == http.StatusNotFound {
		return openapi_client.FactoriesPlanningSession{}, errPlanningSessionMissing
	}
	if err != nil {
		return openapi_client.FactoriesPlanningSession{}, err
	}
	return requirePlanningSession(response.GetSession())
}

func requirePlanningSession(session openapi_client.FactoriesPlanningSession) (openapi_client.FactoriesPlanningSession, error) {
	if session.GetId() == "" {
		return session, errPlanningSessionMissing
	}
	return session, nil
}

type taskSessionCommand struct{ flags planningTaskFlags }

func (c *taskSessionCommand) Execute(ctx core.CommandContext) error {
	task, err := c.flags.resolve(ctx)
	if err != nil {
		return err
	}
	session, err := task.findSession(ctx)
	if err != nil {
		return err
	}
	return renderPlanningSession(ctx, session)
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
	var before openapi_client.FactoriesPlanningSession
	if c.wait {
		before, err = task.waitForSession(ctx)
	} else {
		before, err = task.findSession(ctx)
	}
	if err != nil {
		return err
	}

	body := openapi_client.NewFactoriesSendPlanningSessionMessageBody()
	body.SetText(text)
	response, _, err := ctx.API.FactoryAPI.FactoriesSendPlanningSessionMessage(ctx.Context, task.workspaceID, before.GetId()).Body(*body).Execute()
	if err != nil {
		return err
	}
	session, err := requirePlanningSession(response.GetSession())
	if err == nil && c.wait {
		oldSurvey := before.GetSurvey()
		session, err = task.waitForReply(ctx, session, response.GetMessageId(), oldSurvey.GetId())
	}
	if err != nil {
		return fmt.Errorf("message accepted; inspect it with superplane tasks session --workspace %q --task %q: %w",
			task.workspaceID, task.taskID, core.FormatCommandError(err))
	}
	return renderPlanningSession(ctx, session)
}

func (t planningTask) waitForSession(ctx core.CommandContext) (openapi_client.FactoriesPlanningSession, error) {
	attachCtx, cancel := context.WithTimeout(ctx.Context, planningAttachTimeout)
	defer cancel()
	ctx.Context = attachCtx
	for {
		session, err := t.findSession(ctx)
		if err != errPlanningSessionMissing {
			return session, err
		}
		if err := waitForPlanningPoll(attachCtx); err != nil {
			return openapi_client.FactoriesPlanningSession{}, fmt.Errorf("%w: %w", errPlanningSessionMissing, err)
		}
	}
}

func (t planningTask) waitForReply(ctx core.CommandContext, session openapi_client.FactoriesPlanningSession, messageID, previousSurveyID string) (openapi_client.FactoriesPlanningSession, error) {
	if messageID == "" {
		return session, fmt.Errorf("the server did not return the accepted message ID")
	}
	sessionID := session.GetId()
	replyCtx, cancel := context.WithTimeout(ctx.Context, planningReplyTimeout)
	defer cancel()
	ctx.Context = replyCtx
	for {
		if accepted, hasReply := planningReplyStatus(session, messageID, previousSurveyID); accepted {
			if hasReply {
				return session, nil
			}
			if err := t.checkPlanningRun(ctx, session); err != nil {
				return session, err
			}
		}
		if err := waitForPlanningPoll(replyCtx); err != nil {
			return session, fmt.Errorf("waiting for a new planning reply or survey: %w", err)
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

func planningReplyStatus(session openapi_client.FactoriesPlanningSession, messageID, previousSurveyID string) (accepted, hasReply bool) {
	for _, message := range session.GetMessages() {
		if accepted && message.GetRole() == "agent" && message.GetId() != "" {
			return true, true
		}
		if message.GetId() == messageID {
			accepted = true
		}
	}
	survey := session.GetSurvey()
	return accepted, accepted && survey.GetId() != "" && survey.GetId() != previousSurveyID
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
		return fmt.Errorf("the planning session ended without a new reply or survey")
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
	session, err := task.findSession(ctx)
	if err != nil {
		return err
	}
	survey := session.GetSurvey()
	if survey.GetId() != surveyID {
		return fmt.Errorf("the survey is no longer open; read tasks session for current questions")
	}
	questions := survey.GetQuestions()
	if len(c.answers) != len(questions) {
		return fmt.Errorf("expected %d --answer values, received %d; pass an empty value to skip a question", len(questions), len(c.answers))
	}
	body := openapi_client.NewFactoriesAnswerPlanningSessionSurveyBody()
	body.SetText(formatSurveyReply(questions, c.answers))
	body.SetSurveyId(surveyID)
	response, _, err := ctx.API.FactoryAPI.FactoriesAnswerPlanningSessionSurvey(ctx.Context, task.workspaceID, session.GetId()).Body(*body).Execute()
	if err != nil {
		return err
	}
	session, err = requirePlanningSession(response.GetSession())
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
		if survey == nil {
			_, err := fmt.Fprintln(stdout, "\nNo open questions.")
			return err
		}
		_, _ = fmt.Fprintf(stdout, "\nOpen questions (survey %s):\n", survey.GetId())
		for i, question := range survey.GetQuestions() {
			_, _ = fmt.Fprintf(stdout, "%d. %s\n   Options: %s\n", i+1, question.GetPrompt(), strings.Join(question.GetOptions(), ", "))
			if recommendation := question.GetRecommendedOption(); recommendation != "" {
				_, _ = fmt.Fprintf(stdout, "   Recommended: %s\n", recommendation)
			}
		}
		return nil
	})
}
