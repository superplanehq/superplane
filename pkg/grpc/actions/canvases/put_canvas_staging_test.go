package canvases

import (
	"context"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases/changesets"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	_ "github.com/superplanehq/superplane/pkg/integrations/grafana"
	_ "github.com/superplanehq/superplane/pkg/integrations/render"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/services/files"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
)

func TestCanvasWriteBoundariesRejectLiteralGrafanaCredentials(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)
	db := database.DB(ctx)
	const literal = "dummy-grafana-literal"
	nodes := []models.Node{{
		ID: "check", Name: "Check", Type: models.NodeTypeComponent,
		Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "grafana.createHttpSyntheticCheck"}},
		Configuration: map[string]any{"request": `{"basicAuth":{"username":"demo","password":"` + literal + `"}}`},
	}}
	versionsBefore, err := models.ListCanvasVersionsInTransaction(db, canvas.ID)
	require.NoError(t, err)
	_, err = CreateCanvas(ctx, r.Registry, r.Encryptor, r.AuthService, "", r.Organization.ID, "New Grafana canvas", "", nil, nodes, nil)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	assert.ErrorContains(t, err, "configuration.request.basicAuth.password")
	assert.NotContains(t, err.Error(), literal)
	invalidDraft := &yaml.Canvas{Spec: &yaml.CanvasSpec{Nodes: []yaml.Node{{
		ID: "check", Component: "grafana.createHttpSyntheticCheck", Configuration: nodes[0].Configuration,
	}}}}
	content, err := invalidDraft.ToYAML()
	require.NoError(t, err)
	_, err = StageCanvasFiles(ctx, db, canvas, []*pb.CanvasRepositoryFileOperation{{Path: CanvasYAMLRepositoryPath, Content: []byte(content)}}, StagingOptions{Registry: r.Registry})
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	assert.ErrorContains(t, err, "configuration.request.basicAuth.password")
	assert.NotContains(t, err.Error(), literal)

	nodes[0].Configuration = map[string]any{"bearerToken": literal}
	err = PublishGeneratedCanvasNodesWithOwner(ctx, db, canvas, nil, "Update generated canvas", nodes, nil,
		changesets.CanvasPublisherOptions{Registry: r.Registry, OrgID: r.Organization.ID, Encryptor: r.Encryptor, AuthService: r.AuthService})
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	assert.ErrorContains(t, err, "configuration.bearerToken")
	assert.NotContains(t, err.Error(), literal)
	current, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	assert.Equal(t, version.ID, current.ID)
	versionsAfter, err := models.ListCanvasVersionsInTransaction(db, canvas.ID)
	require.NoError(t, err)
	assert.Len(t, versionsAfter, len(versionsBefore))
}

func TestStagingKeepsTheLatestSavedValueAndRejectsMovedMarkers(t *testing.T) {
	r, ctx, _, _ := setupLiveCanvasStaging(t)
	db := database.DB(ctx)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "render", "Render", nil)
	require.NoError(t, err)
	integrationID := integration.ID.String()
	version.Nodes = append(version.Nodes, models.Node{
		ID: "env", Name: "Environment", Type: models.NodeTypeComponent,
		Ref: models.NodeRef{Component: &models.ComponentRef{Name: "render.updateEnvVar"}}, IntegrationID: &integrationID,
		Configuration: map[string]any{"service": "test-service", "key": "DEMO", "valueStrategy": "set", "value": "first-dummy-value"},
	})
	stage := func(draft *yaml.Canvas, revision string) error {
		t.Helper()
		content, err := draft.ToYAML()
		require.NoError(t, err)
		_, err = StageCanvasFiles(ctx, db, canvas, []*pb.CanvasRepositoryFileOperation{{Path: CanvasYAMLRepositoryPath, Content: []byte(content)}}, StagingOptions{Registry: r.Registry, ExpectedRevision: revision})
		return err
	}
	readDraft := func() (*yaml.Canvas, string) {
		t.Helper()
		reader, revision, err := files.NewAppFileReader(db, canvas, r.User, r.Registry).ReadCanvasDraft(ctx)
		require.NoError(t, err)
		defer reader.Close()
		raw, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "dummy-value")
		draft, err := yaml.CanvasFromYAML(raw)
		require.NoError(t, err)
		return draft, revision
	}
	content, err := yaml.VersionToCanvasYAML(canvas.Name, canvas.Description, version)
	require.NoError(t, err)
	// Seed a draft written before the credential write guard.
	_, err = models.UpsertStagedFile(db, canvas.ID, r.User, version.ID, canvas.OrganizationID, CanvasYAMLRepositoryPath, content)
	require.NoError(t, err)
	initial, err := yaml.CanvasFromYAML([]byte(content))
	require.NoError(t, err)
	protected, oldRevision := readDraft()
	initial.Spec.Nodes[0].Configuration["value"] = "second-dummy-value"
	err = stage(initial, oldRevision)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	assert.Contains(t, err.Error(), "Select an organization secret.")
	assert.NotContains(t, err.Error(), "second-dummy-value")
	rows, err := models.ListStagedFilesForUser(db, canvas.ID, r.User)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, content, rows[0].Content)
	initial.Spec.Nodes[0].Configuration["value"] = protected.Spec.Nodes[0].Configuration["value"]
	initial.Spec.Nodes[0].Position.X++
	require.NoError(t, stage(initial, oldRevision))
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(stage(protected, oldRevision)))

	draft, revision := readDraft()
	draft.Spec.Nodes[0].ID = "different-node"
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(stage(draft, revision)))
	draft.Spec.Nodes[0].ID = "env"
	draft.Spec.Nodes[0].Name = "Renamed environment"
	require.NoError(t, stage(draft, revision))
	response, err := CommitCanvasStaging(ctx, db, r.Encryptor, r.Registry, canvas, "Keep saved credential", "https://example.test", r.AuthService)
	require.NoError(t, err)
	assert.NotContains(t, response.String(), "first-dummy-value")
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.Len(t, live.Nodes, 1)
	assert.Equal(t, "Renamed environment", live.Nodes[0].Name)
	assert.Equal(t, "first-dummy-value", live.Nodes[0].Configuration["value"])

	draft, revision = readDraft()
	copy, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	delete(draft.Spec.Nodes[0].Configuration, "value")
	copyContent, err := draft.ToYAML()
	require.NoError(t, err)
	_, err = StageCanvasFiles(ctx, db, copy, []*pb.CanvasRepositoryFileOperation{{Path: CanvasYAMLRepositoryPath, Content: []byte(copyContent)}}, StagingOptions{Registry: r.Registry})
	require.NoError(t, err)
	_, err = CommitCanvasStaging(ctx, db, r.Encryptor, r.Registry, copy, "Copy without credential", "https://example.test", r.AuthService)
	require.NoError(t, err)
	copied, err := models.FindCanvasNode(db, copy.ID, "env")
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeStateError, copied.State)
	assert.Equal(t, "DEMO", copied.Configuration.Data()["key"])

	draft.Spec.Nodes[0].Configuration["value"] = nil
	require.NoError(t, stage(draft, revision))
	_, err = CommitCanvasStaging(ctx, db, r.Encryptor, r.Registry, canvas, "Clear required value", "https://example.test", r.AuthService)
	require.NoError(t, err)
	node, err := models.FindCanvasNode(db, canvas.ID, "env")
	require.NoError(t, err)
	assert.Nil(t, node.Configuration.Data()["value"])
	assert.Equal(t, models.CanvasNodeStateError, node.State)
}

func TestStagingRevertedCanvasCannotBeCommitted(t *testing.T) {
	r, ctx, _, _ := setupLiveCanvasStaging(t)
	db := database.DB(ctx)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	stage := func(version *models.CanvasVersion) *pb.StagingSummary {
		content, err := yaml.VersionToCanvasYAML(canvas.Name, canvas.Description, version)
		require.NoError(t, err)
		summary, err := StageCanvasFiles(ctx, db, canvas, []*pb.CanvasRepositoryFileOperation{{Path: CanvasYAMLRepositoryPath, Content: []byte(content)}}, StagingOptions{Registry: r.Registry})
		require.NoError(t, err)
		return summary
	}
	original := live.Nodes[0].Position
	live.Nodes[0].Position.X += 100
	require.True(t, stage(live).GetHasStaging())
	live.Nodes[0].Position = original
	assert.False(t, stage(live).GetHasStaging())
	_, err = CommitCanvasStaging(ctx, db, r.Encryptor, r.Registry, canvas, "Reverted edit", "", r.AuthService)
	assert.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
}

func Test__PutCanvasStaging__StagesCanvasYAML(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)
	defer r.Close()

	baseline, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)

	staged := baseline + "\n# staged edit\n"
	state, err := PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(staged)},
	})
	require.NoError(t, err)
	assert.True(t, state.GetHasStaging())
	assert.Equal(t, []string{CanvasYAMLRepositoryPath}, state.GetStagedPaths())
	assert.Equal(t, version.ID.String(), state.GetBaseVersionId())

	effective, err := ReadRepositorySpecFileStaged(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)
	assert.Equal(t, staged, effective)

	committed, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)
	assert.Equal(t, baseline, committed)
	assert.NotContains(t, committed, "# staged edit")
}

func Test__PutCanvasStaging__RejectsNonSpecFile(t *testing.T) {
	r, ctx, canvas, _ := setupLiveCanvasStaging(t)
	defer r.Close()

	_, err := PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: "README.md", Content: []byte("staged readme")},
	})
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.InvalidArgument, code)
	assert.Contains(t, msg, "only canvas.yaml and console.yaml")
}

func Test__PutCanvasStaging__RejectsSpecFileDelete(t *testing.T) {
	r, ctx, canvas, _ := setupLiveCanvasStaging(t)
	defer r.Close()

	_, err := PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Delete: true},
	})
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.InvalidArgument, code)
	assert.Contains(t, msg, "cannot be deleted")
}

func Test__PutCanvasStaging__RejectsMixedBatchWithoutWriting(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)
	defer r.Close()

	baseline, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)

	_, err = PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(baseline + "\n# staged edit\n")},
		{Path: "README.md", Content: []byte("staged readme")},
	})
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.InvalidArgument, code)
	assert.Contains(t, msg, "only canvas.yaml and console.yaml")

	hasStaging, err := models.HasStagedFilesForUser(database.DB(ctx), canvas.ID, r.User)
	require.NoError(t, err)
	assert.False(t, hasStaging)

	effective, err := ReadRepositorySpecFileStaged(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)
	assert.Equal(t, baseline, effective)
}

func Test__PutCanvasStagingReplacingStale__ReplacesStaleDraft(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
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

	replacement := baseline + "\n# agent edit\n"
	_, err = PutCanvasStagingReplacingStale(ownerCtx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(replacement)},
	})
	require.NoError(t, err)

	liveVersion, err = models.FindLiveCanvasVersion(canvas.ID)
	require.NoError(t, err)
	rows, err := models.ListStagedFilesForUser(database.DB(t.Context()), canvas.ID, r.User)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, liveVersion.ID, rows[0].BaseVersionID)
	assert.Equal(t, replacement, rows[0].Content)
}

func Test__PutCanvasStagingReplacingStale__KeepsCurrentDraft(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)
	defer r.Close()

	baseline, err := ReadRepositorySpecFile(ctx, canvas, version, CanvasYAMLRepositoryPath)
	require.NoError(t, err)
	current := baseline + "\n# current draft\n"
	_, err = PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(current)},
	})
	require.NoError(t, err)

	_, err = PutCanvasStagingReplacingStale(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(baseline + "\n# agent edit\n")},
	})
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.FailedPrecondition, code)
	assert.Equal(t, CurrentStagingCannotBeDiscardedMessage, msg)

	rows, err := models.ListStagedFilesForUser(database.DB(t.Context()), canvas.ID, r.User)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, current, rows[0].Content)
}

func Test__StageCanvasFiles__UpdatesWhenRevisionMatches(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)
	defer r.Close()

	current, err := yaml.VersionToCanvasYAML(canvas.Name, "Current draft description", version)
	require.NoError(t, err)
	_, err = PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(current)},
	})
	require.NoError(t, err)

	updated, err := yaml.VersionToCanvasYAML(canvas.Name, "Updated draft description", version)
	require.NoError(t, err)
	rows, err := models.ListStagedFilesForUser(database.DB(t.Context()), canvas.ID, r.User)
	require.NoError(t, err)
	_, err = StageCanvasFiles(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(updated)},
	}, StagingOptions{ExpectedRevision: models.CanvasDraftRevision(version.ID, rows)})
	require.NoError(t, err)

	rows, err = models.ListStagedFilesForUser(database.DB(t.Context()), canvas.ID, r.User)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, updated, rows[0].Content)
}

func Test__StageCanvasFiles__RejectsStaleRevision(t *testing.T) {
	r, ctx, canvas, version := setupLiveCanvasStaging(t)
	defer r.Close()

	current, err := yaml.VersionToCanvasYAML(canvas.Name, "Current draft description", version)
	require.NoError(t, err)
	_, err = PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(current)},
	})
	require.NoError(t, err)

	updated, err := yaml.VersionToCanvasYAML(canvas.Name, "Updated draft description", version)
	require.NoError(t, err)
	_, err = StageCanvasFiles(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(updated)},
	}, StagingOptions{ExpectedRevision: models.CanvasDraftRevision(version.ID, nil)})
	code, msg, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.FailedPrecondition, code)
	assert.Equal(t, StagedCanvasChangedMessage, msg)

	rows, err := models.ListStagedFilesForUser(database.DB(t.Context()), canvas.ID, r.User)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, current, rows[0].Content)

	_, err = PutCanvasStaging(ctx, database.DB(t.Context()), canvas, []*pb.CanvasRepositoryFileOperation{
		{Path: CanvasYAMLRepositoryPath, Content: []byte(updated)},
	})
	require.NoError(t, err)

	rows, err = models.ListStagedFilesForUser(database.DB(t.Context()), canvas.ID, r.User)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, updated, rows[0].Content)
}
