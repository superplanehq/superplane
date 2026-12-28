package factories

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/models"
)

func TestPRChecksRequireExplicitCheckNames(t *testing.T) {
	source := models.FactoryPRFeedbackHandlerSourcePullRequestChecks

	for name, names := range map[string]any{
		"empty":    []any{},
		"blank":    []any{"lint", "  "},
		"wildcard": []any{"*"},
		"mixed":    []any{"lint", " * "},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseFactoryConfigurationPRFeedbackSettings(source, map[string]any{"check_names": names})
			require.Error(t, err)
			require.Contains(t, err.Error(), "check_names")
		})
	}

	t.Run("explicit names", func(t *testing.T) {
		settings, err := parseFactoryConfigurationPRFeedbackSettings(source, map[string]any{"check_names": []any{"lint", "build"}})
		require.NoError(t, err)
		require.Equal(t, []string{"lint", "build"}, settings.CheckNames)
	})

	t.Run("missing list blocks plan and apply", func(t *testing.T) {
		_, err := buildConfigurationPRFeedback(nil, &models.Factory{}, "Checks", prFeedbackChecksTemplateID, factoryConfigurationBinding{}, nil, nil, map[string]any{}, &preparedFactoryConfigurationBuiltIn{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "check_names")
		require.Contains(t, err.Error(), "exact check names")
	})
}
