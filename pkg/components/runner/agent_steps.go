package runner

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	AgentStepPrompt     = "prompt"
	AgentStepBash       = "bash"
	AgentStepJavaScript = "javascript"

	CredentialsSourceSecret       = "secret"
	CredentialsSourceIntegration  = "integration"
	CredentialsSourceHosted       = "hosted"
	CredentialsSourceSubscription = "subscription"
)

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

// AgentStep is one ordered Bash, JavaScript, or prompt action for a fleet-runner agent node.
type AgentStep struct {
	Name             string   `mapstructure:"name"`
	Type             string   `mapstructure:"type"`
	Prompt           *string  `mapstructure:"prompt,omitempty"`
	Command          *string  `mapstructure:"command,omitempty"`
	WorkingDirectory string   `mapstructure:"workingDirectory,omitempty"`
	Secrets          []string `mapstructure:"secrets,omitempty"`
}

func NormalizeAgentStepType(stepType string) string {
	switch strings.TrimSpace(stepType) {
	case AgentStepBash:
		return AgentStepBash
	case AgentStepJavaScript:
		return AgentStepJavaScript
	}
	return AgentStepPrompt
}

func HasPromptSteps(steps []AgentStep) bool {
	return slices.ContainsFunc(steps, func(step AgentStep) bool { return NormalizeAgentStepType(step.Type) == AgentStepPrompt })
}

func ValidateAgentSteps(steps []AgentStep) error {
	if len(steps) == 0 {
		return fmt.Errorf("at least one step is required")
	}

	for i, step := range steps {
		if strings.TrimSpace(step.Name) == "" {
			return fmt.Errorf("steps[%d].name is required", i)
		}
		if err := ValidateStepWorkingDirectory(step.WorkingDirectory); err != nil {
			return fmt.Errorf("steps[%d].workingDirectory %w", i, err)
		}
		switch NormalizeAgentStepType(step.Type) {
		case AgentStepBash, AgentStepJavaScript:
			if step.Command == nil || strings.TrimSpace(*step.Command) == "" {
				return fmt.Errorf("steps[%d].command is required for %s steps", i, step.Type)
			}
		case AgentStepPrompt:
			if step.Prompt == nil || strings.TrimSpace(*step.Prompt) == "" {
				return fmt.Errorf("steps[%d].prompt is required for prompt steps", i)
			}
		}
		seenSecrets := make(map[string]struct{}, len(step.Secrets))
		for j, secret := range step.Secrets {
			name := strings.TrimSpace(secret)
			if name == "" {
				return fmt.Errorf("steps[%d].secrets[%d] is required", i, j)
			}
			if _, ok := seenSecrets[name]; ok {
				return fmt.Errorf("steps[%d] has duplicate secret: %s", i, name)
			}
			seenSecrets[name] = struct{}{}
		}
	}
	return nil
}

// ValidateStepWorkingDirectory checks the working directory accepted by runner steps.
func ValidateStepWorkingDirectory(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if strings.ContainsAny(dir, "\n\r") {
		return fmt.Errorf("must be a single path")
	}
	if filepath.IsAbs(dir) {
		return nil
	}
	cleaned := filepath.ToSlash(filepath.Clean(dir))
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("must not contain parent path segments")
	}
	return nil
}

func AgentStepLabel(stepName, fallback string) string {
	if label := strings.TrimSpace(stepName); label != "" {
		return label
	}
	return fallback
}

func AgentStepSlug(stepNumber int, name string) string {
	slug := slugifyAgentStepName(name)
	if slug == "" {
		slug = "step"
	}
	return fmt.Sprintf("%02d-%s", stepNumber, slug)
}

func slugifyAgentStepName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToLower(trimmed) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	slug := nonSlugChars.ReplaceAllString(b.String(), "-")
	slug = strings.Trim(slug, "-")
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	return slug
}

func ShellSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func DefaultAgentSteps() []map[string]any {
	return []map[string]any{
		{"name": "Prompt", "type": AgentStepPrompt, "prompt": ""},
	}
}

func IsHostedCredentials(source string) bool {
	return strings.TrimSpace(source) == CredentialsSourceHosted
}

func FundingSourceForCredentials(source string) string {
	switch strings.TrimSpace(source) {
	case CredentialsSourceHosted:
		return "hosted"
	case CredentialsSourceSubscription:
		return "subscription"
	default:
		return "byok"
	}
}
