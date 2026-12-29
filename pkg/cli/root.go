package cli

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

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
	tasks "github.com/superplanehq/superplane/pkg/cli/commands/tasks"
	workspaces "github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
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
		ctx := core.CommandContext{Cmd: cmd}
		for _, selector := range []struct{ flag, value string }{{"hostname", "a hostname"}, {"org", "an organization"}} {
			if cmd.Flags().Changed(selector.flag) && flagTarget(ctx, selector.flag) == "" {
				return fmt.Errorf("pass %s with --%s", selector.value, selector.flag)
			}
		}
		if err := validateTargetFlags(cmd); err != nil {
			return err
		}
		if cmd.Flags().Changed("credential-id") {
			if err := validateCredentialSelection(cmd); err != nil {
				return err
			}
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

func validateTargetFlags(cmd *cobra.Command) error {
	path := cmd.CommandPath()
	if (path == "superplane auth login" || path == "superplane oidc verify") && cmd.Flags().Changed("url") {
		ctx := core.CommandContext{Cmd: cmd}
		if host := flagTarget(ctx, "hostname"); host != "" && !compatibleHosts(host, flagTarget(ctx, "url")) {
			return fmt.Errorf("--hostname conflicts with --url")
		}
	}
	var unsupported []string
	switch path {
	case "superplane oidc verify":
		if cmd.Flags().Changed("org") {
			return fmt.Errorf("--org does not apply to oidc verify; use --claim org_id=ID to verify the organization")
		}
		if flagTarget(core.CommandContext{Cmd: cmd}, "url") != "" && cmd.Flags().Changed("credential-id") {
			return fmt.Errorf("--credential-id does not apply with --url")
		}
	case "superplane auth login", "superplane auth logout", "superplane auth status", "superplane auth switch",
		"superplane context", "superplane organizations list":
		unsupported = []string{"org"}
	case "superplane connect", "superplane contexts", "superplane workspace validate", "superplane version", "superplane upgrade":
		unsupported = []string{"hostname", "org"}
	}
	for _, flag := range unsupported {
		if cmd.Flags().Changed(flag) {
			return fmt.Errorf("--%s does not apply to %s", flag, path)
		}
	}
	return nil
}

func validateCredentialSelection(cmd *cobra.Command) error {
	if flagTarget(core.CommandContext{Cmd: cmd}, "credential-id") == "" {
		return fmt.Errorf("pass a saved credential ID with --credential-id")
	}
	if cmd.CommandPath() == "superplane auth logout" {
		if local, _ := cmd.Flags().GetBool("local"); !local {
			return fmt.Errorf("--credential-id requires --local for auth logout")
		}
		return nil
	}
	if cmd.Parent() != nil && cmd.Parent().Name() == "auth" {
		return fmt.Errorf("--credential-id does not apply to auth commands")
	}
	switch cmd.CommandPath() {
	case "superplane connect", "superplane context", "superplane contexts", "superplane organizations set",
		"superplane workspace validate", "superplane version", "superplane upgrade":
		return fmt.Errorf("--credential-id does not apply to %s", cmd.CommandPath())
	}
	return nil
}

func init() {
	viper.SetDefault(ConfigKeyOutput, "text")

	RootCmd.PersistentFlags().BoolVarP(&Verbose, "verbose", "v", false, "verbose output")
	RootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is $HOME/.superplane.yaml)")
	RootCmd.PersistentFlags().StringVarP(&OutputFormat, "output", "o", "", "output format: text|json|yaml (overrides config output)")
	RootCmd.PersistentFlags().String("hostname", "", "SuperPlane hostname (default: SUPERPLANE_HOST or saved host)")
	RootCmd.PersistentFlags().String("org", "", "organization slug or ID (default: SUPERPLANE_ORG or saved organization)")
	RootCmd.PersistentFlags().String("credential-id", "", "saved credential ID for this command (see superplane auth status)")

	options := defaultBindOptions()
	RootCmd.AddCommand(fleets.NewCommand(options))
	RootCmd.AddCommand(runners.NewCommand(options))
	RootCmd.AddCommand(automations.NewCommand(options))
	RootCmd.AddCommand(runs.NewCommand(options))
	RootCmd.AddCommand(index.NewCommand(options))
	RootCmd.AddCommand(integrations.NewCommand(options))
	RootCmd.AddCommand(members.NewCommand(options))
	RootCmd.AddCommand(newModelSourcesCommand(options))
	RootCmd.AddCommand(oidc.NewCommand(oidcBindOptions()))
	RootCmd.AddCommand(organizations.NewCommand(options, listOrganizations, setOrganization))
	RootCmd.AddCommand(secrets.NewCommand(options))
	RootCmd.AddCommand(tasks.NewCommand(options))
	RootCmd.AddCommand(workspaces.NewCommand(options, workspaces.InitOptions{BindOptions: identityBindOptions(), Resolve: resolveWorkspaceSession}, listWorkspaces))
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
	return core.BindOptions{DefaultOutputFormat: GetOutputFormat, Configure: configureOrganizationTarget}
}

// identityBindOptions is for commands that can run without an organization.
func identityBindOptions() core.BindOptions {
	options := defaultBindOptions()
	options.Configure = configureIdentityTarget
	return options
}

func localBindOptions() core.BindOptions {
	return core.BindOptions{DefaultOutputFormat: GetOutputFormat}
}

func oidcBindOptions() core.BindOptions {
	options := defaultBindOptions()
	options.Configure = func(ctx *core.CommandContext) error {
		if flagTarget(*ctx, "url") != "" {
			// Discovery against an explicit URL does not need a saved sign-in.
			return nil
		}
		credentialID := flagTarget(*ctx, "credential-id")
		if host := flagTarget(*ctx, "hostname"); credentialID == "" && strings.Contains(host, "://") {
			installation, err := hostSelector(host)
			if err != nil {
				return err
			}
			ctx.Config = NewCurrentContext(ConfigContext{URL: installation.String()})
			return nil
		}
		selected, _, err := credentialForTarget(commandHost(*ctx), credentialID)
		if err != nil {
			return err
		}
		if selected.CredentialID != "" || selected.APIToken != "" {
			ctx.Config = NewCurrentContext(selected)
		}
		return nil
	}
	return options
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
