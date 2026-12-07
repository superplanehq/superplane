package factories

import (
	"encoding/json"
	"strings"

	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// factoryAssistantBlock is the optional assistant section of a Factory manifest.
// Agent values match automationspec harnesses. claude is the claude-code alias.
type factoryAssistantBlock struct {
	Agent        string `yaml:"agent,omitempty" json:"agent,omitempty"`
	Model        string `yaml:"model,omitempty" json:"model,omitempty"`
	Instructions string `yaml:"instructions,omitempty" json:"instructions,omitempty"`
	Confirm      string `yaml:"confirm,omitempty" json:"confirm,omitempty"`
}

func validateFactoryAssistant(block *factoryAssistantBlock) *pb.FactoryConfigurationDiagnostic {
	if block == nil {
		return nil
	}
	agent := strings.TrimSpace(block.Agent)
	if agent != "" && !validAssistantAgent(agent) {
		return configurationDiagnostic("assistant.agent", "Use superplane, claude-code, codex, or openrouter.")
	}
	block.Agent = agent
	block.Model = strings.TrimSpace(block.Model)
	if block.Model != "" && !knownAssistantModel(block.Model) {
		diagnostic := configurationDiagnostic("assistant.model", "Use a model key for a known provider.")
		diagnostic.Path = "assistant.model"
		return diagnostic
	}
	block.Instructions = strings.TrimSpace(block.Instructions)
	confirm := strings.TrimSpace(block.Confirm)
	if confirm != "" && !models.ValidTaskChatConfirm(confirm) {
		return configurationDiagnostic("assistant.confirm", "Use inferred, always, or explicit_only.")
	}
	block.Confirm = confirm
	if agent == "" && block.Model == "" && block.Instructions == "" && confirm == "" {
		return nil
	}
	return nil
}

func knownAssistantModel(model string) bool {
	if _, err := models.ParseHostedLLMModelKey(model); err == nil {
		return true
	}
	_, err := models.ParseSelectableLLMModelKey(model)
	return err == nil
}

func validAssistantAgent(agent string) bool {
	switch agent {
	case string(automationspec.SuperPlane), string(automationspec.ClaudeCode), string(automationspec.Codex), string(automationspec.OpenRouter), "claude":
		return true
	default:
		return false
	}
}

func factoryAssistantChanged(factory *models.Factory, block *factoryAssistantBlock) bool {
	return assistantBlockJSON(loadFactoryAssistant(factory)) != assistantBlockJSON(normalizedAssistantBlock(block))
}

func loadFactoryAssistant(factory *models.Factory) *factoryAssistantBlock {
	if factory == nil {
		return nil
	}
	config := factory.AssistantConfig()
	block := &factoryAssistantBlock{
		Agent:        config.Agent,
		Model:        config.Model,
		Instructions: config.Instructions,
		Confirm:      config.Confirm,
	}
	return normalizedAssistantBlock(block)
}

func normalizedAssistantBlock(block *factoryAssistantBlock) *factoryAssistantBlock {
	if block == nil {
		return nil
	}
	normalized := &factoryAssistantBlock{
		Agent:        strings.TrimSpace(block.Agent),
		Model:        strings.TrimSpace(block.Model),
		Instructions: strings.TrimSpace(block.Instructions),
		Confirm:      strings.TrimSpace(block.Confirm),
	}
	if normalized.Agent == "" && normalized.Model == "" && normalized.Instructions == "" && normalized.Confirm == "" {
		return nil
	}
	return normalized
}

func assistantBlockJSON(block *factoryAssistantBlock) string {
	if block == nil {
		return ""
	}
	encoded, err := json.Marshal(block)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func saveFactoryAssistant(tx *gorm.DB, factory *models.Factory, block *factoryAssistantBlock) error {
	normalized := normalizedAssistantBlock(block)
	if normalized == nil {
		factory.Assistant = nil
		return tx.Model(factory).Update("assistant", nil).Error
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	factory.Assistant = datatypes.JSON(encoded)
	return tx.Model(factory).Update("assistant", factory.Assistant).Error
}
