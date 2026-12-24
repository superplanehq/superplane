package cli

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"

	"github.com/mitchellh/go-homedir"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	automations "github.com/superplanehq/superplane/pkg/cli/commands/automations"
	"github.com/superplanehq/superplane/pkg/cli/commands/fleets"
	index "github.com/superplanehq/superplane/pkg/cli/commands/index"
	integrations "github.com/superplanehq/superplane/pkg/cli/commands/integrations"
	members "github.com/superplanehq/superplane/pkg/cli/commands/members"
	oidc "github.com/superplanehq/superplane/pkg/cli/commands/oidc"
	organizations "github.com/superplanehq/superplane/pkg/cli/commands/organizations"
	"github.com/superplanehq/superplane/pkg/cli/commands/runners"
	runs "github.com/superplanehq/superplane/pkg/cli/commands/runs"
	secrets "github.com/superplanehq/superplane/pkg/cli/commands/secrets"
	"github.com/superplanehq/superplane/pkg/cli/commands/spending"
	tasks "github.com/superplanehq/superplane/pkg/cli/commands/tasks"
	workspaces "github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const (
	DefaultAPIURL           = "http://localhost:8000"
	ConfigKeyOutput         = "output"
	ConfigKeyContexts       = "contexts"
	ConfigKeyCurrentContext = "currentContext"
)

var cfgFile string
var Verbose bool
var OutputFormat string

func isWorkspaceValidation(cmd *cobra.Command) bool {
	return cmd != nil && cmd.Name() == "validate" && cmd.Parent() != nil && cmd.Parent().Name() == "workspace"
}

var RootCmd = &cobra.Command{
	Use:           "superplane",
	Short:         "SuperPlane command line interface",
	Long:          "SuperPlane CLI - Command line interface for the SuperPlane API\n\n" + core.AgentSkillsHelp(),
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if !Verbose {
			log.SetOutput(io.Discard)
		}
		if isWorkspaceValidation(cmd) {
			return nil
		}
		initConfig()
		if cmd.Parent() != nil && cmd.Parent().Name() == "auth" && cmd.Name() == "login" {
			return nil
		}
		return ValidateEnvironmentContext()
	},
}

func init() {
	viper.SetDefault(ConfigKeyOutput, "text")

	RootCmd.PersistentFlags().BoolVarP(&Verbose, "verbose", "v", false, "verbose output")
	RootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is $HOME/.superplane.yaml)")
	RootCmd.PersistentFlags().StringVarP(&OutputFormat, "output", "o", "", "output format: text|json|yaml (overrides config output)")

	options := defaultBindOptions()
	RootCmd.AddCommand(fleets.NewCommand(options))
	RootCmd.AddCommand(runners.NewCommand(options))
	RootCmd.AddCommand(automations.NewCommand(options))
	RootCmd.AddCommand(runs.NewCommand(options))
	RootCmd.AddCommand(index.NewCommand(options))
	RootCmd.AddCommand(integrations.NewCommand(options))
	RootCmd.AddCommand(members.NewCommand(options))
	RootCmd.AddCommand(oidc.NewCommand(options))
	RootCmd.AddCommand(organizations.NewCommand(options, listOrganizations))
	RootCmd.AddCommand(secrets.NewCommand(options))
	RootCmd.AddCommand(spending.NewCommand(installationBindOptions()))
	RootCmd.AddCommand(tasks.NewCommand(options))
	RootCmd.AddCommand(workspaces.NewCommand(options, workspaces.InitOptions{BindOptions: identityBindOptions(), Resolve: resolveWorkspaceSession}))
}

func initConfig() {
	if cfgFile != "" {
		viper.SetConfigFile(cfgFile)
	} else {
		home, err := homedir.Dir()
		CheckWithMessage(err, "failed to find home directory")

		viper.AddConfigPath(home)
		viper.SetConfigName(".superplane")

		path := fmt.Sprintf("%s/.superplane.yaml", home)

		// #nosec G304 -- the path is fixed beneath the current user's home directory.
		file, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Warning: could not ensure config file exists:", err)
		} else if err := file.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "Warning: could not close config file:", err)
		}
	}

	viper.SetEnvPrefix("SUPERPLANE")
	viper.AutomaticEnv()

	if err := viper.ReadInConfig(); err == nil {
		if Verbose {
			fmt.Fprintln(os.Stderr, "Using config file:", viper.ConfigFileUsed())
		}
	}
}

func defaultBindOptions() core.BindOptions {
	return core.BindOptions{
		NewAPIClient:        organizationClient,
		DefaultOutputFormat: GetOutputFormat,
		NewConfigContext: func() core.ConfigContext {
			if context, ok := GetEnvironmentContext(); ok {
				if selected, ok := GetCurrentContext(); ok && selected.URL == context.URL {
					context.OrganizationID = selected.OrganizationID
				}
				return NewEnvironmentContext(context)
			}

			context, ok := GetCurrentContext()
			if !ok {
				return nil
			}

			return NewCurrentContext(context)
		},
	}
}

// identityBindOptions is for commands that can run without an organization.
func identityBindOptions() core.BindOptions {
	options := defaultBindOptions()
	options.NewAPIClient = DefaultClient
	return options
}

func installationBindOptions() core.BindOptions {
	options := identityBindOptions()
	options.NewAPIClient = func() *openapi_client.APIClient {
		config := NewClientConfig()
		config.OrganizationID = ""
		config.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return NewAPIClient(config)
	}
	return options
}

// organizationClient builds a client for commands that act on an organization.
func organizationClient() *openapi_client.APIClient {
	if err := requireOrganizationTarget(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		Exit(1)
	}
	return DefaultClient()
}

// localBindOptions is for commands that never call the API with the saved
// credential, so an unreadable credential must not block them.
func localBindOptions() core.BindOptions {
	options := defaultBindOptions()
	options.NewAPIClient = nil
	return options
}

func GetAPIURL() string {
	if context, ok := GetEnvironmentContext(); ok {
		return context.URL
	}

	if currentContext, ok := GetCurrentContext(); ok {
		return currentContext.URL
	}

	return DefaultAPIURL
}

func GetAPIToken() string {
	if context, ok := GetEnvironmentContext(); ok {
		return context.APIToken
	}

	if currentContext, ok := GetCurrentContext(); ok {
		token, err := currentContext.loadCredential()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: could not load saved credentials: %v\n", err)
			Exit(1)
		}
		return token
	}

	return ""
}

func GetOutputFormat() string {
	if viper.IsSet(ConfigKeyOutput) {
		return viper.GetString(ConfigKeyOutput)
	}

	return "text"
}

// Checks if an error is present.
//
// If it is present, it displays the provided message and exits with status 1.
func CheckWithMessage(err error, message string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %+v\n", message)

		Exit(1)
	}
}

func Exit(code int) {
	if flag.Lookup("test.v") == nil {
		os.Exit(1)
	} else {
		panic(fmt.Sprintf("exit %d", code))
	}
}
