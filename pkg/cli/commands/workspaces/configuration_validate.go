package workspaces

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

type configurationFileError struct {
	file, field string
	cause       error
}

func (e configurationFileError) Error() string { return fmt.Sprintf("%s: %v", e.file, e.cause) }
func (e configurationFileError) Unwrap() error { return e.cause }

type validationDiagnostic struct {
	File    string `json:"file"`
	Field   string `json:"field"`
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
}

var yamlLocation = regexp.MustCompile(`\bline (\d+)(?:, column (\d+))?`)

func bundleDiagnostic(file string, err error) validationDiagnostic {
	result := validationDiagnostic{File: file, Field: "$", Message: err.Error()}
	var input configurationFileError
	if errors.As(err, &input) {
		result.File, result.Field, result.Message = input.file, input.field, input.cause.Error()
	}
	var diagnostic *automationspec.Diagnostic
	var manifest *workspaceconfig.ManifestFieldError
	var settings *workspaceconfig.SettingsFieldError
	switch {
	case errors.As(err, &diagnostic):
		result.Field, result.Line, result.Column, result.Message = diagnostic.Path, diagnostic.Line, diagnostic.Column, diagnostic.Message
	case errors.As(err, &manifest):
		result.Field, result.Line, result.Column, result.Message = manifest.Field, manifest.Line, manifest.Column, manifest.Message
	case errors.As(err, &settings):
		result.Field, result.Message = settings.Field, settings.Message
		result.Line, result.Column = settings.Location()
	default:
		if match := yamlLocation.FindStringSubmatch(result.Message); match != nil {
			result.Line, _ = strconv.Atoi(match[1])
			result.Column, _ = strconv.Atoi(match[2])
		}
	}
	return result
}

type configurationValidateCommand struct{ configurationFiles }

func newConfigurationValidateCommand(options core.BindOptions) *cobra.Command {
	command := &configurationValidateCommand{}
	cmd := &cobra.Command{Use: "validate", Short: "Validate local workspace files offline", Args: cobra.NoArgs,
		Long: "Validate the local manifest and its automation files without login. Workspace plan checks live settings, bindings, and the server catalog."}
	command.configurationFiles.bind(cmd)
	options.NewAPIClient, options.NewConfigContext = nil, nil
	options.Configure = nil
	core.Bind(cmd, command, options)
	return cmd
}

func (c *configurationValidateCommand) Execute(ctx core.CommandContext) error {
	_, err := c.readBundle(ctx)
	if ctx.Renderer.IsText() {
		if err != nil {
			diagnostic := bundleDiagnostic(c.file, err)
			location := diagnostic.File
			if diagnostic.Line > 0 {
				location += fmt.Sprintf(":%d", diagnostic.Line)
			}
			if diagnostic.Column > 0 {
				location += fmt.Sprintf(":%d", diagnostic.Column)
			}
			return fmt.Errorf("%s: %s: %s", location, diagnostic.Field, diagnostic.Message)
		}
		return ctx.Renderer.RenderText(func(w io.Writer) error {
			_, err := fmt.Fprintln(w, "Workspace configuration is valid locally. Use workspace plan to check live settings, bindings, and the server catalog.")
			return err
		})
	}
	diagnostics := []validationDiagnostic{}
	if err != nil {
		diagnostics = append(diagnostics, bundleDiagnostic(c.file, err))
	}
	if renderErr := ctx.Renderer.Render(map[string]any{"valid": err == nil, "diagnostics": diagnostics}); renderErr != nil {
		return renderErr
	}
	if err != nil {
		return fmt.Errorf("workspace configuration is invalid")
	}
	return nil
}
