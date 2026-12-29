package core

import (
	"context"
	"os"

	"github.com/mattn/go-isatty"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type Command interface {
	Execute(ctx CommandContext) error
}

type CommandContext struct {
	Context                context.Context
	Cmd                    *cobra.Command
	Args                   []string
	Logger                 *log.Entry
	API                    *openapi_client.APIClient
	Renderer               Renderer
	Config                 ConfigContext
	Workspace              string // Command or environment workspace, without its host and organization.
	VerifiedOrganizationID string // Explicit organization verified against the API token.
}

/*
 * Interface that allows commands to access
 * and update the current configuration context.
 */
type ConfigContext interface {
	GetActiveApp() string
	SetActiveApp(appID string) error
	GetActiveWorkspace() string
	SetActiveWorkspace(workspaceID string) error
	GetURL() string
}

// IsInteractive returns true when stdin is a terminal,
// meaning the user can respond to interactive prompts.
func (c CommandContext) IsInteractive() bool {
	if f, ok := c.Cmd.InOrStdin().(*os.File); ok {
		return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
	}
	return false
}

type BindOptions struct {
	Configure           func(*CommandContext) error
	NewAPIClient        func() *openapi_client.APIClient
	NewConfigContext    func() ConfigContext
	DefaultOutputFormat func() string
}

func NewCommandContext(cmd *cobra.Command, args []string, options BindOptions) (CommandContext, error) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	outputFormat := "text"
	if options.DefaultOutputFormat != nil {
		outputFormat = options.DefaultOutputFormat()
	}

	flagValue, err := cmd.Flags().GetString("output")
	if err == nil && flagValue != "" {
		outputFormat = flagValue
	}

	renderer, err := NewRenderer(outputFormat, cmd.OutOrStdout())
	if err != nil {
		return CommandContext{}, err
	}

	commandContext := CommandContext{
		Context:  ctx,
		Cmd:      cmd,
		Args:     args,
		Logger:   log.WithField("command", cmd.CommandPath()),
		Renderer: renderer,
	}

	if options.NewAPIClient != nil {
		commandContext.API = options.NewAPIClient()
	}
	if options.NewConfigContext != nil {
		commandContext.Config = options.NewConfigContext()
	}
	if options.Configure != nil {
		if err := options.Configure(&commandContext); err != nil {
			return CommandContext{}, FormatCommandError(err)
		}
	}

	return commandContext, nil
}

func Bind(cmd *cobra.Command, command Command, options BindOptions) {
	cmd.RunE = func(cobraCmd *cobra.Command, args []string) error {
		ctx, err := NewCommandContext(cobraCmd, args, options)
		if err != nil {
			return err
		}

		return FormatCommandError(command.Execute(ctx))
	}
}
