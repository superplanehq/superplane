package automationspec

import "slices"

// Only these catalog providers can be selected in an automation. This list
// lives outside the registry so the automation schema has no registry dependency.
var integrationProviders = []string{"github", "jira", "slack"}

func IntegrationProviders() []string { return slices.Clone(integrationProviders) }
