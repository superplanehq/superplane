package factories

import (
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/yaml"
	goyaml "gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

type factoryConfigurationSavedBindingsKey struct{}

func factoryConfigurationSavedBinding(tx *gorm.DB, canvas *models.Canvas) (map[string]any, error) {
	if tx == nil {
		return nil, nil
	}
	if bindings, ok := tx.Statement.Context.Value(factoryConfigurationSavedBindingsKey{}).(map[uuid.UUID]map[string]any); ok {
		// Bulk reset supplies a complete snapshot, including canvases without owners.
		return bindings[canvas.ID], nil
	}
	owner, err := models.FindFactoryConfigurationAutomationByCanvas(tx, canvas.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return owner.Binding, nil
}

func factoryConfigurationSavedBindings(tx *gorm.DB, factory *models.Factory) (map[uuid.UUID]map[string]any, error) {
	owners, err := models.ListFactoryConfigurationAutomations(tx, factory.OrganizationID, factory.ID)
	if err != nil {
		return nil, err
	}
	bindings := make(map[uuid.UUID]map[string]any, len(owners))
	for _, owner := range owners {
		bindings[owner.CanvasID] = owner.Binding
	}
	return bindings, nil
}

// PR feedback settings own the repository. Older automations can also have a
// saved VCS connection that must survive a settings edit or template reset.
func resolveInstalledPRFeedbackBinding(tx *gorm.DB, factory *models.Factory, repository string, saved map[string]any) (*intakeBinding, error) {
	raw, pinned := saved["integration_id"].(string)
	if !pinned {
		return resolvePRFeedbackBinding(tx, factory, repository), nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return nil, err
	}
	integration, err := factoryAutomationIntegrationByID(tx, factory.OrganizationID, id)
	if err != nil {
		return nil, err
	}
	return &intakeBinding{
		Integration:   &yaml.IntegrationRef{ID: raw, Name: integration.InstallationName},
		Configuration: map[string]any{"repository": repository},
		Installation:  integration,
	}, nil
}

func materializeFactoryConfigurationBoundTemplate(tx *gorm.DB, canvas *models.Canvas, template factoryAppTemplate, input factoryTemplateInput, binding map[string]any) (*materializedFactoryTemplate, error) {
	repository, pinnedRepository := binding["resource_id"].(string)
	if pinnedRepository {
		input.installParams["appRepository"] = repository
		input.installParams["backlogRepository"] = repository
	}
	raw, pinnedIntegration := binding["integration_id"].(string)
	rewrites := map[string]factoryTemplateIntegration{}
	var integration *models.Integration
	if pinnedIntegration {
		id, err := uuid.Parse(raw)
		if err != nil {
			return nil, err
		}
		integration, err = factoryAutomationIntegrationByID(tx, canvas.OrganizationID, id)
		if err != nil {
			return nil, err
		}
		input.installParams["githubHost"] = githubHostForVCSIntegration(tx, canvas.OrganizationID, raw)
		replacement := factoryTemplateIntegration{id: raw, name: integration.InstallationName}
		rewrites[template.provider] = replacement
		if previous, exists := input.integrations[template.provider]; exists && previous.name != "" {
			rewrites[previous.name] = replacement
		}
		if input.integrations == nil {
			input.integrations = map[string]factoryTemplateIntegration{}
		}
		input.integrations[template.provider] = replacement
	}
	result, err := materializeFactoryTemplate(template.id, template.provider, input)
	if err != nil || !pinnedRepository && !pinnedIntegration {
		return result, err
	}
	document, err := yaml.CanvasFromYAML([]byte(result.canvasYAML))
	if err != nil {
		return nil, err
	}
	for i := range document.Spec.Nodes {
		node := &document.Spec.Nodes[i]
		if strings.HasPrefix(node.Component, template.provider+".") {
			if pinnedRepository && node.Type == yaml.NodeTypeTrigger {
				if _, listensOnRepository := node.Configuration["repository"]; listensOnRepository {
					node.Configuration["repository"] = repository
				}
			}
			if pinnedIntegration {
				node.Integration = &yaml.IntegrationRef{ID: raw, Name: integration.InstallationName}
			}
		}
		if pinnedIntegration {
			rewriteFactoryIntegrationNames(node.Configuration, rewrites)
		}
	}
	var encoded []byte
	if template.id == scheduledIntakeTemplateID {
		encoded, err = marshalScheduledIntakeCanvas(document)
	} else {
		encoded, err = goyaml.Marshal(document)
	}
	if err != nil {
		return nil, err
	}
	result.canvasYAML = string(encoded)
	return result, nil
}
