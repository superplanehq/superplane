package automations

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const customTemplate = "custom-verification"

type workspaceAutomationScope struct{ workspace string }

func (s *workspaceAutomationScope) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&s.workspace, "workspace", "", "workspace key or UUID (default: active workspace)")
}

func fetchWorkspaceAutomations(ctx core.CommandContext, workspaceID string) ([]openapi_client.FactoryAutomation, error) {
	response, _, err := ctx.API.FactoryAPI.FactoriesListFactoryAutomations(ctx.Context, workspaceID).Execute()
	if err != nil {
		return nil, err
	}
	return response.GetAutomations(), nil
}

func listWorkspaceAutomations(ctx core.CommandContext, workspace string) error {
	ref, err := workspaces.ScopedWorkspaceRef(ctx, workspace)
	if err != nil {
		return err
	}
	id, err := workspaces.FindWorkspaceID(ctx, ref)
	if err != nil {
		return err
	}
	automations, err := fetchWorkspaceAutomations(ctx, id)
	if err != nil {
		return err
	}
	if !ctx.Renderer.IsText() {
		if automations == nil {
			automations = []openapi_client.FactoryAutomation{}
		}
		return ctx.Renderer.Render(automations)
	}
	return ctx.Renderer.RenderText(func(w io.Writer) error {
		writer := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(writer, "NAME\tSTAGE\tID")
		for _, automation := range automations {
			_, _ = fmt.Fprintf(writer, "%s\t%s\t%s\n", automation.GetName(), automationStage(automation), automationID(automation))
		}
		return writer.Flush()
	})
}

func automationID(automation openapi_client.FactoryAutomation) string {
	if id := automation.GetManifestId(); id != "" {
		return id
	}
	return automation.GetId()
}

func automationStage(automation openapi_client.FactoryAutomation) string {
	if stage := automation.GetManifestStageKey(); stage != "" {
		return stage
	}
	if stage := automation.GetColumnKey(); stage != "" {
		return stage
	}
	return automation.GetDisplayColumnKey()
}

func findWorkspaceAutomation(ctx core.CommandContext, workspaceID, id string) (openapi_client.FactoryAutomation, error) {
	automations, err := fetchWorkspaceAutomations(ctx, workspaceID)
	if err != nil {
		return openapi_client.FactoryAutomation{}, err
	}
	var match openapi_client.FactoryAutomation
	for _, automation := range automations {
		if automation.GetId() == "" || (automation.GetManifestId() != id && automation.GetId() != id) {
			continue
		}
		if match.GetId() != "" {
			return match, fmt.Errorf("automation ID %q is ambiguous in this workspace; use an unambiguous canvas UUID", id)
		}
		match = automation
	}
	if match.GetId() == "" {
		return match, fmt.Errorf("automation %q not found in this workspace", id)
	}
	return match, nil
}

type automationDetails struct {
	Automation  openapi_client.FactoryAutomation                         `json:"automation"`
	Settings    *openapi_client.FactoriesFactoryCustomAutomationSettings `json:"settings,omitempty"`
	ManualStart bool                                                     `json:"workspace_manual_start"`
	Unavailable string                                                   `json:"details_unavailable,omitempty"`
}

func describeAutomation(ctx core.CommandContext, workspaceID string, automation openapi_client.FactoryAutomation) (automationDetails, error) {
	result := automationDetails{Automation: automation}
	if template := automation.GetTemplateId(); template != "" && template != customTemplate {
		result.Unavailable = "Detailed triggers and steps are not available for this built-in automation."
		return result, nil
	}
	response, httpResponse, err := ctx.API.FactoryAPI.FactoriesDescribeFactoryCustomAutomation(ctx.Context, workspaceID, automation.GetId()).Execute()
	if err != nil {
		if httpResponse != nil && (httpResponse.StatusCode == 400 || httpResponse.StatusCode == 412) {
			result.Unavailable = "Detailed triggers and steps are not available for this automation."
			return result, nil
		}
		return result, err
	}
	custom := response.GetCustomAutomation()
	settings := custom.GetSettings()
	result.Settings = &settings
	result.ManualStart = workspaceManualStart(automation.GetColumnKey(), settings)
	return result, nil
}

func workspaceManualStart(column string, settings openapi_client.FactoriesFactoryCustomAutomationSettings) bool {
	if !automationspec.Stage(column).SupportsBoardManual() {
		return false
	}
	if column == "backlog" && settings.GetStartMode() == "START_MODE_SCHEDULED" {
		return true
	}
	runsOnTask, hasRunContext := settings.GetRunsOnTaskOk()
	legacyWorkspaceStart := hasRunContext && !*runsOnTask
	triggers := settings.GetTriggers()
	if len(triggers) == 0 {
		mode := settings.GetStartMode()
		return legacyWorkspaceStart && (mode == "" || mode == "START_MODE_MANUAL")
	}
	for _, trigger := range triggers {
		switch trigger.GetStartMode() {
		case "START_MODE_SCHEDULED":
			if column == "backlog" {
				return true
			}
		case "START_MODE_MANUAL":
			contexts := trigger.GetRunContext()
			if slices.Contains(contexts, "workspace") || (len(contexts) == 0 && legacyWorkspaceStart) {
				return true
			}
		}
	}
	return false
}

type describeCommand struct{ workspaceAutomationScope }

func newDescribeCommand(options core.BindOptions) *cobra.Command {
	command := &describeCommand{}
	cmd := &cobra.Command{Use: "describe ID", Short: "Show a workspace automation's triggers and steps", Args: cobra.ExactArgs(1)}
	command.bind(cmd)
	core.Bind(cmd, command, options)
	return cmd
}

func (c *describeCommand) Execute(ctx core.CommandContext) error {
	ref, err := workspaces.ScopedWorkspaceRef(ctx, c.workspace)
	if err != nil {
		return err
	}
	workspaceID, err := workspaces.FindWorkspaceID(ctx, ref)
	if err != nil {
		return err
	}
	automation, err := findWorkspaceAutomation(ctx, workspaceID, strings.TrimSpace(ctx.Args[0]))
	if err != nil {
		return err
	}
	details, err := describeAutomation(ctx, workspaceID, automation)
	if err != nil {
		return err
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(details)
	}
	return ctx.Renderer.RenderText(details.writeText)
}

func (d automationDetails) writeText(w io.Writer) error {
	writer := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
	_, _ = fmt.Fprintf(writer, "Name\t%s\nID\t%s\nStage\t%s\n", d.Automation.GetName(), automationID(d.Automation), automationStage(d.Automation))
	if template := d.Automation.GetTemplateId(); template != "" {
		_, _ = fmt.Fprintf(writer, "Template\t%s\n", template)
	}
	manual := "Unavailable"
	if d.ManualStart {
		manual = "Available"
	}
	_, _ = fmt.Fprintf(writer, "Workspace start\t%s\n", manual)
	if err := writer.Flush(); err != nil {
		return err
	}
	if d.Settings == nil {
		_, err := fmt.Fprintln(w, d.Unavailable)
		return err
	}
	_, _ = fmt.Fprintln(w, "Triggers:")
	triggers := d.Settings.GetTriggers()
	if len(triggers) == 0 {
		writeTrigger(w, string(d.Settings.GetStartMode()), d.Settings.GetSchedule(), nil)
	}
	for _, trigger := range triggers {
		writeTrigger(w, string(trigger.GetStartMode()), trigger.GetSchedule(), trigger.GetRunContext())
	}
	_, _ = fmt.Fprintln(w, "Steps:")
	for i, step := range d.Settings.GetSteps() {
		if _, err := fmt.Fprintf(w, "  %d. %s (%s)\n", i+1, step.GetName(), strings.ToLower(strings.TrimPrefix(string(step.GetType()), "TYPE_"))); err != nil {
			return err
		}
	}
	return nil
}

func writeTrigger(w io.Writer, mode string, schedule openapi_client.FactoryCustomAutomationSchedule, contexts []string) {
	label := strings.ToLower(strings.TrimPrefix(mode, "START_MODE_"))
	if len(contexts) != 0 {
		label += " (" + strings.Join(contexts, ", ") + ")"
	}
	if cron := schedule.GetCronExpression(); cron != "" {
		label += fmt.Sprintf(": %s (UTC%+g)", cron, schedule.GetUtcOffset())
	}
	_, _ = fmt.Fprintln(w, "  -", label)
}
