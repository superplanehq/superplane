package workspaceconfig

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

type ManifestFieldError struct {
	Field, Message string
	Line, Column   int
}

func (e *ManifestFieldError) Error() string {
	return fmt.Sprintf("invalid Factory manifest: %s at %d:%d: %s", e.Field, e.Line, e.Column, e.Message)
}

func manifestError(prefix, field, message string, mapping *yaml.Node) error {
	node := manifestField(mapping, field)
	if node == nil {
		node = mapping
	}
	return &ManifestFieldError{Field: prefix + field, Message: message, Line: node.Line, Column: node.Column}
}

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
	root := document.Content[0]
	switch {
	case manifest.APIVersion != "v2":
		return nil, manifestError("", "apiVersion", "use v2", root)
	case manifest.Kind != "Factory":
		return nil, manifestError("", "kind", "use Factory", root)
	case strings.TrimSpace(manifest.Name) == "":
		return nil, manifestError("", "name", "workspace name is required", root)
	case len(manifest.Stages) == 0:
		return nil, manifestError("", "stages", "use a nonempty stage list", root)
	}
	var references []string
	seenReferences := map[string]bool{}
	seenStages := map[string]bool{}
	seenAutomations := map[string]bool{}
	stageNodes := manifestField(root, "stages").Content
	// The YAML decoder skips null sequence entries when decoding structs.
	// Reject them before matching decoded entries to their source locations.
	for i, stage := range stageNodes {
		stagePath := fmt.Sprintf("stages[%d]", i)
		if stage.Kind != yaml.MappingNode {
			return nil, manifestError("", stagePath, "use a stage mapping", stage)
		}
		if automations := manifestField(stage, "automations"); automations != nil && automations.Kind == yaml.SequenceNode {
			for j, automation := range automations.Content {
				if automation.Kind != yaml.MappingNode {
					return nil, manifestError("", fmt.Sprintf("%s.automations[%d]", stagePath, j), "use an automation mapping", automation)
				}
			}
		}
	}
	for i, stage := range manifest.Stages {
		prefix, node := fmt.Sprintf("stages[%d].", i), stageNodes[i]
		if stage.ID == "" || strings.TrimSpace(stage.ID) != stage.ID || seenStages[stage.ID] {
			return nil, manifestError(prefix, "id", "use a unique stage ID without surrounding spaces", node)
		}
		if strings.TrimSpace(stage.Name) == "" {
			return nil, manifestError(prefix, "name", "stage name is required", node)
		}
		if stage.Automations == nil {
			return nil, manifestError(prefix, "automations", "stage requires an automations list", node)
		}
		seenStages[stage.ID] = true

		for j, automation := range stage.Automations {
			prefix := fmt.Sprintf("%sautomations[%d].", prefix, j)
			node := manifestField(node, "automations").Content[j]
			if automation.ID == "" || strings.TrimSpace(automation.ID) != automation.ID || seenAutomations[automation.ID] {
				return nil, manifestError(prefix, "id", "use a unique automation ID without surrounding spaces", node)
			}
			if strings.TrimSpace(automation.Uses) == "" {
				return nil, manifestError(prefix, "uses", "automation requires uses", node)
			}
			seenAutomations[automation.ID] = true
			if strings.HasPrefix(automation.Uses, "@superplane/") {
				continue
			}
			resolved, err := ResolveAutomationPath(manifestPath, automation.Uses)
			if err != nil {
				return nil, manifestError(prefix, "uses", fmt.Sprintf("unsafe custom automation path %q: %v", automation.Uses, err), node)
			}
			if !seenReferences[resolved] {
				seenReferences[resolved] = true
				references = append(references, resolved)
			}
		}
	}
	for i, stage := range manifest.Stages {
		if stage.Run != "" && !seenAutomations[stage.Run] {
			return nil, manifestError(fmt.Sprintf("stages[%d].", i), "run", "phase run must identify a declared workspace automation", stageNodes[i])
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
