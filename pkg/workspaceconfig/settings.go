package workspaceconfig

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// AllowsResourceBinding identifies intakes whose resource is a provider filter.
func AllowsResourceBinding(uses string) bool {
	switch uses {
	case "@superplane/intake/sentry-exceptions", "@superplane/intake/jira-issues",
		"@superplane/intake/linear-issues", "@superplane/intake/pagerduty-incidents",
		"@superplane/intake/datadog", "@superplane/intake/webhook", "@superplane/intake/slack-mentions":
		return true
	default:
		return false
	}
}

type SettingsFieldError struct {
	Field   string
	Message string
	node    *yaml.Node
}

func (e *SettingsFieldError) Error() string {
	return fmt.Sprintf("Invalid workspace YAML:\nline %d, column %d: %s: %s", e.node.Line, e.node.Column, e.Field, e.Message)
}

func (e *SettingsFieldError) Location() (int, int) {
	return e.node.Line, e.node.Column
}

// RestrictedSettingsField rejects a selection even when its value is empty or
// equal to the live selection. All Factory YAML entry points use this check.
func RestrictedSettingsField(root *yaml.Node) *SettingsFieldError {
	if node := manifestField(root, "repositories"); node != nil {
		return &SettingsFieldError{"repositories", "Select repositories in workspace settings.", node}
	}
	stages := manifestField(root, "stages")
	if stages == nil || stages.Kind != yaml.SequenceNode {
		return nil
	}
	for i, stage := range stages.Content {
		automations := manifestField(stage, "automations")
		if automations == nil || automations.Kind != yaml.SequenceNode {
			continue
		}
		for j, automation := range automations.Content {
			path := fmt.Sprintf("stages[%d].automations[%d]", i, j)
			for _, section := range []string{"intake", "template"} {
				for _, key := range []string{"default_owner_id", "default_owner_email"} {
					if node := manifestField(automation, "with", section, key); node != nil {
						return &SettingsFieldError{path + ".with." + section + "." + key, "Select the default task owner in automation settings in Backlog.", node}
					}
				}
			}
			binding := manifestField(automation, "binding")
			uses := manifestField(automation, "uses")
			providerResource := uses != nil && AllowsResourceBinding(uses.Value)
			for _, key := range []string{"integration_name", "integration_id"} {
				if node := manifestField(binding, key); node != nil {
					message := "Select the repository connection in workspace settings."
					if providerResource {
						message = "Select the connection in intake settings in Backlog."
					}
					return &SettingsFieldError{path + ".binding." + key, message, node}
				}
			}
			if node := manifestField(binding, "resource_id"); node != nil && uses != nil && !providerResource {
				return &SettingsFieldError{path + ".binding.resource_id", "Select the repository in workspace or automation settings.", node}
			}
			if node := manifestField(automation, "with", "pr_feedback", "runner_integration_ids"); node != nil {
				return &SettingsFieldError{path + ".with.pr_feedback.runner_integration_ids", "Select runner integrations in PR checks settings.", node}
			}
		}
	}
	return nil
}

func manifestField(node *yaml.Node, keys ...string) *yaml.Node {
	for _, key := range keys {
		if node == nil || node.Kind != yaml.MappingNode {
			return nil
		}
		var next *yaml.Node
		for i := 0; i < len(node.Content); i += 2 {
			if node.Content[i].Value == key {
				next = node.Content[i+1]
				break
			}
		}
		node = next
	}
	return node
}
