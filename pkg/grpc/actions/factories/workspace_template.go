package factories

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

func WorkspaceTemplateBundle(template *models.WorkspaceTemplate) *pb.FactoryConfigurationBundle {
	bundle := &pb.FactoryConfigurationBundle{ManifestPath: template.ManifestPath}
	for _, path := range slices.Sorted(maps.Keys(template.Files)) {
		bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: path, Content: template.Files[path]})
	}
	return bundle
}

// ReviewWorkspaceTemplate validates the portable parts of the bundle. Plan and
// apply validate connections and settings against the destination workspace.
func ReviewWorkspaceTemplate(repository, sha string, entry workspaceconfig.CatalogTemplate) (*models.WorkspaceTemplate, error) {
	owner, _, _ := strings.Cut(repository, "/")
	template := &models.WorkspaceTemplate{
		Handle: "@" + owner + "/" + entry.Name, Repository: repository, SHA: sha, Description: entry.Description,
		ManifestPath: entry.Manifest, Files: map[string]string{},
	}
	for _, file := range entry.Bundle.Files {
		template.Files[file.Path] = file.Content
	}
	manifest, diagnostic := parseFactoryConfigurationBundle(WorkspaceTemplateBundle(template))
	if diagnostic != nil {
		return nil, fmt.Errorf("%s %s: %s", diagnostic.Path, diagnostic.Field, diagnostic.Message)
	}
	if template.Description == "" {
		template.Description = strings.TrimSpace(manifest.Name)
	}
	stages, err := reviewedTemplateStages(manifest, uuid.Nil)
	if err != nil {
		return nil, err
	}
	seenNames := map[string]bool{}
	for index, stage := range manifest.Stages {
		dest := &factoryConfigurationStageTarget{stage: stages[index], key: stages[index].Key}
		for _, automation := range stage.Automations {
			if automation.Name == "" || automation.Name != strings.TrimSpace(automation.Name) || seenNames[automation.Name] {
				return nil, fmt.Errorf("%s: use a unique automation name without surrounding spaces", automation.ID)
			}
			seenNames[automation.Name] = true
			if err := reviewTemplateAutomation(dest, manifest, automation); err != nil {
				return nil, fmt.Errorf("%s: %w", automation.ID, err)
			}
		}
	}
	return template, nil
}

func reviewTemplateAutomation(stage *factoryConfigurationStageTarget, manifest *factoryConfigurationManifest, automation factoryConfigurationAutomation) error {
	if strings.HasPrefix(automation.Uses, "@superplane/") {
		id, ok := configurationBuiltInTemplateID(automation.Uses)
		if !ok {
			return fmt.Errorf("unknown built-in automation %q", automation.Uses)
		}
		if err := validateConfigurationBuiltInStage(id, stage); err != nil {
			return err
		}
		return reviewTemplateBuiltInSettings(id, automation.With)
	}
	if automation.Binding != nil {
		return fmt.Errorf("declare custom automation bindings in the automation file")
	}
	path := manifest.automationPath(automation.Uses)
	doc, err := automationspec.Parse(manifest.Sources[path])
	if err != nil {
		return err
	}
	if err := validateAutomationCanvasPlacement(doc, configurationStagePlacement(stage)); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := doc.ResolveInputs(automation.With); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func reviewTemplateBuiltInSettings(id string, settings map[string]any) error {
	if err := validateFactoryConfigurationBuiltInSettingSections(id, settings); err != nil {
		return err
	}
	if section, ok := settings["template"].(map[string]any); ok {
		if err := applyFactoryConfigurationTemplateSettings(id, section, &factoryTemplateInput{}); err != nil {
			return err
		}
	}
	if section, ok := settings["intake"].(map[string]any); ok {
		if _, err := parseFactoryConfigurationIntakeSettings(strings.TrimPrefix(id, "intake:"), section); err != nil {
			return err
		}
	}
	if section, ok := settings["pr_feedback"].(map[string]any); ok {
		source := models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion
		if id == prFeedbackChecksTemplateID {
			source = models.FactoryPRFeedbackHandlerSourcePullRequestChecks
		}
		if _, err := parseFactoryConfigurationPRFeedbackSettings(source, section); err != nil {
			return err
		}
	}
	// Model availability, thinking levels, and fleets are checked against
	// the workspace's own provider settings when it installs the template.
	if section, ok := settings["agent"].(map[string]any); ok {
		for field := range section {
			if _, ok := factoryConfigurationAgentFields[field]; !ok && field != "fleet" && field != "max_simultaneous_runs" {
				return fmt.Errorf("unsupported agent setting %q", field)
			}
		}
	}
	return nil
}
