package cli

import (
	"fmt"
	"io"
	"slices"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cli/display"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const (
	modelSourceHosted              = "hosted"
	modelSourceSubscription        = "subscription"
	modelSourceClaudeSubscription  = "claude-subscription"
	modelSourceCursorSubscription  = "cursor-subscription"
	modelSourceAnthropic           = "anthropic"
	modelSourceOpenAI              = "openai"
	modelSourceOpenRouter          = "openrouter"
	modelSourceCustom              = "custom"
	modelSourceConnected           = "connected"
	modelSourceUnknown             = "unknown"
	modelSourceEligible            = "eligible"
	hostedDefaultMissingReason     = "No hosted default is configured."
	hostedModelUnavailableReason   = "No hosted model is available under the current model policy."
	providerDisabledReason         = "This provider is not enabled for the organization."
	providerCatalogUnverified      = "SuperPlane could not verify the provider model catalog. Try again later."
	providerConnectionChanged      = "The provider connection changed. List model sources again."
	providerReadPermissionRequired = "You need permission to read integrations to check the provider connection."
	providerAccessUnverified       = "SuperPlane could not verify provider access. Try again later."
	providerPolicyExcluded         = "Ask an administrator to allow an agent model for this provider."
	providerKeyDisconnected        = "Connect a provider key."
	providerKeyNotReady            = "No provider key is ready. Check the connection in SuperPlane."
	providerModelUnusable          = "SuperPlane could not find a usable agent model. Check the connection and model access."
	providerModelUnavailable       = "No agent model is available under the current model policy."
)

var (
	subscriptionModelSources = []string{modelSourceSubscription, modelSourceClaudeSubscription, modelSourceCursorSubscription}
	providerModelSources     = []string{modelSourceAnthropic, modelSourceOpenAI, modelSourceOpenRouter, modelSourceCustom}
	providerUnusableReasons  = []string{
		providerDisabledReason, providerCatalogUnverified, providerConnectionChanged,
		providerReadPermissionRequired, providerAccessUnverified, providerPolicyExcluded,
		providerKeyDisconnected, providerKeyNotReady, providerModelUnusable, providerModelUnavailable,
	}
)

type listedModelSource struct {
	ID               string `json:"id"`
	DisplayName      string `json:"displayName"`
	ConnectionStatus string `json:"connectionStatus"`
}

type listModelSourcesCommand struct{}

func newModelSourcesCommand(options core.BindOptions) *cobra.Command {
	root := &cobra.Command{Use: "model-sources", Short: "Browse organization model sources"}
	list := &cobra.Command{
		Use:   "list",
		Short: "List usable model sources",
		Long: "List model sources that the signed-in user can use in the selected organization.\n" +
			"The list includes available hosted models, connected subscriptions, and usable configured providers.\n" +
			"Disabled, disconnected, and unverified sources stay hidden.\n" +
			"JSON and YAML include the default identifier and each source ID, name, and connection.\n" +
			"No repository or workspace is required.",
		Example: `  superplane model-sources list
  superplane model-sources list --org acme -o json`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{ignoreWorkspaceDefaults: "true"},
	}
	var workspace string
	core.BindWorkspaceFlag(list, &workspace)
	list.Flags().Lookup("workspace").Usage += " (selects the organization only)"
	core.Bind(list, listModelSourcesCommand{}, options)
	root.AddCommand(list)
	return root
}

func (listModelSourcesCommand) Execute(ctx core.CommandContext) error {
	result, _, err := ctx.API.FactoriesAPI.FactoriesListModelSources(ctx.Context).Execute()
	if err != nil {
		return err
	}
	sources := usableListedModelSources(result.GetSources(), result.GetDefaultSourceUnavailableReason())
	defaultSource := result.GetDefaultSource()
	defaultUnavailableReason := result.GetDefaultSourceUnavailableReason()
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(struct {
			Sources                        []listedModelSource `json:"sources"`
			DefaultSource                  string              `json:"defaultSource,omitempty"`
			DefaultSourceUnavailableReason string              `json:"defaultSourceUnavailableReason,omitempty"`
		}{sources, defaultSource, defaultUnavailableReason})
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		if defaultSource == "" {
			defaultSource = "none"
			if defaultUnavailableReason != "" {
				defaultSource = defaultUnavailableReason
			}
		}
		if _, err := fmt.Fprintln(out, "Workspace creation default:", display.TerminalText(defaultSource)); err != nil {
			return err
		}
		writer := tabwriter.NewWriter(out, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(writer, "SOURCE ID\tNAME\tCONNECTION")
		for _, source := range sources {
			_, _ = fmt.Fprintf(writer, "%s\t%s\t%s\n", display.TerminalText(source.ID),
				display.TerminalText(source.DisplayName), display.TerminalText(source.ConnectionStatus))
		}
		return writer.Flush()
	})
}

func usableListedModelSources(sources []openapi_client.FactoriesModelSourceStatus, defaultUnavailableReason string) []listedModelSource {
	usable := make([]listedModelSource, 0, len(sources))
	for _, source := range sources {
		if !modelSourceUsable(source, defaultUnavailableReason) {
			continue
		}
		usable = append(usable, listedModelSource{
			ID: source.GetId(), DisplayName: source.GetDisplayName(), ConnectionStatus: source.GetConnectionStatus(),
		})
	}
	return usable
}

func modelSourceUsable(source openapi_client.FactoriesModelSourceStatus, defaultUnavailableReason string) bool {
	id := source.GetId()
	if id == modelSourceHosted {
		return hostedModelSourceAvailable(source)
	}
	if slices.Contains(subscriptionModelSources, id) {
		return source.GetConnectionStatus() == modelSourceConnected
	}
	if slices.Contains(providerModelSources, id) {
		return providerModelSourceUsable(source, defaultUnavailableReason)
	}
	return false
}

func hostedModelSourceAvailable(source openapi_client.FactoriesModelSourceStatus) bool {
	reason := source.GetReason()
	return reason != hostedDefaultMissingReason && reason != hostedModelUnavailableReason
}

func providerModelSourceUsable(source openapi_client.FactoriesModelSourceStatus, defaultUnavailableReason string) bool {
	if source.GetConnectionStatus() != modelSourceConnected {
		return false
	}
	if source.GetWorkspaceCreation() == modelSourceUnknown {
		return false
	}
	reason := source.GetReason()
	if slices.Contains(providerUnusableReasons, reason) {
		return false
	}
	if source.GetWorkspaceCreation() == modelSourceEligible || reason == "" {
		return true
	}
	// Workspace creation policy can mark a verified provider ineligible.
	return defaultUnavailableReason != "" && reason == defaultUnavailableReason
}
