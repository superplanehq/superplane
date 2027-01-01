package canvasconfig

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "github.com/superplanehq/superplane/pkg/integrations/grafana"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
)

func TestGrafanaCredentialAdmission(t *testing.T) {
	reg := registry.RegisteredComponents()
	const credential = "dummy-check-credential"
	node := models.Node{ID: "check", Type: models.NodeTypeComponent,
		Ref: models.NodeRef{Component: &models.ComponentRef{Name: "grafana.createHttpSyntheticCheck"}}}
	for _, tc := range []struct {
		name   string
		config map[string]any
		valid  bool
	}{
		{"whole expression", map[string]any{"bearerToken": `{{ root().data.token }}`}, true},
		{"mixed expression", map[string]any{"bearerToken": credential + `{{ root().data.token }}`}, false},
		{"invalid expression", map[string]any{"bearerToken": `{{ . }}`}, false},
		{"reference", map[string]any{"bearerToken": map[string]any{"secret": "check", "key": "token"}}, true},
		{"malformed reference", map[string]any{"bearerToken": map[string]any{"secret": "check", "key": credential, "other": "value"}}, false},
		{"object encoding", map[string]any{"request": `{"basicAuth":{"password":"` + credential + `"}}`}, false},
		{"case-insensitive decoder", map[string]any{"BASICauth": map[string]any{"Password": credential}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incoming := node
			incoming.Configuration = tc.config
			err := ValidateCredentials(reg, []models.Node{incoming}, nil)
			if tc.valid {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "Select an organization secret.")
			assert.NotContains(t, err.Error(), credential)
		})
	}
}

func TestGrafanaRestoresOldFlatBasicAuthMarkerInItsOriginalScope(t *testing.T) {
	reg := registry.RegisteredComponents()
	scope := Scope{CanvasID: uuid.New(), VersionID: uuid.New()}
	stored := models.Node{ID: "check", Type: models.NodeTypeComponent,
		Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "grafana.updateHttpSyntheticCheck"}},
		Configuration: map[string]any{"basicAuth": map[string]any{"username": "check", "password": "dummy-password"}}}
	incoming := stored
	incoming.Configuration = map[string]any{"basicAuth": marker(scope, stored, "configuration.basicAuth", "field")}
	restored, err := RestoreNode(reg, scope, incoming, stored)
	require.NoError(t, err)
	assert.Equal(t, stored.Configuration, restored)
	scope.CanvasID = uuid.New()
	_, err = RestoreNode(reg, scope, incoming, stored)
	require.Error(t, err)
}
