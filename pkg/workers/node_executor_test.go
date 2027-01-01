package workers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	logrus "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"github.com/superplanehq/superplane/test/support/impl"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type credentialTestAction struct{ core.Action }

func (a credentialTestAction) Configuration() []configuration.Field {
	return []configuration.Field{{Name: "password", Type: configuration.FieldTypeSecretKey, Sensitive: true, Required: true}}
}

func TestNodeExecutorProtectsSavedCredentialBoundary(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	const component, password = "credential-test", "dummy-provider-credential"
	secret, err := support.CreateSecret(t, r, map[string]string{"password": password})
	require.NoError(t, err)
	reference := map[string]any{"secret": secret.Name, "key": "password"}
	var received []string
	r.Registry.Actions[component] = credentialTestAction{impl.NewDummyAction(impl.DummyActionOptions{
		Name: component, ExecuteFunc: func(ctx core.ExecutionContext) error {
			value, err := core.ResolveCredential(ctx.Configuration.(map[string]any)["password"], ctx.Secrets)
			if err != nil {
				return err
			}
			received = append(received, value)
			return ctx.ExecutionState.Pass()
		},
	})}
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "start", Name: "Start", Type: models.NodeTypeTrigger,
		Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "start"}}),
	}}, nil)
	version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	version.Nodes = append(version.Nodes, models.Node{
		ID: "provider", Name: "Provider", Type: models.NodeTypeComponent,
		Ref: models.NodeRef{Component: &models.ComponentRef{Name: component}}, Configuration: map[string]any{"password": reference},
	})
	version.Edges = append(version.Edges, models.Edge{SourceID: "start", TargetID: "provider", Channel: "default"})
	content, err := yaml.VersionToCanvasYAML(canvas.Name, canvas.Description, version)
	require.NoError(t, err)
	_, err = canvases.StageCanvasFiles(ctx, db, canvas, []*pb.CanvasRepositoryFileOperation{{Path: "canvas.yaml", Content: []byte(content)}}, canvases.StagingOptions{Registry: r.Registry})
	require.NoError(t, err)
	staged, err := models.FindStagedFileForUser(db, canvas.ID, r.User, "canvas.yaml")
	require.NoError(t, err)
	assert.NotContains(t, staged.Content, password)
	draft, err := yaml.CanvasDraftFromYAML([]byte(staged.Content))
	require.NoError(t, err)
	assert.Equal(t, reference, draft.Spec.Nodes[1].Configuration["password"])
	committed, err := canvases.CommitCanvasStaging(ctx, db, r.Encryptor, r.Registry, canvas, "Set provider credential", "https://example.test", r.AuthService)
	require.NoError(t, err)
	assert.NotContains(t, committed.String(), password)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	providerIndex := slices.IndexFunc(live.Nodes, func(node models.Node) bool { return node.ID == "provider" })
	require.NotEqual(t, -1, providerIndex)
	assert.Equal(t, reference, live.Nodes[providerIndex].Configuration["password"])

	root := support.EmitCanvasEventForNode(t, canvas.ID, "start", "default", nil)
	node, err := models.FindCanvasNode(db, canvas.ID, "provider")
	require.NoError(t, err)
	assert.Equal(t, reference, node.Configuration.Data()["password"])
	queueItem := models.CanvasNodeQueueItem{WorkflowID: canvas.ID, NodeID: node.NodeID, RunID: root.RunID, RootEventID: root.ID, EventID: root.ID}
	require.NoError(t, db.Create(&queueItem).Error)
	queue := NewNodeQueueWorker(r.Registry, "")
	require.NoError(t, queue.LockAndProcessNode(logrus.NewEntry(logrus.StandardLogger()), *node, time.Now()))
	executions, err := models.ListNodeExecutions(db, canvas.ID, node.NodeID, nil, nil, 10, nil)
	require.NoError(t, err)
	require.Len(t, executions, 1)
	assert.Equal(t, reference, executions[0].Configuration.Data()["password"])
	executor := newTestNodeExecutor(t, r)
	require.NoError(t, executor.LockAndProcessNodeExecution(executions[0].ID))
	require.Equal(t, []string{password}, received)

	// An expression keeps its existing snapshot behavior and stays masked in public history.
	live.Nodes[providerIndex].Configuration["password"] = `{{ "dummy-expression-result" }}`
	content, err = yaml.VersionToCanvasYAML(canvas.Name, canvas.Description, live)
	require.NoError(t, err)
	_, err = canvases.StageCanvasFiles(ctx, db, canvas, []*pb.CanvasRepositoryFileOperation{{Path: "canvas.yaml", Content: []byte(content)}}, canvases.StagingOptions{Registry: r.Registry})
	require.NoError(t, err)
	_, err = canvases.CommitCanvasStaging(ctx, db, r.Encryptor, r.Registry, canvas, "Use an expression", "https://example.test", r.AuthService)
	require.NoError(t, err)
	node, err = models.FindCanvasNode(db, canvas.ID, "provider")
	require.NoError(t, err)
	root = support.EmitCanvasEventForNode(t, canvas.ID, "start", "default", nil)
	queueItem = models.CanvasNodeQueueItem{WorkflowID: canvas.ID, NodeID: node.NodeID, RunID: root.RunID, RootEventID: root.ID, EventID: root.ID}
	require.NoError(t, db.Create(&queueItem).Error)
	require.NoError(t, queue.LockAndProcessNode(logrus.NewEntry(logrus.StandardLogger()), *node, time.Now()))
	executions, err = models.ListNodeExecutions(db, canvas.ID, node.NodeID, nil, nil, 10, nil)
	require.NoError(t, err)
	require.Len(t, executions, 2)
	var expressionExecution models.CanvasNodeExecution
	for _, execution := range executions {
		if execution.RootEventID == root.ID {
			expressionExecution = execution
		}
	}
	require.Equal(t, "dummy-expression-result", expressionExecution.Configuration.Data()["password"])
	require.NoError(t, executor.LockAndProcessNodeExecution(expressionExecution.ID))
	history, err := canvases.ListNodeExecutions(ctx, db, canvas, "provider", nil, nil, 10, nil, r.Registry)
	require.NoError(t, err)
	assert.NotContains(t, history.String(), "dummy-expression-result")

	bad := support.CreateCanvasNodeExecution(t, canvas.ID, node.NodeID, root.ID, root.ID)
	require.NoError(t, db.Model(bad).Update("configuration", datatypes.NewJSONType(map[string]any{
		"password": map[string]any{configuration.KeepMarkerKey: "field:corrupt-snapshot"},
	})).Error)
	require.NoError(t, executor.LockAndProcessNodeExecution(bad.ID))
	failed, err := models.FindNodeExecution(canvas.ID, bad.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionResultFailed, failed.Result)
	assert.Equal(t, `node "provider": unresolved saved value at configuration.password`, failed.ResultMessage)
	assert.Equal(t, []string{password, "dummy-expression-result"}, received)
}

func newTestNodeExecutor(t *testing.T, r *support.ResourceRegistry) *NodeExecutor {
	t.Helper()
	return NewNodeExecutor(
		r.Encryptor,
		r.Registry,
		support.NewOIDCProvider(),
		"http://localhost",
		"http://localhost",
		"",
		r.AuthService,
	)
}

func Test__NodeExecutor_PreventsConcurrentProcessing(t *testing.T) {
	r := support.Setup(t)

	//
	// Create a simple canvas with a trigger and a component node.
	//
	triggerNode := "trigger-1"
	componentNode := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID: triggerNode,
				Type:   models.NodeTypeTrigger,
				Ref:    datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "start"}}),
			},
			{
				NodeID: componentNode,
				Type:   models.NodeTypeComponent,
				Ref:    datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "noop"}}),
			},
		},
		[]models.Edge{
			{SourceID: triggerNode, TargetID: componentNode, Channel: "default"},
		},
	)

	//
	// Create a root event and a pending execution for the component node.
	//
	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, triggerNode, "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, componentNode, rootEvent.ID, rootEvent.ID)

	//
	// Have two workers call LockAndProcessNodeExecution concurrently on the same execution.
	// LockAndProcessNodeExecution uses a transaction with SKIP LOCKED, so only one should actually process.
	//
	results := make(chan error, 2)

	//
	// Create two workers and have them try to process the execution concurrently.
	//
	go func() {
		executor1 := newTestNodeExecutor(t, r)
		results <- executor1.LockAndProcessNodeExecution(execution.ID)
	}()

	go func() {
		executor2 := newTestNodeExecutor(t, r)
		results <- executor2.LockAndProcessNodeExecution(execution.ID)
	}()

	// Collect results - one should succeed (return nil) and one should get ErrRecordLocked
	// because LockAndProcessNodeExecution returns ErrRecordLocked when it can't acquire the lock
	result1 := <-results
	result2 := <-results

	successCount, lockedCount := countConcurrentExecutionResults(t, []error{result1, result2})
	assert.Equal(t, 1, successCount, "Exactly one worker should succeed")
	assert.Equal(t, 1, lockedCount, "Exactly one worker should get ErrRecordLocked")

	//
	// Verify the execution was started and finished (since noop completes immediately).
	// If both workers processed it, we would see inconsistent state or errors.
	//
	updatedExecution, err := models.FindNodeExecution(canvas.ID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionStateFinished, updatedExecution.State)
	assert.Equal(t, models.CanvasNodeExecutionResultPassed, updatedExecution.Result)
}

func Test__NodeExecutor_DoesNotProcessExecutionForSoftDeletedOrganization(t *testing.T) {
	r := support.Setup(t)

	triggerNode := "trigger-1"
	componentNode := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: triggerNode, Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "start"}})},
			{NodeID: componentNode, Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "noop"}})},
		},
		[]models.Edge{
			{SourceID: triggerNode, TargetID: componentNode, Channel: "default"},
		},
	)

	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, triggerNode, "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, componentNode, rootEvent.ID, rootEvent.ID)

	require.NoError(t, models.SoftDeleteOrganization(r.Organization.ID.String()))

	executions, err := models.ListPendingNodeExecutions()
	require.NoError(t, err)
	for _, pending := range executions {
		assert.NotEqual(t, execution.ID, pending.ID)
	}

	executor := newTestNodeExecutor(t, r)
	err = executor.LockAndProcessNodeExecution(execution.ID)
	assert.ErrorIs(t, err, ErrRecordLocked)

	updatedExecution, err := models.FindNodeExecution(canvas.ID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionStatePending, updatedExecution.State)
	assert.Empty(t, updatedExecution.Result)
}

func Test__NodeExecutor_ComponentNodeWithoutStateChange(t *testing.T) {
	r := support.Setup(t)

	//
	// Create a simple canvas with a trigger and an approval component node.
	// The approval component does NOT change state on Execute() - it just sets metadata.
	//
	triggerNode := "trigger-1"
	approvalNode := "approval-1"
	approvalConfiguration := map[string]any{
		"items": []any{
			map[string]any{
				"type": "user",
				"user": r.User.String(),
			},
		},
	}

	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID: triggerNode,
				Type:   models.NodeTypeTrigger,
				Ref:    datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "start"}}),
			},
			{
				NodeID:        approvalNode,
				Type:          models.NodeTypeComponent,
				Ref:           datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "approval"}}),
				Configuration: datatypes.NewJSONType(approvalConfiguration),
			},
		},
		[]models.Edge{
			{SourceID: triggerNode, TargetID: approvalNode, Channel: "default"},
		},
	)

	nodes, err := models.FindCanvasNodes(canvas.ID)
	require.NoError(t, err)

	log.Printf("nodes: %v", nodes)

	//
	// Create a root event and a pending execution for the approval node.
	//
	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, triggerNode, "default", nil)
	execution := support.CreateNodeExecutionWithConfiguration(t, canvas.ID, approvalNode, rootEvent.ID, rootEvent.ID, approvalConfiguration)

	//
	// Process the execution and verify the execution is started but NOT finished.
	// The approval component doesn't call Pass() in Execute(), so it should remain in started state.
	//
	executor := newTestNodeExecutor(t, r)
	err = executor.LockAndProcessNodeExecution(execution.ID)
	require.NoError(t, err)

	// Verify execution moved to started state but not finished,
	// and metadata is updated.
	updatedExecution, err := models.FindNodeExecution(canvas.ID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionStateStarted, updatedExecution.State)
	assert.Equal(t, "", updatedExecution.Result)
	assert.Equal(t, map[string]any{
		"result": "pending",
		"records": []any{
			map[string]any{
				"index": float64(0),
				"type":  "user",
				"state": "pending",
				"user": map[string]any{
					"id":    r.User.String(),
					"name":  r.UserModel.Name,
					"email": r.UserModel.GetEmail(),
				},
			},
		},
	}, updatedExecution.Metadata.Data())
}

func countConcurrentExecutionResults(t *testing.T, results []error) (successCount int, lockedCount int) {
	for i, result := range results {
		switch result {
		case nil:
			successCount++
		case ErrRecordLocked:
			lockedCount++
		default:
			t.Fatalf("Unexpected error from worker %d: %v", i+1, result)
		}
	}
	return successCount, lockedCount
}

func TestClassifyProcessError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "nil", err: nil, want: executorReasonNone},
		{name: "locked", err: ErrRecordLocked, want: executorReasonLocked},
		{name: "not found", err: gorm.ErrRecordNotFound, want: executorReasonNotFound},
		{name: "deadlock", err: errors.New("ERROR: deadlock detected (SQLSTATE 40P01)"), want: executorReasonDeadlock},
		{name: "pg deadlock code", err: &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}, want: executorReasonDeadlock},
		{name: "wrapped pg deadlock", err: fmt.Errorf("update execution: %w", &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}), want: executorReasonDeadlock},
		{name: "internal", err: errors.New("something else"), want: executorReasonInternal},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyProcessError(tt.err); got != tt.want {
				t.Fatalf("classifyProcessError() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClassifyExecutionFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		execution models.CanvasNodeExecution
		want      string
	}{
		{
			name: "passed execution",
			execution: models.CanvasNodeExecution{
				Result: models.CanvasNodeExecutionResultPassed,
			},
			want: executorReasonNone,
		},
		{
			name: "component error",
			execution: models.CanvasNodeExecution{
				Result:        models.CanvasNodeExecutionResultFailed,
				ResultReason:  models.CanvasNodeExecutionResultReasonError,
				ResultMessage: "request failed",
			},
			want: models.CanvasNodeExecutionResultReasonError,
		},
		{
			name: "deadlock message",
			execution: models.CanvasNodeExecution{
				Result:        models.CanvasNodeExecutionResultFailed,
				ResultReason:  models.CanvasNodeExecutionResultReasonError,
				ResultMessage: "ERROR: deadlock detected (SQLSTATE 40P01)",
			},
			want: executorReasonDeadlock,
		},
		{
			name: "custom reason",
			execution: models.CanvasNodeExecution{
				Result:       models.CanvasNodeExecutionResultFailed,
				ResultReason: "timeout",
			},
			want: "timeout",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyExecutionFailure(&tt.execution); got != tt.want {
				t.Fatalf("classifyExecutionFailure() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClassifyAttemptFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		err       error
		execution *models.CanvasNodeExecution
		want      string
	}{
		{
			name: "aborted transaction with deadlock result message",
			err:  errors.New("ERROR: current transaction is aborted, commands ignored until end of transaction block"),
			execution: &models.CanvasNodeExecution{
				Result:        models.CanvasNodeExecutionResultFailed,
				ResultReason:  models.CanvasNodeExecutionResultReasonError,
				ResultMessage: "ERROR: deadlock detected (SQLSTATE 40P01)",
			},
			want: executorReasonDeadlock,
		},
		{
			name: "failed execution without process error",
			execution: &models.CanvasNodeExecution{
				Result:        models.CanvasNodeExecutionResultFailed,
				ResultReason:  models.CanvasNodeExecutionResultReasonError,
				ResultMessage: "request failed",
			},
			want: models.CanvasNodeExecutionResultReasonError,
		},
		{
			name: "process error takes precedence over execution state",
			err:  gorm.ErrRecordNotFound,
			execution: &models.CanvasNodeExecution{
				Result:        models.CanvasNodeExecutionResultFailed,
				ResultReason:  models.CanvasNodeExecutionResultReasonError,
				ResultMessage: "ERROR: deadlock detected (SQLSTATE 40P01)",
			},
			want: executorReasonNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyAttemptFailure(tt.err, tt.execution); got != tt.want {
				t.Fatalf("classifyAttemptFailure() = %q, want %q", got, tt.want)
			}
		})
	}
}

func Test__NodeExecutor_RecordsHostedCreditFailureReasonOnFactoryStep(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	testCases := []struct {
		name           string
		err            error
		expectedReason *string
		expectedResult string
	}{
		{
			name:           "no hosted credit",
			err:            billingmodels.ErrHostedCreditEmpty,
			expectedReason: stringPointer(models.WorkOrderExecutionFailureReasonNoHostedCredit),
			expectedResult: models.SuperPlaneRunnerNoCreditMessage,
		},
		{
			name:           "no business subscription",
			err:            billingmodels.ErrHostedSubscriptionRequired,
			expectedReason: stringPointer(models.WorkOrderExecutionFailureReasonHostedSubscriptionRequired),
			expectedResult: models.SuperPlaneRunnerSubscribeMessage,
		},
		{
			name:           "no workspace budget",
			err:            billingmodels.ErrFactoryHostedBudgetEmpty,
			expectedReason: stringPointer(models.WorkOrderExecutionFailureReasonWorkspaceBudgetEmpty),
			expectedResult: models.SuperPlaneRunnerNoFactoryBudgetMessage,
		},
		{
			name:           "generic error",
			err:            errors.New("boom"),
			expectedReason: nil,
			expectedResult: "prepare hosted run: boom",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			step := dispatchFactoryExecutionForUsageTest(t, r)
			hostedLLM := &testcontexts.HostedLLMContext{CreditErr: tc.err}
			execution := createFactoryStepNodeExecution(t, r, step, func(ctx core.ExecutionContext) error {
				if err := hostedLLM.AssertCreditAvailable(); err != nil {
					return fmt.Errorf("prepare hosted run: %w", err)
				}
				return ctx.ExecutionState.Pass()
			})

			executor := newTestNodeExecutor(t, r)
			logs := captureExecutorLogs(executor)
			require.NoError(t, executor.LockAndProcessNodeExecution(execution.ID))

			failure := actionFailureLog(t, logs)
			assert.Equal(t, step.OrganizationID.String(), failure["organization_id"])
			assert.Equal(t, step.FactoryID.String(), failure["factory_id"])
			assert.Equal(t, step.WorkOrderID.String(), failure["order_id"])
			assertRejectedHostedCredit(t, failure, step.OrganizationID, tc.err)

			updatedExecution, err := models.FindNodeExecution(execution.WorkflowID, execution.ID)
			require.NoError(t, err)
			assert.Equal(t, models.CanvasNodeExecutionResultFailed, updatedExecution.Result)
			assert.Equal(t, tc.expectedResult, updatedExecution.ResultMessage)

			var updatedStep models.FactoryWorkOrderExecution
			require.NoError(t, database.Conn().Where("id = ?", step.ID).First(&updatedStep).Error)
			assert.Equal(t, tc.expectedReason, updatedStep.FailureReason)
		})
	}
}

func Test__NodeExecutor_HostedCreditFailureOutsideFactoryStep(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	componentName := "hosted_credit_" + uuid.New().String()
	r.Registry.Actions[componentName] = impl.NewDummyAction(impl.DummyActionOptions{
		Name: componentName,
		ExecuteFunc: func(ctx core.ExecutionContext) error {
			return billingmodels.ErrHostedCreditEmpty
		},
	})

	componentNode := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID: componentNode,
				Type:   models.NodeTypeComponent,
				Ref:    datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: componentName}}),
			},
		},
		[]models.Edge{},
	)
	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, componentNode, "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, componentNode, rootEvent.ID, rootEvent.ID)

	executor := newTestNodeExecutor(t, r)
	logs := captureExecutorLogs(executor)
	require.NoError(t, executor.LockAndProcessNodeExecution(execution.ID))

	failure := actionFailureLog(t, logs)
	assert.Equal(t, r.Organization.ID.String(), failure["organization_id"])
	_, hasFactory := failure["factory_id"]
	_, hasOrder := failure["order_id"]
	assert.False(t, hasFactory)
	assert.False(t, hasOrder)

	updatedExecution, err := models.FindNodeExecution(canvas.ID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionResultFailed, updatedExecution.Result)
	assert.Equal(t, models.SuperPlaneRunnerNoCreditMessage, updatedExecution.ResultMessage)
}

func TestNodeExecutorKeepsInvalidSSHKeyOutOfErrors(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	const malformedKey = "synthetic:invalid-ssh-key"
	const resultMessage = "failed to parse private key: invalid SSH private key; use a private key in PEM or OpenSSH format"

	for _, tc := range []struct {
		name  string
		value string
	}{
		{name: "plain", value: malformedKey},
		{name: "base64", value: base64.StdEncoding.EncodeToString([]byte(malformedKey))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secret, err := support.CreateSecret(t, r, map[string]string{"key": tc.value})
			require.NoError(t, err)

			const nodeID = "ssh-command"
			config := map[string]any{
				"host":               "127.0.0.1",
				"hostKeyFingerprint": "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
				"port":               22,
				"username":           "test",
				"commands":           "true",
				"timeout":            1,
				"authentication": map[string]any{
					"authMethod": "ssh_key",
					"privateKey": map[string]any{"secret": secret.Name, "key": "key"},
				},
			}
			canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
				NodeID:        nodeID,
				Type:          models.NodeTypeComponent,
				Ref:           datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "ssh"}}),
				Configuration: datatypes.NewJSONType(config),
			}}, nil)
			event := support.EmitCanvasEventForNode(t, canvas.ID, nodeID, "default", nil)
			execution := support.CreateNodeExecutionWithConfiguration(t, canvas.ID, nodeID, event.ID, event.ID, config)

			executor := newTestNodeExecutor(t, r)
			logs := captureExecutorLogs(executor)
			require.NoError(t, executor.LockAndProcessNodeExecution(execution.ID))

			finished, err := models.FindNodeExecution(canvas.ID, execution.ID)
			require.NoError(t, err)
			assert.Equal(t, models.CanvasNodeExecutionStateFinished, finished.State)
			assert.Equal(t, models.CanvasNodeExecutionResultFailed, finished.Result)
			assert.NotContains(t, finished.ResultMessage, malformedKey)
			assert.NotContains(t, logs.String(), malformedKey)
			if tc.value != malformedKey {
				assert.NotContains(t, finished.ResultMessage, tc.value)
				assert.NotContains(t, logs.String(), tc.value)
			}
			// Allow only the fixed error, without key lengths or parser details.
			assert.Equal(t, resultMessage, finished.ResultMessage)
			assert.Equal(t, "failed to execute action: "+resultMessage, actionFailureLog(t, logs)["msg"])
		})
	}
}

func TestNodeExecutorWaitsForCodexSubscriptionReservation(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	step := dispatchFactoryExecutionForUsageTest(t, r)
	busy := &models.CodexConnectionBusyError{TaskID: uuid.New()}
	reserved := true
	execution := createFactoryStepNodeExecution(t, r, step, func(ctx core.ExecutionContext) error {
		if reserved {
			return fmt.Errorf("reserve subscription: %w", busy)
		}
		return ctx.ExecutionState.Pass()
	})
	executor := newTestNodeExecutor(t, r)

	require.ErrorIs(t, executor.LockAndProcessNodeExecution(execution.ID), busy)
	pending, err := models.FindNodeExecution(execution.WorkflowID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionStatePending, pending.State)
	assert.Empty(t, pending.Result)

	reserved = false
	require.NoError(t, executor.LockAndProcessNodeExecution(execution.ID))
	finished, err := models.FindNodeExecution(execution.WorkflowID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionResultPassed, finished.Result)
}

// createFactoryStepNodeExecution creates a pending node execution that
// belongs to the run of the given factory step.
func createFactoryStepNodeExecution(
	t *testing.T,
	r *support.ResourceRegistry,
	step *models.FactoryWorkOrderExecution,
	execute func(ctx core.ExecutionContext) error,
) *models.CanvasNodeExecution {
	t.Helper()

	componentName := "factory_step_" + uuid.New().String()
	r.Registry.Actions[componentName] = impl.NewDummyAction(impl.DummyActionOptions{
		Name:        componentName,
		ExecuteFunc: execute,
	})

	return createFactoryStepNodeExecutionForComponent(t, r, step, componentName)
}

// createFactoryStepNodeExecutionForComponent creates a node execution for a
// registered component and links it to the factory step.
func createFactoryStepNodeExecutionForComponent(
	t *testing.T,
	r *support.ResourceRegistry,
	step *models.FactoryWorkOrderExecution,
	componentName string,
) *models.CanvasNodeExecution {
	t.Helper()

	componentNode := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID: componentNode,
				Type:   models.NodeTypeComponent,
				Ref:    datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: componentName}}),
			},
		},
		[]models.Edge{},
	)

	require.NoError(t, database.Conn().Model(canvas).Update("factory_id", step.FactoryID).Error)

	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, componentNode, "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, componentNode, rootEvent.ID, rootEvent.ID)
	require.NoError(t, database.Conn().
		Model(step).
		Update("run_id", execution.RunID).Error)

	return execution
}

func stringPointer(value string) *string {
	return &value
}

func assertRejectedHostedCredit(t *testing.T, failure map[string]any, orgID uuid.UUID, err error) {
	t.Helper()

	if !errors.Is(err, billingmodels.ErrHostedCreditEmpty) {
		_, present := failure["remaining_micros"]
		assert.False(t, present)
		return
	}

	summary, describeErr := billingmodels.DescribeOrganizationLLMCredit(database.Conn(), orgID)
	require.NoError(t, describeErr)
	assert.Equal(t, float64(summary.RemainingMicros), failure["remaining_micros"])
	assert.Equal(t, float64(summary.WelcomeRemainingMicros), failure["welcome_remaining_micros"])
	assert.Equal(t, float64(summary.IncludedRemainingMicros), failure["included_remaining_micros"])
	assert.Equal(t, float64(summary.PurchasedRemainingMicros), failure["topup_remaining_micros"])
	assert.Equal(t, float64(summary.AdminRemainingMicros), failure["admin_remaining_micros"])
}

func captureExecutorLogs(executor *NodeExecutor) *bytes.Buffer {
	buffer := &bytes.Buffer{}
	logger := logrus.New()
	logger.SetOutput(buffer)
	logger.SetFormatter(&logrus.JSONFormatter{})
	executor.logger = logger.WithField("worker", "NodeExecutor")
	return buffer
}

func actionFailureLog(t *testing.T, buffer *bytes.Buffer) map[string]any {
	t.Helper()

	var failure map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(buffer.Bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var entry map[string]any
		require.NoError(t, json.Unmarshal(line, &entry))
		message, _ := entry["msg"].(string)
		if strings.HasPrefix(message, "failed to execute action") {
			failure = entry
		}
	}
	require.NotNil(t, failure, "expected a failed to execute action log")
	return failure
}

func TestNodeExecutorRejectsUsageWithoutRequiredCard(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	plan := billingmodels.BillingPlan{Key: "card_" + uuid.NewString()[:8], Name: "Card required", Category: "paid", Visibility: "private", CreditFrequency: "none", CreditExpiration: "never"}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err := billingmodels.SetAdminOrganizationPlan(db, r.Organization.ID, plan.Key, nil)
	require.NoError(t, err)
	plan.RequirePaymentMethod = true
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		require.Equal(t, "/customers/external/"+r.Organization.ID.String()+"/payment-methods", req.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "pagination": map[string]int{"max_page": 1}})
	}))
	defer server.Close()
	t.Setenv("POLAR_ACCESS_TOKEN", "test")
	t.Setenv("POLAR_API_BASE_URL", server.URL)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "start", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "start"}})},
		{NodeID: "action", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "noop"}})},
	}, []models.Edge{{SourceID: "start", TargetID: "action", Channel: "default"}})
	event := support.EmitCanvasEventForNode(t, canvas.ID, "start", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "action", event.ID, event.ID)
	require.NoError(t, newTestNodeExecutor(t, r).LockAndProcessNodeExecution(execution.ID))
	saved, err := models.FindNodeExecution(canvas.ID, execution.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasNodeExecutionResultFailed, saved.Result)
	require.Contains(t, saved.ResultMessage, "payment method")
}

func TestNodeExecutorRetriesWhenPaymentMethodVerificationFails(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	plan := billingmodels.BillingPlan{Key: "card_" + uuid.NewString()[:8], Name: "Card required", Category: "paid", Visibility: "private", CreditFrequency: "none", CreditExpiration: "never"}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err := billingmodels.SetAdminOrganizationPlan(db, r.Organization.ID, plan.Key, nil)
	require.NoError(t, err)
	plan.RequirePaymentMethod = true
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Error(w, "polar unavailable", http.StatusInternalServerError)
	}))
	defer server.Close()
	t.Setenv("POLAR_ACCESS_TOKEN", "test")
	t.Setenv("POLAR_API_BASE_URL", server.URL)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "start", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "start"}})},
		{NodeID: "action", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "noop"}})},
	}, []models.Edge{{SourceID: "start", TargetID: "action", Channel: "default"}})
	event := support.EmitCanvasEventForNode(t, canvas.ID, "start", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "action", event.ID, event.ID)
	err = newTestNodeExecutor(t, r).LockAndProcessNodeExecution(execution.ID)
	require.ErrorContains(t, err, "could not verify the organization payment method")
	saved, err := models.FindNodeExecution(canvas.ID, execution.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasNodeExecutionStatePending, saved.State)
}

// Saved configurations must be checked at execution time after a rollout is removed.
func TestNodeExecutorBYOKRevocation(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	db := database.Conn()
	settings, err := models.GetInstallationLLMSettings(db)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Model(&models.InstallationLLMSettings{}).Where("id = ?", settings.ID).Updates(map[string]any{
			"default_hosted_provider": settings.DefaultHostedProvider,
			"default_hosted_model":    settings.DefaultHostedModel,
		}).Error)
	})
	require.NoError(t, db.Model(&models.InstallationLLMSettings{}).Where("id = ?", settings.ID).Updates(map[string]any{
		"default_hosted_provider": models.UsageProviderAnthropic,
		"default_hosted_model":    "hosted-model",
	}).Error)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	calls := 0
	r.Registry.Actions["runnerCodex"] = impl.NewDummyAction(impl.DummyActionOptions{
		Name:        "runnerCodex",
		ExecuteFunc: func(ctx core.ExecutionContext) error { calls++; return ctx.ExecutionState.Pass() },
	})
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "agent", Type: models.NodeTypeComponent,
		Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "runnerCodex"}}),
	}}, nil)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "agent", "default", nil)
	newExecution := func() *models.CanvasNodeExecution {
		execution := support.CreateCanvasNodeExecution(t, canvas.ID, "agent", event.ID, event.ID)
		require.NoError(t, db.Model(execution).Update("configuration", datatypes.NewJSONType(map[string]any{"credentials": map[string]any{"source": "integration"}})).Error)
		return execution
	}
	start := func() *models.CanvasNodeExecution {
		execution := newExecution()
		require.NoError(t, newTestNodeExecutor(t, r).LockAndProcessNodeExecution(execution.ID))
		result, err := models.FindNodeExecution(canvas.ID, execution.ID)
		require.NoError(t, err)
		return result
	}
	require.Equal(t, models.CanvasNodeExecutionResultPassed, start().Result)
	require.Equal(t, 1, calls)
	// A temporary entitlement lookup failure must retry rather than fail the run.
	lookupFailure := errors.New("temporary product-feature lookup failure")
	failLookup := true
	callbackName := "test:byok_lookup_failure"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if failLookup && tx.Statement.Table == "plan_feature_definitions" {
			tx.AddError(lookupFailure)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(callbackName) })
	retry := newExecution()
	require.ErrorIs(t, newTestNodeExecutor(t, r).LockAndProcessNodeExecution(retry.ID), lookupFailure)
	reloaded, err := models.FindNodeExecution(canvas.ID, retry.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasNodeExecutionStatePending, reloaded.State)
	require.Equal(t, 1, calls)
	failLookup = false
	require.NoError(t, newTestNodeExecutor(t, r).LockAndProcessNodeExecution(retry.ID))
	require.Equal(t, 2, calls)
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	denied := start()
	require.Equal(t, models.CanvasNodeExecutionResultFailed, denied.Result)
	require.Contains(t, denied.ResultMessage, "does not have access")
	require.Equal(t, 2, calls)
}

type agentRunnerCase struct {
	name          string
	component     string
	configuration map[string]any
}

var agentRunnerCases = []agentRunnerCase{
	{name: "SuperPlane hosted runner", component: models.SuperPlaneRunnerComponent},
	{
		name:          "BYOK runner",
		component:     "runnerClaudeCode",
		configuration: map[string]any{"credentials": map[string]any{"source": "secret"}},
	},
	{
		name:      "script-only SuperPlane runner",
		component: models.SuperPlaneRunnerComponent,
		configuration: map[string]any{"steps": []any{
			map[string]any{"name": "Bash", "type": "bash", "command": "echo ok"},
			map[string]any{"name": "JavaScript", "type": "javascript", "command": "console.log('ok')"},
		}},
	},
}

// processAgentRunnerStep runs a factory step node for the component and
// returns the node result, the step, and the number of action calls.
func processAgentRunnerStep(t *testing.T, r *support.ResourceRegistry, runner agentRunnerCase) (*models.CanvasNodeExecution, *models.FactoryWorkOrderExecution, int) {
	t.Helper()

	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	calls := 0
	r.Registry.Actions[runner.component] = impl.NewDummyAction(impl.DummyActionOptions{
		Name:        runner.component,
		ExecuteFunc: func(ctx core.ExecutionContext) error { calls++; return ctx.ExecutionState.Pass() },
	})

	step := dispatchFactoryExecutionForUsageTest(t, r)
	execution := createFactoryStepNodeExecutionForComponent(t, r, step, runner.component)
	if runner.configuration != nil {
		require.NoError(t, database.Conn().Model(execution).
			Update("configuration", datatypes.NewJSONType(runner.configuration)).Error)
	}

	require.NoError(t, newTestNodeExecutor(t, r).LockAndProcessNodeExecution(execution.ID))

	saved, err := models.FindNodeExecution(execution.WorkflowID, execution.ID)
	require.NoError(t, err)
	var savedStep models.FactoryWorkOrderExecution
	require.NoError(t, database.Conn().Where("id = ?", step.ID).First(&savedStep).Error)
	return saved, &savedStep, calls
}

func TestNodeExecutorBlocksAgentRunsWithoutActivePlan(t *testing.T) {
	for _, polarToken := range []string{"", "oat_test"} {
		for _, runner := range agentRunnerCases {
			t.Run(fmt.Sprintf("%s with polar token %q", runner.name, polarToken), func(t *testing.T) {
				r := support.Setup(t)
				defer r.Close()
				t.Setenv("POLAR_ACCESS_TOKEN", polarToken)
				_, err := billingmodels.SetAdminOrganizationPlan(database.Conn(), r.Organization.ID, billingmodels.BillingPlanNone, nil)
				require.NoError(t, err)
				credit, err := billingmodels.DescribeOrganizationLLMCredit(database.Conn(), r.Organization.ID)
				require.NoError(t, err)
				require.Greater(t, credit.RemainingMicros, int64(0), "the org must keep leftover credit")

				execution, step, calls := processAgentRunnerStep(t, r, runner)

				assert.Equal(t, 0, calls)
				assert.Equal(t, models.CanvasNodeExecutionResultFailed, execution.Result)
				assert.Equal(t, models.SuperPlaneRunnerSubscribeMessage, execution.ResultMessage)
				assert.Equal(t, stringPointer(models.WorkOrderExecutionFailureReasonHostedSubscriptionRequired), step.FailureReason)
			})
		}
	}
}

func TestNodeExecutorRunsAgentsOnOpenTrial(t *testing.T) {
	for _, runner := range agentRunnerCases {
		t.Run(runner.name, func(t *testing.T) {
			r := support.Setup(t)
			defer r.Close()
			t.Setenv("POLAR_ACCESS_TOKEN", "")
			support.AssignOpenSystemTrial(t, r.Organization.ID)

			execution, step, calls := processAgentRunnerStep(t, r, runner)

			assert.Equal(t, 1, calls)
			assert.Equal(t, models.CanvasNodeExecutionResultPassed, execution.Result)
			assert.Nil(t, step.FailureReason)
		})
	}
}

func TestNodeExecutorPlanGateSkipsOtherComponents(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	_, err := billingmodels.SetAdminOrganizationPlan(database.Conn(), r.Organization.ID, billingmodels.BillingPlanNone, nil)
	require.NoError(t, err)

	step := dispatchFactoryExecutionForUsageTest(t, r)
	calls := 0
	execution := createFactoryStepNodeExecution(t, r, step, func(ctx core.ExecutionContext) error {
		calls++
		return ctx.ExecutionState.Pass()
	})
	require.NoError(t, newTestNodeExecutor(t, r).LockAndProcessNodeExecution(execution.ID))

	saved, err := models.FindNodeExecution(execution.WorkflowID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
	assert.Equal(t, models.CanvasNodeExecutionResultPassed, saved.Result)
}
