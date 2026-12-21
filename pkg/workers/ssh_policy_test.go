package workers

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/ssh"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestSSHWorkersApplyTransactionDestinationPolicy(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	const host = "ssh.test.invalid"
	var resolvedInTransaction int
	reg, err := registry.NewRegistry(r.Encryptor, registry.HTTPOptions{
		PolicyResolverInTransaction: func(tx *gorm.DB) (registry.HTTPPolicy, error) {
			require.NotNil(t, tx)
			resolvedInTransaction++
			return registry.HTTPPolicy{BlockedHosts: []string{host}}, nil
		},
	})
	require.NoError(t, err)
	r.Registry = reg
	secret, err := support.CreateSecret(t, r, map[string]string{"password": "fixture password"})
	require.NoError(t, err)
	config := map[string]any{
		"host": host, "port": 22, "username": "test", "commands": "echo ok", "timeout": 5,
		"hostKeyFingerprint": "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"authentication": map[string]any{
			"authMethod": ssh.AuthMethodPassword,
			"password":   map[string]any{"secret": secret.Name, "key": "password"},
		},
		"connectionRetry": map[string]any{"enabled": true, "retries": 3, "intervalSeconds": 2},
	}
	const node = "ssh-command"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: node, Type: models.NodeTypeComponent,
		Ref:           datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "ssh"}}),
		Configuration: datatypes.NewJSONType(config),
	}}, nil)

	for _, hook := range []string{"", "connectionRetry"} {
		event := support.EmitCanvasEventForNode(t, canvas.ID, node, "default", nil)
		execution := support.CreateNodeExecutionWithConfiguration(t, canvas.ID, node, event.ID, event.ID, config)
		if hook == "" {
			require.NoError(t, newTestNodeExecutor(t, r).LockAndProcessNodeExecution(execution.ID))
		} else {
			metadata := make(map[string]any)
			for key, value := range config {
				metadata[key] = value
			}
			metadata["user"] = "test"
			metadata["attempt"] = 1
			require.NoError(t, db.Model(execution).Updates(map[string]any{
				"metadata": datatypes.NewJSONType(metadata),
				"state":    models.CanvasNodeExecutionStateStarted,
			}).Error)
			runAt := time.Now().Add(-time.Second)
			spec := models.NodeExecutionRequestSpec{InvokeAction: &models.InvokeAction{ActionName: hook}}
			require.NoError(t, execution.CreateRequest(db, models.NodeRequestTypeInvokeAction, spec, &runAt))
			var request models.CanvasNodeRequest
			require.NoError(t, db.Where("execution_id = ?", execution.ID).First(&request).Error)
			worker := NewNodeRequestExecutor(r.Encryptor, reg, "", r.AuthService)
			require.NoError(t, worker.Execute(request))
		}
		stored, err := models.FindNodeExecution(canvas.ID, execution.ID)
		require.NoError(t, err)
		require.Equal(t, models.CanvasNodeExecutionStateFinished, stored.State)
		require.Equal(t, models.CanvasNodeExecutionResultFailed, stored.Result)
		require.Contains(t, stored.ResultMessage, "access to "+host+" is not allowed")
		var pending int64
		require.NoError(t, db.Model(&models.CanvasNodeRequest{}).
			Where("execution_id = ? AND state = ?", execution.ID, models.NodeExecutionRequestStatePending).Count(&pending).Error)
		require.Zero(t, pending)
	}
	require.Equal(t, 2, resolvedInTransaction)
}
