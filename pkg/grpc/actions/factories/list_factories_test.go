package factories

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__ListFactories_IncludesLines(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)

	withLine, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	line, err := withLine.CreateLine(db, "plan-and-implement", nil)
	require.NoError(t, err)

	empty, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	resp, err := ListFactories(ctx, r.Organization.ID.String())
	require.NoError(t, err)
	require.Equal(t, r.Organization.ID.String(), resp.GetOrganizationId())
	require.Equal(t, r.Organization.Slug, resp.GetOrganizationSlug())

	listedWithLine := listedFactoryByID(resp.Factories, withLine.ID.String())
	require.NotNil(t, listedWithLine)
	require.Len(t, listedWithLine.Lines, 1)
	assert.Equal(t, line.ID.String(), listedWithLine.Lines[0].Id)
	assert.Equal(t, "plan-and-implement", listedWithLine.Lines[0].Name)
	assert.Nil(t, listedWithLine.Lines[0].Metrics)

	listedEmpty := listedFactoryByID(resp.Factories, empty.ID.String())
	require.NotNil(t, listedEmpty)
	assert.Empty(t, listedEmpty.Lines)
}

func listedFactoryByID(factories []*pb.Factory, id string) *pb.Factory {
	for _, factory := range factories {
		if factory.GetId() == id {
			return factory
		}
	}
	return nil
}

func TestListFactoriesIncludesConfirmedRepositoryHosts(t *testing.T) {
	r := support.Setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	db := database.DB(ctx)
	org := r.Organization.ID
	want := map[string]string{}
	var referencedConnections int64
	for _, test := range []struct{ provider, host, expected string }{
		{"github", "acme.ghe.com", "acme.ghe.com"},
		{"github", "", "github.com"},
		{"bitbucket", "", "bitbucket.org"},
		{"github", "https://invalid.example/a/path", ""},
		{"", "", ""},
	} {
		workspace, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		repository, integrationID := "acme/project", ""
		if test.provider != "" {
			integration, err := models.CreateIntegration(uuid.New(), org, test.provider, support.RandomName("vcs"), map[string]any{"host": test.host})
			require.NoError(t, err)
			integrationID = strings.ToUpper(integration.ID.String())
			referencedConnections++
		}
		require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			AppRepository: &repository, VCSProvider: &test.provider, VCSIntegrationID: &integrationID,
		}))
		want[workspace.ID.String()] = test.expected
	}
	_, err := models.CreateIntegration(uuid.New(), org, "github", support.RandomName("unrelated"), nil)
	require.NoError(t, err)
	var connectionQueries, connectionRows int64
	const queryCallback = "test:workspace_repository_connections"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(queryCallback, func(tx *gorm.DB) {
		if tx.Statement.Context == ctx && tx.Statement.Table == "app_installations" {
			connectionQueries++
			connectionRows += tx.RowsAffected
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(queryCallback) })

	response, err := ListFactories(ctx, org.String())
	require.NoError(t, err)
	require.EqualValues(t, 1, connectionQueries)
	require.Equal(t, referencedConnections, connectionRows)
	for id, expected := range want {
		workspace := listedFactoryByID(response.GetFactories(), id)
		require.NotNil(t, workspace)
		assert.Equal(t, expected, workspace.GetOnboarding().GetRepositoryHost())
	}
}

func TestListFactoriesBatchesConfigurationAttemptSummaries(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	source, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)

	const callback = "test:configuration_attempt_summary_queries"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		counts, ok := tx.Statement.Context.Value(configurationQueryCountKey{}).(configurationQueryCounters)
		if ok && tx.Statement.Table == "factory_configuration_sync_attempts" {
			counts["attempts"].Add(1)
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })

	expected := map[string]*models.FactoryConfigurationSyncClaim{}
	diagnostics := datatypes.JSON(`[{"path":"old.yml","line":9,"message":"Invalid YAML"}]`)
	now := time.Now()
	for i := range 2 {
		if i > 0 {
			other, err := models.CreateFactory(db, f.r.Organization.ID, "Another synced workspace", "", "OTHER")
			require.NoError(t, err)
			line, err := other.CreateLine(db, "Delivery", nil)
			require.NoError(t, err)
			source = &models.FactoryConfigurationSource{
				OrganizationID: other.OrganizationID, FactoryID: other.ID, LineID: line.ID,
				IntegrationID: source.IntegrationID, InstallationID: source.InstallationID,
				RepositoryID: source.RepositoryID, Repository: source.Repository,
				Branch: source.Branch, ManifestPath: source.ManifestPath,
			}
			require.NoError(t, source.SaveConfiguration(db, now))
		}
		claim, err := models.ClaimFactoryConfigurationSync(db, now, time.Minute)
		require.NoError(t, err)
		require.NotNil(t, claim)
		require.NoError(t, claim.Complete(db, fmt.Sprintf("applied-%d", i), datatypes.JSON(`[]`), datatypes.JSON(`[]`), now))
		require.NoError(t, source.Enqueue(db, models.FactoryConfigurationSyncTriggerManual, nil, now))
		failed, err := models.ClaimFactoryConfigurationSync(db, now, time.Minute)
		require.NoError(t, err)
		require.NotNil(t, failed)
		require.NoError(t, failed.Fail(db, "invalid-commit", diagnostics, nil, now))
		require.NoError(t, source.Enqueue(db, models.FactoryConfigurationSyncTriggerManual, nil, now))
		retry, err := models.ClaimFactoryConfigurationSync(db, now, time.Minute)
		require.NoError(t, err)
		require.NotNil(t, retry)
		expected[source.FactoryID.String()] = retry

		counts := countConfigurationQueries(f.ctx, func(ctx context.Context) {
			listed, err := ListFactories(ctx, f.r.Organization.ID.String())
			require.NoError(t, err)
			for id, latest := range expected {
				state := listedFactoryByID(listed.Factories, id).ConfigurationSource
				require.Equal(t, latest.Attempt.ID.String(), state.LatestAttemptId)
				require.WithinDuration(t, latest.Attempt.StartedAt, state.LastAttemptAt.AsTime(), time.Microsecond)
				require.Empty(t, state.AttemptedCommit)
				require.NotEmpty(t, state.SuccessfulCommit)
				require.NotNil(t, state.SuccessfulAt)
				require.Equal(t, ".superplane/main.yml", state.SuccessfulSource.ManifestPath)
				require.Len(t, state.Diagnostics, 1)
				require.Equal(t, "old.yml", state.Diagnostics[0].Path)
			}
		})
		require.Equal(t, 1, counts["attempts"], "attempt reads must stay bounded as synced workspaces grow")
	}

	described, err := DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String()})
	require.NoError(t, err)
	require.Equal(t, expected[f.factory.ID.String()].Attempt.ID.String(), described.Source.LatestAttempt.Id)
	require.Equal(t, "applied-0", described.Source.SuccessfulCommit)
	require.Len(t, described.Source.Diagnostics, 1)
	require.Equal(t, "old.yml", described.Source.Diagnostics[0].Path)
}
