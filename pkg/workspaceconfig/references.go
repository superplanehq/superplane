package workspaceconfig

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// ManifestReferences validates bundle structure and returns unique automation files.
// Live stage kinds, built-in aliases, and settings are validated by the plan engine.
func ManifestReferences(content, manifestPath string) ([]string, error) {
	var manifest struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Name       string `yaml:"name"`
		Stages     []struct {
			ID                string  `yaml:"id"`
			Name              string  `yaml:"name"`
			Run               string  `yaml:"run"`
			AutoAdvance       *bool   `yaml:"auto_advance"`
			AgentDisplayStage *string `yaml:"agent_display_stage"`
			Automations       []struct {
				ID           string  `yaml:"id"`
				Name         string  `yaml:"name"`
				Uses         string  `yaml:"uses"`
				DisplayStage *string `yaml:"display_stage"`
				Binding      *struct {
					ResourceID string `yaml:"resource_id"`
					TeamID     string `yaml:"team_id"`
				} `yaml:"binding"`
				With map[string]any `yaml:"with"`
			} `yaml:"automations"`
		} `yaml:"stages"`
	}
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		return nil, fmt.Errorf("invalid Factory manifest: %w", err)
	}
	if configurationYAMLHasAliasOrMerge(&document) {
		return nil, fmt.Errorf("invalid Factory manifest: YAML aliases, anchors, and merge keys are not supported")
	}
	if len(document.Content) == 1 {
		if field := RestrictedSettingsField(document.Content[0]); field != nil {
			return nil, field
		}
	}
	decoder := yaml.NewDecoder(strings.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&manifest); err != nil {
		return nil, invalidManifestYAMLError(err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("invalid Factory manifest: expected one YAML document")
	}
	if manifest.APIVersion != "v2" || manifest.Kind != "Factory" || strings.TrimSpace(manifest.Name) == "" || len(manifest.Stages) == 0 {
		return nil, fmt.Errorf("invalid Factory manifest: expected a named v2 Factory with stages")
	}
	var references []string
	seenReferences := map[string]bool{}
	seenStages := map[string]bool{}
	seenAutomations := map[string]bool{}
	for _, stage := range manifest.Stages {
		if stage.ID == "" || strings.TrimSpace(stage.Name) == "" || seenStages[stage.ID] || stage.Automations == nil {
			return nil, fmt.Errorf("invalid Factory manifest: stages require unique IDs, names, and an automations list")
		}
		seenStages[stage.ID] = true

		for _, automation := range stage.Automations {
			if automation.ID == "" || seenAutomations[automation.ID] || automation.Uses == "" {
				return nil, fmt.Errorf("invalid Factory manifest: automations require unique IDs and uses")
			}
			seenAutomations[automation.ID] = true
			if strings.HasPrefix(automation.Uses, "@superplane/") {
				continue
			}
			resolved, err := ResolveAutomationPath(manifestPath, automation.Uses)
			if err != nil {
				return nil, fmt.Errorf("unsafe custom automation path %q: %w", automation.Uses, err)
			}
			if !seenReferences[resolved] {
				seenReferences[resolved] = true
				references = append(references, resolved)
			}
		}
	}
	for _, stage := range manifest.Stages {
		if stage.Run != "" && !seenAutomations[stage.Run] {
			return nil, fmt.Errorf("invalid Factory manifest: phase run must identify a declared workspace automation")
		}
	}
	return references, nil
}

func invalidManifestYAMLError(err error) error {
	var typeError *yaml.TypeError
	if !errors.As(err, &typeError) {
		return fmt.Errorf("Invalid workspace YAML: %w", err)
	}
	messages := make([]string, len(typeError.Errors))
	for index, message := range typeError.Errors {
		fieldMessage, _, unknownField := strings.Cut(message, " not found in type ")
		location, field, hasField := strings.Cut(fieldMessage, ": field ")
		if !unknownField || !hasField {
			messages[index] = message
			continue
		}
		messages[index] = fmt.Sprintf("%s: Unknown field %q.", location, field)
		switch field {
		case "key":
			messages[index] += ` Replace stage "key" with "id".`
		case "max_parallelism":
			messages[index] += " Set stage concurrency in workspace settings."
		}
	}
	return fmt.Errorf("Invalid workspace YAML:\n%s", strings.Join(messages, "\n"))
}

func configurationYAMLHasAliasOrMerge(node *yaml.Node) bool {
	if node.Kind == yaml.AliasNode || node.Anchor != "" || node.ShortTag() == "!!merge" {
		return true
	}
	for _, child := range node.Content {
		if configurationYAMLHasAliasOrMerge(child) {
			return true
		}
	}
	return false
}
