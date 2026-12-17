package changesets

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	_ "github.com/superplanehq/superplane/pkg/components/runs"
	_ "github.com/superplanehq/superplane/pkg/triggers/messages"
)

func TestCanvasPublisherRequiresClaudeSubscriptionAccess(t *testing.T) {
	r := support.Setup(t)
	support.SetHostedDefaultModel(t, "sonnet")
	db := database.DB(t.Context())
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	agent := componentNode("agent", "Claude agent", "runnerClaudeCode", map[string]any{
		"machineType": "e1-large-amd64",
		"credentials": map[string]any{"source": "subscription"},
		"steps":       []any{map[string]any{"name": "Summarize", "type": "prompt", "prompt": "Summarize this task."}},
	})
	draft, err := models.CreateCommitVersionWithSpecInTransaction(db, canvas.ID, r.User, "Add Claude agent", []models.Node{agent}, nil)
	require.NoError(t, err)

	publisher, err := NewCanvasPublisher(db, canvas, draft, live, canvasPublisherOptions(r))
	require.NoError(t, err)
	err = publisher.Publish(t.Context())
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	unchanged, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Equal(t, live.ID, unchanged.ID)
	_, err = models.FindCanvasNode(db, canvas.ID, agent.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	require.NoError(t, models.EnableExperimentalFeatureInTransaction(db, r.Organization.ID, features.FeatureClaudeCodeBYOS))
	publisher, err = NewCanvasPublisher(db, canvas, draft, live, canvasPublisherOptions(r))
	require.NoError(t, err)
	require.NoError(t, publisher.Publish(t.Context()))
	published, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Equal(t, draft.ID, published.ID)
	stored, err := models.FindCanvasNode(db, canvas.ID, agent.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasNodeStateReady, stored.State)
}

func TestCanvasPublisherSubscriptionIntakePreservesDisconnectedDefaultAndValidatesReplacement(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	subscription := true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	replacement := support.CreateUser(t, r, r.Organization.ID)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		componentCanvasNode("create-task", "Create task", "createWorkOrder", map[string]any{"title": "Incoming task", "defaultOwnerId": r.User.String()}),
	}, nil)
	canvas.FactoryID = &factory.ID
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	_, err = factory.CreateIntake(db, canvas.ID, models.FactoryIntakeSourceGitHubIssues)
	require.NoError(t, err)
	savedConnection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(savedConnection).Updates(map[string]any{"status": models.CodexConnectionStatusDisconnected, "credential_version": 1}).Error)
	// The saved member remains active while their personal connection is absent.
	draft, err := models.CreateCommitVersionWithSpecInTransaction(db, canvas.ID, r.User, "Update task title", []models.Node{
		componentNode("create-task", "Create task", "createWorkOrder", map[string]any{"title": "New title", "defaultOwnerId": r.User.String()}),
	}, nil)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	publisher, err := NewCanvasPublisher(db, canvas, draft, live, canvasPublisherOptions(r))
	require.NoError(t, err)
	require.NoError(t, publisher.Publish(t.Context()))
	retained, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Equal(t, r.User.String(), retained.Nodes[0].Configuration["defaultOwnerId"])
	draft, err = models.CreateCommitVersionWithSpecInTransaction(db, canvas.ID, r.User, "Replace intake owner", []models.Node{
		componentNode("create-task", "Create task", "createWorkOrder", map[string]any{"title": "New title", "defaultOwnerId": replacement.ID.String()}),
	}, nil)
	require.NoError(t, err)
	publisher, err = NewCanvasPublisher(db, canvas, draft, retained, canvasPublisherOptions(r))
	require.NoError(t, err)
	require.ErrorIs(t, publisher.Publish(t.Context()), models.ErrSubscriptionOwnerInvalid)
	unchanged, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Equal(t, retained.ID, unchanged.ID)
	connection, err := models.CreateCodexConnection(db, r.Organization.ID, replacement.ID, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	require.NoError(t, publisher.Publish(t.Context()))
	updated, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Equal(t, draft.ID, updated.ID)
	require.Equal(t, replacement.ID.String(), updated.Nodes[0].Configuration["defaultOwnerId"])
}

func Test__CanvasPublisherOptions_Validate(t *testing.T) {
	r := support.Setup(t)

	validOptions := canvasPublisherOptions(r)
	testCases := []struct {
		name          string
		mutate        func(*CanvasPublisherOptions)
		expectedError string
	}{
		{
			name: "missing registry",
			mutate: func(options *CanvasPublisherOptions) {
				options.Registry = nil
			},
			expectedError: "registry is required",
		},
		{
			name: "missing org id",
			mutate: func(options *CanvasPublisherOptions) {
				options.OrgID = uuid.Nil
			},
			expectedError: "org ID is required",
		},
		{
			name: "missing encryptor",
			mutate: func(options *CanvasPublisherOptions) {
				options.Encryptor = nil
			},
			expectedError: "encryptor is required",
		},
		{
			name: "missing auth service",
			mutate: func(options *CanvasPublisherOptions) {
				options.AuthService = nil
			},
			expectedError: "auth service is required",
		},
		{
			name: "missing webhook base url",
			mutate: func(options *CanvasPublisherOptions) {
				options.WebhookBaseURL = ""
			},
			expectedError: "webhook base URL is required",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			options := validOptions
			tc.mutate(&options)

			err := options.Validate()
			require.ErrorContains(t, err, tc.expectedError)
		})
	}
}

func Test__NewCanvasPublisher(t *testing.T) {
	r := support.Setup(t)

	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			componentCanvasNode("node-a", "Node A", "noop", map[string]any{"before": "value"}),
		},
		nil,
	)

	draft, err := models.CreateCommitVersionWithSpecInTransaction(
		database.Conn(),
		canvas.ID,
		r.User,
		"Test commit",
		[]models.Node{
			componentNode("node-a", "Node A", "noop", map[string]any{"before": "value"}),
		},
		nil,
	)
	require.NoError(t, err)

	liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
	require.NoError(t, err)
	publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))

	require.Nil(t, publisher)
	require.ErrorContains(t, err, "no changes between live and draft version being applied")
}

func TestCanvasPublisherRejectsClaudeSubscriptionDraftAfterFeatureIsDisabled(t *testing.T) {
	r := support.Setup(t)
	support.SetHostedDefaultModel(t, "sonnet")
	ctx := t.Context()
	db := database.DB(ctx)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	configuration := map[string]any{
		"machineType": "e1-large-amd64",
		"credentials": map[string]any{"source": models.UsageFundingSourceSubscription},
		"steps":       []any{map[string]any{"type": "prompt", "name": "Read", "prompt": "Read the input."}},
	}
	draft, err := models.CreateCommitVersionWithSpecInTransaction(db, canvas.ID, r.User, "Add Claude Code", []models.Node{
		componentNode("agent", "Claude Code", "runnerClaudeCode", configuration),
	}, nil)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))

	publisher, err := NewCanvasPublisher(db, canvas, draft, live, canvasPublisherOptions(r))
	require.NoError(t, err)
	err = publisher.Publish(ctx)
	require.ErrorIs(t, err, models.ErrClaudeCodeBYOSDisabled)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	unchanged, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Equal(t, live.ID, unchanged.ID)
	nodes, err := models.FindCanvasNodes(canvas.ID)
	require.NoError(t, err)
	require.Empty(t, nodes)
}

func TestCanvasPublisherAllowsUnrelatedEditsAfterCursorRollback(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	factory, err := models.CreateFactory(db, orgID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	subscription, provider, owner := true, string(models.SubscriptionProviderCursor), r.User.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: &subscription, MemberSubscriptionProvider: &provider, CodexDefaultOwnerID: &owner,
	}))
	configuration := map[string]any{
		"machineType": "e1-large-amd64",
		"credentials": map[string]any{"source": models.UsageFundingSourceSubscription},
		"model":       "claude-opus-4.6",
		"steps":       []any{map[string]any{"type": "prompt", "name": "Read", "prompt": "Read the input."}},
	}
	canvas, _ := support.CreateCanvas(t, orgID, r.User, []models.CanvasNode{
		componentCanvasNode("agent", "Grok Build", models.CursorRunnerComponent, configuration),
	}, nil)
	canvas.FactoryID = &factory.ID
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	require.NoError(t, models.DisableExperimentalFeature(orgID, features.FeatureCursor))

	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	agent := componentNode("agent", "Grok Build", models.CursorRunnerComponent, configuration)
	other := componentNode("other", "Other", "noop", map[string]any{})
	draft, err := models.CreateCommitVersionWithSpecInTransaction(db, canvas.ID, r.User, "Add unrelated node", []models.Node{agent, other}, nil)
	require.NoError(t, err)
	publisher, err := NewCanvasPublisher(db, canvas, draft, live, canvasPublisherOptions(r))
	require.NoError(t, err)
	require.NoError(t, publisher.Publish(t.Context()))
	published, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Equal(t, draft.ID, published.ID)
	require.Equal(t, configuration, findVersionNode(t, published.Nodes, agent.ID).Configuration)

	agent.Configuration["cursorVariant"] = "fast=true"
	edited, err := models.CreateCommitVersionWithSpecInTransaction(db, canvas.ID, r.User, "Change variant", []models.Node{agent, other}, nil)
	require.NoError(t, err)
	publisher, err = NewCanvasPublisher(db, canvas, edited, published, canvasPublisherOptions(r))
	require.NoError(t, err)
	require.ErrorIs(t, publisher.Publish(t.Context()), models.ErrCursorFeatureDisabled)
}

func TestCanvasPublisherRejectsCursorNodeOutsideSubscriptionFactory(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	canvas, _ := support.CreateCanvas(t, orgID, r.User, []models.CanvasNode{
		componentCanvasNode("other", "Other", "noop", map[string]any{}),
	}, nil)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	agent := componentNode("agent", "Grok Build", models.CursorRunnerComponent, map[string]any{
		"credentials": map[string]any{"source": models.UsageFundingSourceSubscription},
	})
	draft, err := models.CreateCommitVersionWithSpecInTransaction(db, canvas.ID, r.User, "Add agent", []models.Node{agent}, nil)
	require.NoError(t, err)
	publisher, err := NewCanvasPublisher(db, canvas, draft, live, canvasPublisherOptions(r))
	require.NoError(t, err)
	err = publisher.Publish(t.Context())
	require.Error(t, err)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func Test__CanvasPublisher_Publish(t *testing.T) {
	t.Run("publishes mixed changes and promotes commit version to live", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				componentCanvasNode("node-b", "Node B", "noop", map[string]any{"value": "remove"}),
			},
			[]models.Edge{
				{SourceID: "node-a", TargetID: "node-b", Channel: "default"},
			},
		)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A Updated", "noop", map[string]any{"value": "after"}),
				componentNode("node-c", "Node C", "noop", map[string]any{"value": "new"}),
			},
			[]models.Edge{
				{SourceID: "node-a", TargetID: "node-c", Channel: "default"},
			},
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		updatedCanvas, err := models.FindCanvasWithoutOrgScope(canvas.ID)
		require.NoError(t, err)
		require.NotNil(t, updatedCanvas.LiveVersionID)
		require.Equal(t, draft.ID, *updatedCanvas.LiveVersionID)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		require.NotEmpty(t, publishedVersion.CommitMessage)
		require.Equal(
			t,
			datatypes.NewJSONSlice([]models.Edge{{SourceID: "node-a", TargetID: "node-c", Channel: "default"}}),
			publishedVersion.Edges,
		)

		versionNodeA := findVersionNode(t, publishedVersion.Nodes, "node-a")
		versionNodeC := findVersionNode(t, publishedVersion.Nodes, "node-c")
		require.Equal(t, "Node A Updated", versionNodeA.Name)
		require.Equal(t, map[string]any{"value": "after"}, versionNodeA.Configuration)
		require.Equal(t, "Node C", versionNodeC.Name)
		require.Equal(t, map[string]any{"value": "new"}, versionNodeC.Configuration)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		require.Len(t, activeNodes, 2)

		activeNodeA := findCanvasNode(t, activeNodes, "node-a")
		activeNodeC := findCanvasNode(t, activeNodes, "node-c")
		require.Equal(t, "Node A Updated", activeNodeA.Name)
		require.Equal(t, map[string]any{"value": "after"}, activeNodeA.Configuration.Data())
		require.Equal(t, models.CanvasNodeStateReady, activeNodeA.State)
		require.Equal(t, "Node C", activeNodeC.Name)
		require.Equal(t, map[string]any{"value": "new"}, activeNodeC.Configuration.Data())
		require.Equal(t, models.CanvasNodeStateReady, activeNodeC.State)

		allNodes, err := models.FindCanvasNodesUnscoped(canvas.ID)
		require.NoError(t, err)
		deletedNode := findCanvasNode(t, allNodes, "node-b")
		require.True(t, deletedNode.DeletedAt.Valid)
	})

	t.Run("deleting node cancels active executions and finishes affected runs", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("approval-node", "Approval", "approval", map[string]any{}),
			},
			nil,
		)

		rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, "approval-node", "default", nil)
		require.NoError(t, rootEvent.Routed())

		execution := support.CreateNodeExecutionWithConfiguration(t, canvas.ID, "approval-node", rootEvent.ID, rootEvent.ID, map[string]any{})
		require.NoError(t, database.Conn().Model(execution).Updates(map[string]any{
			"state": models.CanvasNodeExecutionStateStarted,
		}).Error)
		queueItem := support.CreateQueueItem(t, canvas.ID, "approval-node", rootEvent.ID, rootEvent.ID)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Remove approval",
			[]models.Node{},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		var updatedExecution models.CanvasNodeExecution
		err = database.Conn().Where("id = ?", execution.ID).First(&updatedExecution).Error
		require.NoError(t, err)
		require.Equal(t, models.CanvasNodeExecutionStateCancelling, updatedExecution.State)

		queueItems, err := models.ListNodeQueueItems(database.Conn(), canvas.ID, "approval-node", 10, nil)
		require.NoError(t, err)
		require.Empty(t, queueItems)

		updatedRun, err := models.FindCanvasRunByRootEventInTransaction(database.Conn(), rootEvent.ID)
		require.NoError(t, err)
		require.Equal(t, models.CanvasRunStateStarted, updatedRun.State)

		result := publisher.Result()
		require.Contains(t, result.CancelledExecutionIDs, execution.ID)
		require.Len(t, result.DeletedQueueItems, 1)
		require.Equal(t, queueItem.ID, result.DeletedQueueItems[0].ID)
		require.Equal(t, rootEvent.RunID, result.DeletedQueueItems[0].RunID)
	})

	t.Run("setup errors are persisted in node state and published version", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				componentNode("node-broken", "Node Broken", "missingcomponent", map[string]any{}),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		brokenNode := findCanvasNode(t, activeNodes, "node-broken")
		require.Equal(t, models.CanvasNodeStateError, brokenNode.State)
		require.NotNil(t, brokenNode.StateReason)
		require.Contains(t, *brokenNode.StateReason, "action missingcomponent not registered")

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		brokenVersionNode := findVersionNode(t, publishedVersion.Nodes, "node-broken")
		require.NotNil(t, brokenVersionNode.ErrorMessage)
		require.Contains(t, *brokenVersionNode.ErrorMessage, "action missingcomponent not registered")
	})

	t.Run("add node preserves metadata from draft version", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		expectedMetadata := map[string]any{
			"webhook_url":    "https://example.com/webhooks/123",
			"authentication": "signature",
		}

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				{
					ID:            "node-b",
					Name:          "Node B",
					Type:          models.NodeTypeComponent,
					Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "noop"}},
					Configuration: map[string]any{"value": "new"},
					Metadata:      expectedMetadata,
					Position:      models.Position{X: 10, Y: 20},
				},
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		activeNodeB := findCanvasNode(t, activeNodes, "node-b")
		require.Equal(t, expectedMetadata, activeNodeB.Metadata.Data())
	})

	t.Run("add node persists setup metadata into published version", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{},
			nil,
		)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				{
					ID:            "approval-node",
					Name:          "Approval Node",
					Type:          models.NodeTypeComponent,
					Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "approval"}},
					Configuration: map[string]any{},
					Metadata:      map[string]any{},
					Position:      models.Position{X: 10, Y: 20},
				},
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)

		activeNode := findCanvasNode(t, activeNodes, "approval-node")
		activeMetadata := activeNode.Metadata.Data()
		require.Contains(t, activeMetadata, "records")

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)

		publishedNode := findVersionNode(t, publishedVersion.Nodes, "approval-node")
		require.Equal(t, activeMetadata, publishedNode.Metadata)
	})

	t.Run("add schedule trigger to live canvas creates pending node request", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{},
			nil,
		)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				triggerNode("schedule-trigger", "Schedule Trigger", "schedule", map[string]any{
					"type":            "minutes",
					"minutesInterval": 1,
				}),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		request, err := models.FindPendingRequestForNode(database.Conn(), canvas.ID, "schedule-trigger")
		require.NoError(t, err)
		require.Equal(t, models.NodeRequestTypeInvokeAction, request.Type)
		require.NotNil(t, request.Spec.Data().InvokeAction)
		require.Equal(t, "emitEvent", request.Spec.Data().InvokeAction.ActionName)
		require.Equal(t, map[string]any{}, request.Spec.Data().InvokeAction.Parameters)
	})

	t.Run("self-referential runApp resolves onRun added in the same publish", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{},
			nil,
		)

		// runApp listed before its target onRun — previously Setup ran immediately
		// after each insert, so GetNode failed with "record not found".
		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Add babysit flow",
			[]models.Node{
				componentNode("babysit", "Babysit", "runApp", map[string]any{
					"app":        canvas.ID.String(),
					"node":       "start-babysitting",
					"parameters": map[string]any{},
					"timeout":    3600,
				}),
				triggerNode("start-babysitting", "Start Babysitting", "onRun", map[string]any{
					"parameters": []any{},
				}),
			},
			[]models.Edge{
				{SourceID: "start-babysitting", TargetID: "babysit", Channel: "default"},
			},
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		babysit := findCanvasNode(t, activeNodes, "babysit")
		require.Equal(t, models.CanvasNodeStateReady, babysit.State)
		require.Nil(t, babysit.StateReason)

		metadata := babysit.Metadata.Data()
		appMeta, ok := metadata["app"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, canvas.ID.String(), appMeta["id"])
		nodeMeta, ok := metadata["node"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "start-babysitting", nodeMeta["id"])
		require.Equal(t, "Start Babysitting", nodeMeta["name"])
	})

	t.Run("add node skips setup when node already has error", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		existingError := "invalid configuration from previous validation"
		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				{
					ID:            "node-broken",
					Name:          "Node Broken",
					Type:          models.NodeTypeComponent,
					Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "missingcomponent"}},
					Configuration: map[string]any{},
					Metadata:      map[string]any{},
					Position:      models.Position{X: 10, Y: 20},
					ErrorMessage:  &existingError,
				},
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		brokenNode := findCanvasNode(t, activeNodes, "node-broken")
		require.Equal(t, models.CanvasNodeStateError, brokenNode.State)
		require.NotNil(t, brokenNode.StateReason)
		require.Equal(t, existingError, *brokenNode.StateReason)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		brokenVersionNode := findVersionNode(t, publishedVersion.Nodes, "node-broken")
		require.NotNil(t, brokenVersionNode.ErrorMessage)
		require.Equal(t, existingError, *brokenVersionNode.ErrorMessage)
	})

	t.Run("add node with stale integration id publishes as errored node without foreign key", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		staleIntegrationID := uuid.New().String()
		existingError := "integration not found or does not belong to this organization"
		draftNode := componentNode("node-broken", "Node Broken", "github.getIssue", map[string]any{})
		draftNode.IntegrationID = &staleIntegrationID
		draftNode.ErrorMessage = &existingError

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				draftNode,
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		brokenNode := findCanvasNode(t, activeNodes, "node-broken")
		require.Equal(t, models.CanvasNodeStateError, brokenNode.State)
		require.NotNil(t, brokenNode.StateReason)
		require.Equal(t, existingError, *brokenNode.StateReason)
		require.Nil(t, brokenNode.AppInstallationID)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		brokenVersionNode := findVersionNode(t, publishedVersion.Nodes, "node-broken")
		require.Equal(t, &staleIntegrationID, brokenVersionNode.IntegrationID)
		require.NotNil(t, brokenVersionNode.ErrorMessage)
		require.Equal(t, existingError, *brokenVersionNode.ErrorMessage)
	})

	t.Run("update node skips setup when node already has error", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "missingcomponent", map[string]any{"value": "before"}),
			},
			nil,
		)

		existingError := "node has invalid setup data"
		staleIntegrationID := uuid.New().String()
		draftNode := componentNode("node-a", "Node A Updated", "missingcomponent", map[string]any{"value": "after"})
		draftNode.ErrorMessage = &existingError
		draftNode.IntegrationID = &staleIntegrationID

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				draftNode,
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		activeNode := findCanvasNode(t, activeNodes, "node-a")
		require.Equal(t, "Node A Updated", activeNode.Name)
		require.Equal(t, map[string]any{"value": "after"}, activeNode.Configuration.Data())
		require.Equal(t, models.CanvasNodeStateError, activeNode.State)
		require.NotNil(t, activeNode.StateReason)
		require.Equal(t, existingError, *activeNode.StateReason)
		require.Nil(t, activeNode.AppInstallationID)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		updatedVersionNode := findVersionNode(t, publishedVersion.Nodes, "node-a")
		require.NotNil(t, updatedVersionNode.ErrorMessage)
		require.Equal(t, existingError, *updatedVersionNode.ErrorMessage)
	})

	t.Run("publish replaces a runner implementation and keeps the node id", func(t *testing.T) {
		r := support.Setup(t)

		now := time.Now()
		staleWebhookID := uuid.New()
		require.NoError(t, database.Conn().Create(&models.Webhook{
			ID:        staleWebhookID,
			State:     models.WebhookStateReady,
			Secret:    []byte("secret"),
			CreatedAt: &now,
			UpdatedAt: &now,
		}).Error)

		existingNode := componentCanvasNode("node-a", "Node A", "runnerBash", runnerConfiguration())
		existingNode.WebhookID = &staleWebhookID

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{existingNode},
			nil,
		)

		err := database.Conn().
			Model(&models.CanvasNode{}).
			Where("workflow_id = ?", canvas.ID).
			Where("node_id = ?", "node-a").
			Update("webhook_id", staleWebhookID).
			Error
		require.NoError(t, err)

		storedNode, err := models.FindCanvasNode(database.Conn(), canvas.ID, "node-a")
		require.NoError(t, err)
		require.NotNil(t, storedNode.WebhookID)
		require.Equal(t, staleWebhookID, *storedNode.WebhookID)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "runnerPython", runnerConfiguration()),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		activeNode := findCanvasNode(t, activeNodes, "node-a")
		require.Equal(t, models.NodeTypeComponent, activeNode.Type)
		require.Equal(t, "runnerPython", activeNode.Ref.Data().Component.Name)
		require.Equal(t, models.CanvasNodeStateReady, activeNode.State)
		if activeNode.WebhookID != nil {
			require.NotEqual(t, staleWebhookID, *activeNode.WebhookID)
		}

		staleWebhookNodes, err := models.FindWebhookNodesInTransaction(database.Conn(), staleWebhookID)
		require.NoError(t, err)
		require.Empty(t, staleWebhookNodes)

		var staleWebhook models.Webhook
		err = database.Conn().Unscoped().First(&staleWebhook, staleWebhookID).Error
		require.NoError(t, err)
		require.True(t, staleWebhook.DeletedAt.Valid)
	})

	t.Run("publish restore strips stale app subscription id from node metadata", func(t *testing.T) {
		r := support.Setup(t)

		staleSubscriptionID := uuid.New().String()
		existingNode := componentCanvasNode("node-a", "Node A", "runnerBash", runnerConfiguration())
		existingNode.Metadata = datatypes.NewJSONType(map[string]any{
			"appSubscriptionID": staleSubscriptionID,
			"keepMe":            "yes",
		})

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{existingNode},
			nil,
		)

		draftNode := componentNode("node-a", "Node A", "runnerPython", runnerConfiguration())
		draftNode.Metadata = map[string]any{
			"appSubscriptionID": staleSubscriptionID,
			"keepMe":            "yes",
		}

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{draftNode},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		activeNode := findCanvasNode(t, activeNodes, "node-a")
		require.Equal(t, "runnerPython", activeNode.Ref.Data().Component.Name)
		require.NotContains(t, activeNode.Metadata.Data(), "appSubscriptionID")
		require.Equal(t, "yes", activeNode.Metadata.Data()["keepMe"])

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		updatedVersionNode := findVersionNode(t, publishedVersion.Nodes, "node-a")
		require.NotContains(t, updatedVersionNode.Metadata, "appSubscriptionID")
		require.Equal(t, "yes", updatedVersionNode.Metadata["keepMe"])
	})

	t.Run("update node allows assigning the first implementation to a placeholder component", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				unimplementedComponentCanvasNode("node-a", "New Component", map[string]any{}),
			},
			nil,
		)

		errorMessage := "component name is required"
		err := database.Conn().
			Model(&models.CanvasNode{}).
			Where("workflow_id = ?", canvas.ID).
			Where("node_id = ?", "node-a").
			Updates(map[string]any{
				"state":        models.CanvasNodeStateError,
				"state_reason": errorMessage,
			}).
			Error
		require.NoError(t, err)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "No-op", "noop", map[string]any{}),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		activeNode := findCanvasNode(t, activeNodes, "node-a")
		require.Equal(t, models.NodeTypeComponent, activeNode.Type)
		require.Equal(t, "noop", activeNode.Ref.Data().Component.Name)
		require.Equal(t, models.CanvasNodeStateReady, activeNode.State)
		require.Nil(t, activeNode.StateReason)
	})

	t.Run("publish replaces a component with a widget and keeps the node id", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				widgetNode("node-a", "Node A", "group", map[string]any{}),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		require.Empty(t, activeNodes)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		updatedVersionNode := findVersionNode(t, publishedVersion.Nodes, "node-a")
		require.Equal(t, models.NodeTypeWidget, updatedVersionNode.Type)
		require.Equal(t, "group", updatedVersionNode.Ref.Widget.Name)
	})

	t.Run("update widget ignores deleted component tombstone", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		activeNode, err := models.FindCanvasNode(database.Conn(), canvas.ID, "node-a")
		require.NoError(t, err)
		require.NoError(t, models.DeleteCanvasNode(database.Conn(), *activeNode))

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		err = models.PromoteToLiveInTransaction(
			database.Conn(),
			liveVersion,
			[]models.Node{
				widgetNode("node-a", "Widget Before", "group", map[string]any{}),
			},
			nil,
		)
		require.NoError(t, err)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				widgetNode("node-a", "Widget After", "group", map[string]any{}),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err = models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		require.Empty(t, activeNodes)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		updatedVersionNode := findVersionNode(t, publishedVersion.Nodes, "node-a")
		require.Equal(t, "Widget After", updatedVersionNode.Name)
		require.Equal(t, models.NodeTypeWidget, updatedVersionNode.Type)
		require.Equal(t, "group", updatedVersionNode.Ref.Widget.Name)
	})

	t.Run("publish replaces a widget implementation and keeps the node id", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			nil,
			nil,
		)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		err = models.PromoteToLiveInTransaction(
			database.Conn(),
			liveVersion,
			[]models.Node{
				widgetNode("node-a", "Widget Before", "group", map[string]any{}),
			},
			nil,
		)
		require.NoError(t, err)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				widgetNode("node-a", "Widget After", "annotation", map[string]any{}),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err = models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		updatedVersionNode := findVersionNode(t, publishedVersion.Nodes, "node-a")
		require.Equal(t, "annotation", updatedVersionNode.Ref.Widget.Name)
		require.Equal(t, "Widget After", updatedVersionNode.Name)
	})

	t.Run("add node with conflicting id rewrites id in db and published version", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		conflictingID := "node-conflict"
		legacyNode := componentCanvasNode(conflictingID, "Legacy Node", "noop", map[string]any{"value": "legacy"})
		legacyNode.WorkflowID = canvas.ID
		legacyNode.State = models.CanvasNodeStateReady
		require.NoError(t, database.Conn().Create(&legacyNode).Error)
		require.NoError(t, database.Conn().Delete(&legacyNode).Error)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				componentNode(conflictingID, "Node Conflict", "noop", map[string]any{"value": "new"}),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)

		index := slices.IndexFunc(activeNodes, func(node models.CanvasNode) bool {
			return node.Name == "Node Conflict"
		})
		require.True(t, index != -1, "expected added node with conflicting ID")

		addedNode := activeNodes[index]
		require.NotEqual(t, conflictingID, addedNode.NodeID)
		require.Equal(t, "Node Conflict", addedNode.Name)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)

		versionHasOldID := slices.ContainsFunc(publishedVersion.Nodes, func(node models.Node) bool {
			return node.ID == conflictingID
		})
		require.False(t, versionHasOldID)

		versionHasNewID := slices.ContainsFunc(publishedVersion.Nodes, func(node models.Node) bool {
			return node.ID == addedNode.NodeID && node.Name == "Node Conflict"
		})
		require.True(t, versionHasNewID)
	})

	t.Run("add trigger with conflicting id rewrites connected edge source", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		conflictingID := "pr-opened"
		legacyNode := componentCanvasNode(conflictingID, "Legacy Trigger", "noop", map[string]any{"value": "legacy"})
		legacyNode.WorkflowID = canvas.ID
		legacyNode.State = models.CanvasNodeStateReady
		require.NoError(t, database.Conn().Create(&legacyNode).Error)
		require.NoError(t, database.Conn().Delete(&legacyNode).Error)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				triggerNode(conflictingID, "PR Opened", "schedule", map[string]any{
					"type":            "minutes",
					"minutesInterval": 1,
				}),
			},
			[]models.Edge{
				{SourceID: conflictingID, TargetID: "node-a", Channel: "default"},
			},
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		index := slices.IndexFunc(activeNodes, func(node models.CanvasNode) bool {
			return node.Name == "PR Opened"
		})
		require.True(t, index != -1, "expected added trigger with conflicting ID")

		addedTrigger := activeNodes[index]
		require.NotEqual(t, conflictingID, addedTrigger.NodeID)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		require.Equal(
			t,
			datatypes.NewJSONSlice([]models.Edge{{SourceID: addedTrigger.NodeID, TargetID: "node-a", Channel: "default"}}),
			publishedVersion.Edges,
		)
	})

	t.Run("add node with conflicting id and setup error does not duplicate final nodes", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			nil,
		)

		conflictingID := "node-conflict-error"
		legacyNode := componentCanvasNode(conflictingID, "Legacy Node", "noop", map[string]any{"value": "legacy"})
		legacyNode.WorkflowID = canvas.ID
		legacyNode.State = models.CanvasNodeStateReady
		require.NoError(t, database.Conn().Create(&legacyNode).Error)
		require.NoError(t, database.Conn().Delete(&legacyNode).Error)

		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				componentNode(conflictingID, "Node Conflict Broken", "missingcomponent", map[string]any{}),
			},
			nil,
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		activeNodes, err := models.FindCanvasNodes(canvas.ID)
		require.NoError(t, err)
		index := slices.IndexFunc(activeNodes, func(node models.CanvasNode) bool {
			return node.Name == "Node Conflict Broken"
		})
		require.True(t, index != -1, "expected added node with conflicting ID and setup error")

		addedNode := activeNodes[index]
		require.NotEqual(t, conflictingID, addedNode.NodeID)
		require.Equal(t, models.CanvasNodeStateError, addedNode.State)
		require.NotNil(t, addedNode.StateReason)
		require.Contains(t, *addedNode.StateReason, "action missingcomponent not registered")

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)

		oldIDCount := 0
		newIDCount := 0
		for _, node := range publishedVersion.Nodes {
			if node.ID == conflictingID {
				oldIDCount++
			}

			if node.ID == addedNode.NodeID {
				newIDCount++
				require.Equal(t, "Node Conflict Broken", node.Name)
				require.NotNil(t, node.ErrorMessage)
				require.Contains(t, *node.ErrorMessage, "action missingcomponent not registered")
			}
		}

		require.Equal(t, 0, oldIDCount)
		require.Equal(t, 1, newIDCount)
	})

	t.Run("filters edges that reference nodes removed from final graph", func(t *testing.T) {
		r := support.Setup(t)

		canvas, _ := support.CreateCanvas(
			t,
			r.Organization.ID,
			r.User,
			[]models.CanvasNode{
				componentCanvasNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
				componentCanvasNode("node-b", "Node B", "noop", map[string]any{"value": "remove"}),
			},
			[]models.Edge{
				{SourceID: "node-a", TargetID: "node-b", Channel: "default"},
			},
		)

		// Intentionally keep an invalid edge in draft to assert publisher-side sanitization.
		draft, err := models.CreateCommitVersionWithSpecInTransaction(
			database.Conn(),
			canvas.ID,
			r.User,
			"Test commit",
			[]models.Node{
				componentNode("node-a", "Node A", "noop", map[string]any{"value": "before"}),
			},
			[]models.Edge{
				{SourceID: "node-a", TargetID: "node-b", Channel: "default"},
			},
		)
		require.NoError(t, err)

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
		require.NoError(t, err)
		publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
		require.NoError(t, err)

		err = publisher.Publish(context.Background())
		require.NoError(t, err)

		publishedVersion, err := models.FindCanvasVersionInTransaction(database.Conn(), canvas.ID, draft.ID)
		require.NoError(t, err)
		require.Empty(t, publishedVersion.Edges)
	})
}

func componentCanvasNode(nodeID string, name string, component string, configuration map[string]any) models.CanvasNode {
	return models.CanvasNode{
		NodeID:        nodeID,
		Name:          name,
		Type:          models.NodeTypeComponent,
		Ref:           datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: component}}),
		Configuration: datatypes.NewJSONType(configuration),
		Metadata:      datatypes.NewJSONType(map[string]any{}),
		Position:      datatypes.NewJSONType(models.Position{X: 10, Y: 20}),
	}
}

func unimplementedComponentCanvasNode(nodeID string, name string, configuration map[string]any) models.CanvasNode {
	return models.CanvasNode{
		NodeID:        nodeID,
		Name:          name,
		Type:          models.NodeTypeComponent,
		Ref:           datatypes.NewJSONType(models.NodeRef{}),
		Configuration: datatypes.NewJSONType(configuration),
		Metadata:      datatypes.NewJSONType(map[string]any{}),
		Position:      datatypes.NewJSONType(models.Position{X: 10, Y: 20}),
	}
}

func componentNode(nodeID string, name string, component string, configuration map[string]any) models.Node {
	return models.Node{
		ID:            nodeID,
		Name:          name,
		Type:          models.NodeTypeComponent,
		Ref:           models.NodeRef{Component: &models.ComponentRef{Name: component}},
		Configuration: configuration,
		Metadata:      map[string]any{},
		Position:      models.Position{X: 10, Y: 20},
	}
}

func runnerConfiguration() map[string]any {
	return map[string]any{
		"machine_type":   "e1-large-amd64",
		"execution_mode": "host",
		"script":         "echo hello",
	}
}

func triggerNode(nodeID string, name string, trigger string, configuration map[string]any) models.Node {
	return models.Node{
		ID:            nodeID,
		Name:          name,
		Type:          models.NodeTypeTrigger,
		Ref:           models.NodeRef{Trigger: &models.TriggerRef{Name: trigger}},
		Configuration: configuration,
		Metadata:      map[string]any{},
		Position:      models.Position{X: 10, Y: 20},
	}
}

func widgetNode(nodeID string, name string, widget string, configuration map[string]any) models.Node {
	return models.Node{
		ID:            nodeID,
		Name:          name,
		Type:          models.NodeTypeWidget,
		Ref:           models.NodeRef{Widget: &models.WidgetRef{Name: widget}},
		Configuration: configuration,
		Metadata:      map[string]any{},
		Position:      models.Position{X: 10, Y: 20},
	}
}

func canvasPublisherOptions(r *support.ResourceRegistry) CanvasPublisherOptions {
	return CanvasPublisherOptions{
		Registry:       r.Registry,
		OrgID:          r.Organization.ID,
		Encryptor:      r.Encryptor,
		AuthService:    r.AuthService,
		WebhookBaseURL: "https://example.com/webhooks",
	}
}

func Test__CanvasPublisher__DatadogMonitorSurvivesFailedPublish(t *testing.T) {
	r := support.Setup(t)
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{datadogIntakeNode("intake")},
		nil,
	)

	draft, err := models.CreateCommitVersionWithSpecInTransaction(
		database.Conn(),
		canvas.ID,
		r.User,
		"Remove intake",
		[]models.Node{},
		nil,
	)
	require.NoError(t, err)
	liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
	require.NoError(t, err)

	err = database.Conn().Transaction(func(tx *gorm.DB) error {
		publisher, err := NewCanvasPublisher(tx, canvas, draft, liveVersion, canvasPublisherOptions(r))
		if err != nil {
			return err
		}
		if err := publisher.Publish(context.Background()); err != nil {
			return err
		}
		return errors.New("stop publish")
	})

	require.ErrorContains(t, err, "stop publish")
	node, err := models.FindCanvasNode(database.Conn(), canvas.ID, "intake")
	require.NoError(t, err)
	require.Equal(t, "9", node.Metadata.Data()["monitorId"])
}

func Test__CanvasPublisher__DeletedDatadogIntakeKeepsMonitorID(t *testing.T) {
	r := support.Setup(t)
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{datadogIntakeNode("intake")},
		nil,
	)

	draft, err := models.CreateCommitVersionWithSpecInTransaction(
		database.Conn(),
		canvas.ID,
		r.User,
		"Remove intake",
		[]models.Node{},
		nil,
	)
	require.NoError(t, err)
	liveVersion, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
	require.NoError(t, err)
	publisher, err := NewCanvasPublisher(database.Conn(), canvas, draft, liveVersion, canvasPublisherOptions(r))
	require.NoError(t, err)

	require.NoError(t, publisher.Publish(context.Background()))

	_, err = models.FindCanvasNode(database.Conn(), canvas.ID, "intake")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	retired, err := models.FindUnscopedCanvasNode(database.Conn(), canvas.ID, "intake")
	require.NoError(t, err)
	require.Equal(t, "9", retired.Metadata.Data()["monitorId"])

	nodes, err := models.ListRetiredTriggerNodes(database.Conn(), "datadog.onErrorTrackingAlert", "monitorId")
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(nodes, func(node models.CanvasNode) bool {
		return node.WorkflowID == canvas.ID && node.NodeID == "intake"
	}))
}

func datadogIntakeNode(nodeID string) models.CanvasNode {
	return models.CanvasNode{
		NodeID: nodeID,
		Name:   "Datadog",
		Type:   models.NodeTypeTrigger,
		Ref: datatypes.NewJSONType(models.NodeRef{
			Trigger: &models.TriggerRef{Name: "datadog.onErrorTrackingAlert"},
		}),
		Configuration: datatypes.NewJSONType(map[string]any{"service": "checkout"}),
		Metadata:      datatypes.NewJSONType(map[string]any{"monitorId": "9", "monitorService": "checkout"}),
		Position:      datatypes.NewJSONType(models.Position{X: 10, Y: 20}),
	}
}

func Test__mergeNodeMetadata(t *testing.T) {
	t.Run("keeps draft keys after setup writes project metadata", func(t *testing.T) {
		merged := mergeNodeMetadata(
			map[string]any{"jiraMoveOnComplete": true, "jiraCompletionColumn": "QA"},
			map[string]any{"project": map[string]any{"key": "ENG"}},
		)
		require.Equal(t, true, merged["jiraMoveOnComplete"])
		require.Equal(t, "QA", merged["jiraCompletionColumn"])
		project, ok := merged["project"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "ENG", project["key"])
	})

	t.Run("keeps existing runtime keys when the draft omits them", func(t *testing.T) {
		merged := mergeNodeMetadata(
			map[string]any{"project": map[string]any{"key": "ENG"}, "keepMe": "yes"},
			map[string]any{"jiraMoveOnComplete": true, "jiraCompletionColumn": "QA"},
		)
		require.Equal(t, true, merged["jiraMoveOnComplete"])
		require.Equal(t, "QA", merged["jiraCompletionColumn"])
		require.Equal(t, "yes", merged["keepMe"])
		project, ok := merged["project"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "ENG", project["key"])
	})
}

func findCanvasNode(t *testing.T, nodes []models.CanvasNode, nodeID string) models.CanvasNode {
	t.Helper()

	index := slices.IndexFunc(nodes, func(node models.CanvasNode) bool {
		return node.NodeID == nodeID
	})

	require.True(t, index != -1, "expected node %s", nodeID)
	return nodes[index]
}

func findVersionNode(t *testing.T, nodes []models.Node, nodeID string) models.Node {
	t.Helper()

	index := slices.IndexFunc(nodes, func(node models.Node) bool {
		return node.ID == nodeID
	})

	require.True(t, index != -1, "expected node %s", nodeID)
	return nodes[index]
}
