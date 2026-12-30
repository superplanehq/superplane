package canvases

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
)

func TestCommitCanvasStagingRejectsPersistedKeepMarkerBeforeSetup(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)
	db := database.DB(ctx)
	const component = "guarded-setup"
	setupCalled := false
	r.Registry.Actions[component] = impl.NewDummyAction(impl.DummyActionOptions{Name: component, SetupFunc: func(core.SetupContext) error {
		setupCalled = true
		return nil
	}})
	version.Nodes = append(version.Nodes, models.Node{
		ID: "blocked", Name: "Blocked", Type: models.NodeTypeComponent,
		Ref:           models.NodeRef{Component: &models.ComponentRef{Name: component}},
		Configuration: map[string]any{"password": map[string]any{configuration.KeepMarkerKey: "field:dummy-payload"}},
	})
	content, err := yaml.VersionToCanvasYAML(canvas.Name, canvas.Description, version)
	require.NoError(t, err)
	_, err = models.UpsertStagedFile(db, canvas.ID, r.User, version.ID, canvas.OrganizationID, CanvasYAMLRepositoryPath, content)
	require.NoError(t, err)

	_, err = CommitCanvasStaging(ctx, db, r.Encryptor, r.Registry, canvas, "Blocked", "https://example.test", r.AuthService)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	assert.ErrorContains(t, err, `node "blocked": unresolved saved value at configuration.password`)
	assert.NotContains(t, err.Error(), "dummy-payload")
	assert.False(t, setupCalled)
	current, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	assert.Equal(t, version.ID, current.ID)
}

func Test__CommitCanvasStaging__AppliesStagedCanvas(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)

	baseline, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)
	staged := baseline + "\n# staged edit\n"

	_, err = PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(staged)},
	})
	require.NoError(t, err)

	resp, err := CommitCanvasStaging(ctx, database.DB(t.Context()), r.Encryptor, r.Registry, canvas, "Update canvas", "", r.AuthService)
	require.NoError(t, err)
	assert.False(t, resp.GetStagingSummary().GetHasStaging())
	require.NotNil(t, resp.GetVersion().GetMetadata())
	require.NotNil(t, resp.GetVersion().GetSpec())

	committedVersion, err := models.FindLiveCanvasVersion(canvas.ID)
	require.NoError(t, err)
	assert.Equal(t, committedVersion.ID.String(), resp.GetVersion().GetMetadata().GetId())
	assert.Len(t, resp.GetVersion().GetSpec().GetNodes(), len(committedVersion.Nodes))
	assert.Len(t, resp.GetVersion().GetSpec().GetEdges(), len(committedVersion.Edges))

	updatedCanvas, err := models.FindCanvas(r.Organization.ID, canvas.ID)
	require.NoError(t, err)
	assert.Equal(t, canvas.Name, updatedCanvas.Name)
	assert.NotEqual(t, version.ID, updatedCanvas.LiveVersionID)

	hasStaging, err := models.HasStagedFilesForUser(database.DB(ctx), canvas.ID, r.User)
	require.NoError(t, err)
	assert.False(t, hasStaging)
}

func TestCommitCanvasStagingPreservesCursorNodeAfterProviderChange(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	subscription := true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{
			NodeID: "agent", Name: "Grok Build", Type: models.NodeTypeComponent,
			Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: models.CursorRunnerComponent}}),
			Configuration: datatypes.NewJSONType(map[string]any{
				"machineType": "e1-large-amd64",
				"credentials": map[string]any{"source": models.UsageFundingSourceSubscription},
				"model":       "claude-opus-4.6",
				"steps":       []any{map[string]any{"type": "prompt", "name": "Read", "prompt": "Read the input."}},
			}),
		},
		{
			NodeID: "other", Name: "Original step", Type: models.NodeTypeComponent,
			Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "noop"}}),
		},
	}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	baseline, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)
	staged := strings.Replace(baseline, "Original step", "Renamed step", 1)
	_, err = PutCanvasStaging(ctx, db, canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(staged)},
	})
	require.NoError(t, err)

	_, err = CommitCanvasStaging(ctx, db, r.Encryptor, r.Registry, canvas, "Rename step", "https://example.test", r.AuthService)
	require.NoError(t, err)
	other, err := models.FindCanvasNode(db, canvas.ID, "other")
	require.NoError(t, err)
	require.Equal(t, "Renamed step", other.Name)
	agent, err := models.FindCanvasNode(db, canvas.ID, "agent")
	require.NoError(t, err)
	require.Equal(t, models.CanvasNodeStateReady, agent.State)
}

func TestCommitCanvasStagingRejectsPublishedAutomationSource(t *testing.T) {
	resources, ctx, canvas, version := setupLiveCanvasStaging(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, canvas.OrganizationID, "Automation", "", "AUTO")
	require.NoError(t, err)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	require.NoError(t, (&models.AutomationSource{
		ID: canvas.ID, OrganizationID: canvas.OrganizationID, FactoryID: factory.ID,
		Name: canvas.Name, Source: "saved source", Revision: 1, ArtifactID: canvas.ID.String(), ArtifactRevision: version.ID.String(),
	}).Save(db))

	baseline, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)
	_, err = PutCanvasStaging(ctx, db, canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(baseline + "\n# raw edit\n")},
	})
	require.NoError(t, err)

	_, err = CommitCanvasStaging(ctx, db, resources.Encryptor, resources.Registry, canvas, "Raw edit", "", resources.AuthService)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	current, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Equal(t, version.ID, current.ID)
}

func Test__CommitCanvasStaging__IgnoresRenamedCanvasInYAML(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)

	baseline, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)

	renamed := strings.Replace(baseline, "name: "+canvas.Name, "name: "+canvas.Name+"-staged", 1)
	require.NotEqual(t, baseline, renamed)

	_, err = PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(renamed)},
	})
	require.NoError(t, err)

	_, err = CommitCanvasStaging(ctx, database.DB(t.Context()), r.Encryptor, r.Registry, canvas, "Rename attempt", "", r.AuthService)
	require.NoError(t, err)

	updatedCanvas, err := models.FindCanvas(r.Organization.ID, canvas.ID)
	require.NoError(t, err)
	assert.Equal(t, canvas.Name, updatedCanvas.Name)
}

func Test__CommitCanvasStaging__RejectsInvalidConsoleYAML(t *testing.T) {
	r, ctx, canvas, _ := setupLiveCanvasStaging(t)

	_, err := PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: ConsoleYAMLRepositoryPath, Content: []byte("just a scalar, not an object")},
	})
	require.NoError(t, err)

	_, err = CommitCanvasStaging(ctx, database.DB(t.Context()), r.Encryptor, r.Registry, canvas, "Bad console", "", r.AuthService)
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.InvalidArgument, code)
	assert.Contains(t, msg, "invalid console yaml")
}

func Test__CommitCanvasStaging__RequiresStagedChanges(t *testing.T) {
	r, ctx, canvas, _ := setupLiveCanvasStaging(t)

	_, err := CommitCanvasStaging(ctx, database.DB(t.Context()), r.Encryptor, r.Registry, canvas, "Nothing to commit", "", r.AuthService)
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.FailedPrecondition, code)
	assert.Contains(t, msg, "no staged changes")
}

func Test__CommitCanvasStaging__IgnoresLeftoverNonSpecFiles(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)

	baseline, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)
	staged := baseline + "\n# staged edit\n"

	_, err = PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(staged)},
	})
	require.NoError(t, err)

	_, err = models.UpsertStagedFile(
		database.DB(t.Context()),
		canvas.ID,
		r.User,
		version.ID,
		canvas.OrganizationID,
		"README.md",
		"leftover readme",
	)
	require.NoError(t, err)

	resp, err := CommitCanvasStaging(ctx, database.DB(t.Context()), r.Encryptor, r.Registry, canvas, "Update canvas", "", r.AuthService)
	require.NoError(t, err)
	assert.False(t, resp.GetStagingSummary().GetHasStaging())

	committedVersion, err := models.FindLiveCanvasVersion(canvas.ID)
	require.NoError(t, err)
	assert.NotEqual(t, version.ID, committedVersion.ID)

	hasStaging, err := models.HasStagedFilesForUser(database.DB(ctx), canvas.ID, r.User)
	require.NoError(t, err)
	assert.False(t, hasStaging)
}

func Test__CommitCanvasStaging__RejectsNonSpecOnlyStaging(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)

	_, err := models.UpsertStagedFile(
		database.DB(t.Context()),
		canvas.ID,
		r.User,
		version.ID,
		canvas.OrganizationID,
		"README.md",
		"leftover readme",
	)
	require.NoError(t, err)

	_, err = CommitCanvasStaging(ctx, database.DB(t.Context()), r.Encryptor, r.Registry, canvas, "Add readme", "", r.AuthService)
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.FailedPrecondition, code)
	assert.Contains(t, msg, "no staged changes")
}

func Test__CommitCanvasStaging__RejectsStaleStaging(t *testing.T) {
	r := support.Setup(t)
	ownerCtx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())

	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	liveVersion, err := models.FindLiveCanvasVersion(canvas.ID)
	require.NoError(t, err)

	baseline, err := ReadRepositorySpecFile(ownerCtx, canvas, liveVersion, CanvasYAMLRepositoryPath)
	require.NoError(t, err)

	_, err = PutCanvasStaging(ownerCtx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(baseline + "\n# owner staged\n")},
	})
	require.NoError(t, err)

	otherUser := support.CreateUser(t, r, r.Organization.ID)
	otherCtx := authentication.SetUserIdInMetadata(context.Background(), otherUser.ID.String())

	_, err = PutCanvasStaging(otherCtx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(baseline + "\n# other commit\n")},
	})
	require.NoError(t, err)

	_, err = CommitCanvasStaging(otherCtx, database.DB(t.Context()), r.Encryptor, r.Registry, canvas, "Promote live", "", r.AuthService)
	require.NoError(t, err)

	_, err = CommitCanvasStaging(ownerCtx, database.DB(t.Context()), r.Encryptor, r.Registry, canvas, "Stale commit", "", r.AuthService)
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.FailedPrecondition, code)
	assert.Contains(t, msg, "stale staging")
}
