package workspaceconfig

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

type configurationManifestConnection struct {
	IntegrationID   *string `yaml:"integration_id"`
	IntegrationName *string `yaml:"integration_name"`
}

type configurationManifestRepository struct {
	Repository string `yaml:"repository"`
	Ref        string `yaml:"ref"`
}

type configurationManifestRepositories struct {
	Binding           *configurationManifestConnection `yaml:"binding"`
	Primary           *configurationManifestRepository `yaml:"primary"`
	BacklogRepository string                           `yaml:"backlog_repository"`
	Additional        []struct {
		Repository string `yaml:"repository"`
		Ref        string `yaml:"ref"`
		Access     string `yaml:"access"`
		Enabled    *bool  `yaml:"enabled"`
		Provider   string `yaml:"provider"`
	} `yaml:"additional"`
}

// ManifestReferences validates bundle structure and returns unique automation files.
// Live stage kinds, built-in aliases, and settings are validated by the plan engine.
func ManifestReferences(content, manifestPath string) ([]string, error) {
	var manifest struct {
		APIVersion   string                             `yaml:"apiVersion"`
		Kind         string                             `yaml:"kind"`
		Name         string                             `yaml:"name"`
		Repositories *configurationManifestRepositories `yaml:"repositories"`
		Stages       []struct {
			ID          string `yaml:"id"`
			Name        string `yaml:"name"`
			Run         string `yaml:"run"`
			AutoAdvance *bool  `yaml:"auto_advance"`
			Automations []struct {
				ID      string `yaml:"id"`
				Name    string `yaml:"name"`
				Uses    string `yaml:"uses"`
				Binding *struct {
					IntegrationID   *string `yaml:"integration_id"`
					IntegrationName *string `yaml:"integration_name"`
					ResourceID      string  `yaml:"resource_id"`
					TeamID          string  `yaml:"team_id"`
				} `yaml:"binding"`
				With map[string]any `yaml:"with"`
			} `yaml:"automations"`
		} `yaml:"stages"`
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
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		return nil, fmt.Errorf("invalid Factory manifest: %w", err)
	}
	if configurationYAMLHasAlias(&document) {
		return nil, fmt.Errorf("invalid Factory manifest: YAML aliases are not supported")
	}
	if manifest.APIVersion != "v2" || manifest.Kind != "Factory" || strings.TrimSpace(manifest.Name) == "" || len(manifest.Stages) == 0 {
		return nil, fmt.Errorf("invalid Factory manifest: expected a named v2 Factory with stages")
	}
	if repositories := manifest.Repositories; repositories != nil {
		if repositories.Binding == nil || repositories.Binding.IntegrationID == nil && repositories.Binding.IntegrationName == nil {
			return nil, fmt.Errorf("invalid Factory manifest: repositories.binding requires an integration_name or integration_id")
		}
		if err := validateConfigurationConnection(repositories.Binding.IntegrationID, repositories.Binding.IntegrationName); err != nil {
			return nil, fmt.Errorf("invalid Factory manifest: repositories.binding: %w", err)
		}
		if repositories.Primary == nil || strings.TrimSpace(repositories.Primary.Repository) == "" {
			return nil, fmt.Errorf("invalid Factory manifest: repositories.primary.repository is required")
		}
		for index, repository := range repositories.Additional {
			if strings.TrimSpace(repository.Repository) == "" || repository.Access != "read" && repository.Access != "write" {
				return nil, fmt.Errorf("invalid Factory manifest: repositories.additional[%d] requires a repository and access of read or write", index)
			}
		}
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
			if binding := automation.Binding; binding != nil {
				if err := validateConfigurationConnection(binding.IntegrationID, binding.IntegrationName); err != nil {
					return nil, fmt.Errorf("invalid Factory manifest: automation %q binding: %w", automation.ID, err)
				}
			}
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

func validateConfigurationConnection(id, name *string) error {
	if id != nil && name != nil {
		return fmt.Errorf("use either integration_name or integration_id")
	}
	if id != nil && strings.TrimSpace(*id) == "" || name != nil && strings.TrimSpace(*name) == "" {
		return fmt.Errorf("use a nonempty integration_name or integration_id")
	}
	return nil
}

func configurationYAMLHasAlias(node *yaml.Node) bool {
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return true
	}
	for _, child := range node.Content {
		if configurationYAMLHasAlias(child) {
			return true
		}
	}
	return false
}
