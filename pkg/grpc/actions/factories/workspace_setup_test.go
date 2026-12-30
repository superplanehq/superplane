package factories

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/integrations/customllm"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

const setupTestManifest = `apiVersion: v2
kind: Factory
name: Dependency review
stages:
  - id: backlog
    name: Backlog
    automations:
      - {id: backlog, name: Backlog, uses: '@superplane/task-analysis'}
      - {id: scan, name: Scan dependencies, uses: automations/scan.yml}
  - id: implement
    name: Implement
    run: implement
    automations:
      - {id: implement, name: Implement, uses: '@superplane/implement'}
  - id: verify
    name: Verify
    automations:
      - {id: feedback, name: Feedback, uses: '@superplane/pr-discussion'}
      - id: checks
        name: Checks
        uses: '@superplane/pr-checks'
        with:
          pr_feedback:
            check_names: [lint, build]
      - {id: confidence, name: Merge confidence, uses: '@superplane/merge-confidence'}
  - id: done
    name: Done
    automations:
      - {id: closure, name: PR closure, uses: '@superplane/pr-closure'}
`

const setupTestAutomation = `apiVersion: v2
kind: Automation
name: Scan dependencies
triggers:
  - uses: manual
    run_context: [workspace]
steps:
  - name: Check dependencies
    bash: echo clean
`

func sourceIDs(sources []*pb.WorkspaceModelSource) []string {
	ids := make([]string, len(sources))
	for i, source := range sources {
		ids[i] = source.Id
	}
	return ids
}

type workspaceProviderQueryCountKey struct{}

func TestListWorkspaceModelSourcesBatchesReadyProviderKeys(t *testing.T) {
	r := support.Setup(t)
	org := r.Organization.ID
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	support.SetHostedDefaultModel(t, "")
	createReadyOnboardingIntegration(t, org, "claude")
	createReadyOnboardingIntegration(t, org, "openai")
	oldestOpenAI := createReadyOnboardingIntegration(t, org, "openai")
	createReadyOnboardingIntegration(t, org, "openrouter")
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, org, models.UsageProviderOpenRouter, []string{})
	require.NoError(t, err)
	integration := &models.Integration{}
	require.NoError(t, db.Model(integration).Where("id = ?", oldestOpenAI).Update("created_at", time.Now().Add(-time.Minute)).Error)

	stubProviderModels(r.Registry, "claude", []string{"claude-sonnet-4-6"})
	var catalogKeys []string
	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(_ string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
			catalogKeys = append(catalogKeys, ctx.Integration.ID().String())
			return []core.IntegrationResource{{Type: "model", ID: "gpt-5"}}, nil
		},
	})

	var reads atomic.Int32
	const callback = "test:workspace_provider_key_reads"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Context.Value(workspaceProviderQueryCountKey{}) == true && tx.Statement.Table == integration.TableName() {
			reads.Add(1)
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })

	sources, err := ListWorkspaceModelSources(context.WithValue(ctx, workspaceProviderQueryCountKey{}, true), onboardingDeps(r), org.String())
	require.NoError(t, err)
	require.EqualValues(t, 1, reads.Load(), "integration reads")
	require.Equal(t, []string{modelSourceAnthropic, modelSourceOpenAI}, sourceIDs(sources.GetReady()))
	require.NotContains(t, sourceIDs(sources.GetConnectable()), modelSourceOpenRouter)
	require.Empty(t, sources.GetUnavailable())
	require.Equal(t, []string{oldestOpenAI}, catalogKeys)
}

func TestPreviewWorkspaceSetupCancelsTheProviderRequest(t *testing.T) {
	r := support.Setup(t)
	ctx, cancel := context.WithCancel(onboardingContext(r))
	defer cancel()
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	template := seedWorkspaceSetupCatalog(t, r)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureOrganizationBYOK))
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureOrganizationBYOKCustomProvider))
	r.Registry.Integrations[customllm.IntegrationName] = &customllm.CustomLLM{}

	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/models" {
			http.NotFound(w, req)
			return
		}
		close(started)
		select {
		case <-req.Context().Done():
			close(canceled)
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	id := uuid.New()
	key, err := r.Encryptor.Encrypt(t.Context(), []byte("test-key"), []byte(id.String()))
	require.NoError(t, err)
	integration := models.NewIntegration(id, org, customllm.IntegrationName, "Custom provider", map[string]any{
		"apiKey": base64.StdEncoding.EncodeToString(key), "baseURL": server.URL, "apiType": customllm.APITypeOpenAICompatible,
	})
	integration.State = models.IntegrationStateReady
	require.NoError(t, db.Create(integration).Error)
	result := make(chan error, 1)
	go func() {
		_, err := PreviewWorkspaceSetup(ctx, testIntakeDependencies(r), org.String(), &pb.WorkspaceSetupRequest{
			Template: template.Handle, Repository: "config/workspaces", ModelSource: modelSourceCustom,
		})
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("preview finished before making the provider request: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("preview did not make the provider request")
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("provider request did not receive cancellation")
	}
	require.ErrorIs(t, <-result, context.Canceled)
}

func TestWorkspaceSetupFollowsModelAccessAtConfirmation(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	template := seedWorkspaceSetupCatalog(t, r)
	upsertHostedOnboardingProvider(t, db)
	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces", ModelSource: "openai"}
	check := func() *pb.WorkspaceModelSources {
		t.Helper()
		result, err := CheckWorkspaceSetup(ctx, db, deps, org.String(), request.Repository, "")
		require.NoError(t, err)
		require.NotNil(t, result.ModelSources)
		return result.ModelSources
	}

	hosted := check()
	require.False(t, hosted.ShowConnectAgent)
	require.False(t, hosted.BrowserSetupRequired)
	require.Equal(t, []string{"hosted"}, sourceIDs(hosted.Ready))
	require.Empty(t, hosted.Connectable)
	web, err := ListWorkspaceModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, hosted, web)
	key := createReadyOnboardingIntegration(t, org, "openai")
	_, err = PreviewWorkspaceSetup(ctx, deps, org.String(), request)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))

	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureOrganizationBYOK))
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	stubProviderModels(r.Registry, "openai", []string{"gpt-5"})
	choices := check()
	require.True(t, choices.ShowConnectAgent)
	require.Equal(t, "hosted", choices.DefaultSource)
	require.Equal(t, []string{"hosted", "openai"}, sourceIDs(choices.Ready))
	require.Equal(t, []string{"anthropic", "openrouter"}, sourceIDs(choices.Connectable))
	web, err = ListWorkspaceModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, choices, web)
	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(string, core.ListResourcesContext) ([]core.IntegrationResource, error) { return nil, nil },
	})
	empty := check()
	require.Equal(t, []string{"hosted"}, sourceIDs(empty.Ready))
	require.Equal(t, []string{"openai"}, sourceIDs(empty.Unavailable))
	_, err = PreviewWorkspaceSetup(ctx, deps, org.String(), request)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))

	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(string, core.ListResourcesContext) ([]core.IntegrationResource, error) {
			return nil, fmt.Errorf("provider temporarily unavailable")
		},
	})
	require.Equal(t, []string{"openai"}, sourceIDs(check().Unavailable))
	stubProviderModels(r.Registry, "openai", []string{"text-embedding-3-large"})
	require.Equal(t, []string{"openai"}, sourceIDs(check().Unavailable))
	stubProviderModels(r.Registry, "openai", []string{"gpt-5"})
	preview, err := PreviewWorkspaceSetup(ctx, deps, org.String(), request)
	require.NoError(t, err)
	require.Equal(t, request.ModelSource, preview.ModelSource)
	request.SourceSha, request.WorkspaceName = preview.SourceSha, preview.WorkspaceName

	// Rotate the key while creation discovers its catalog. Do not save a
	// catalog from the old key or fall back to the hosted source.
	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(string, core.ListResourcesContext) ([]core.IntegrationResource, error) {
			err := db.Model(&models.Integration{}).Where("id = ?", key).Update("configuration", `{"apiKey":"rotated"}`).Error
			return []core.IntegrationResource{{Type: "model", ID: "gpt-5"}}, err
		},
	})
	_, err = CreateWorkspaceSetup(ctx, deps, org.String(), request)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	saved, err := models.OrganizationBYOKModelAllowlistExists(db, org, models.UsageProviderOpenAI)
	require.NoError(t, err)
	require.False(t, saved)
	workspaces, err := models.ListFactories(db, org)
	require.NoError(t, err)
	require.Empty(t, workspaces)

	// An eligible provider key must remain available when the organization blocks every hosted provider.
	stubProviderModels(r.Registry, "openai", []string{"gpt-5"})
	for _, provider := range models.KnownHostedLLMProviders() {
		_, err := models.UpsertOrganizationHostedModelAllowlist(db, org, provider, []string{})
		require.NoError(t, err)
	}
	web, err = ListWorkspaceModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, []string{"openai"}, sourceIDs(web.Ready))
	require.Equal(t, []string{"anthropic", "openrouter"}, sourceIDs(web.Connectable))
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, org, models.UsageProviderOpenAI, []string{})
	require.NoError(t, err)
	require.Empty(t, check().Ready)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, org, models.UsageProviderOpenAI, []string{"gpt-5", "gpt-5-mini"})
	require.NoError(t, err)
	alternate := createReadyOnboardingIntegration(t, org, "openai")
	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(_ string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
			if ctx.Integration.ID().String() == key {
				return nil, fmt.Errorf("the first key is unavailable")
			}
			return []core.IntegrationResource{{Type: "model", ID: "gpt-5-mini"}, {Type: "model", ID: "gpt-4o"}}, nil
		},
	})
	require.Equal(t, []string{"openai"}, sourceIDs(check().Ready))
	result, err := CreateWorkspaceSetup(ctx, deps, org.String(), request)
	require.NoError(t, err)
	workspace, err := models.FindFactory(db, org, uuid.MustParse(result.FactoryId))
	require.NoError(t, err)
	require.Equal(t, alternate, workspace.OnboardingConfigValue().AgentIntegrationID)
	require.Equal(t, "gpt-5-mini", resolveIntakeAgent(db, workspace).model())
	policy, err := models.FindOrganizationBYOKModelAllowlist(db, org, models.UsageProviderOpenAI)
	require.NoError(t, err)
	require.EqualValues(t, []string{"gpt-5", "gpt-5-mini"}, []string(policy.AllowedModels))

}

func TestWorkspaceSetupUsesTheMembersSubscription(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	template := seedWorkspaceSetupCatalog(t, r)
	unsetOnboardingHostedDefault(t, db)
	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces"}
	check, err := CheckWorkspaceSetup(ctx, db, deps, org.String(), request.Repository, "")
	require.NoError(t, err)
	require.True(t, check.GetModelSources().GetBrowserSetupRequired())
	require.Empty(t, check.ModelSources.Ready)
	require.Equal(t, []string{"subscription", "claude-subscription", "anthropic", "openai", "openrouter"}, sourceIDs(check.ModelSources.Connectable))
	web, err := ListWorkspaceModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.ElementsMatch(t, append(sourceIDs(check.ModelSources.Connectable), "cursor-subscription"), sourceIDs(web.Connectable))
	_, err = CreateWorkspaceSetup(ctx, deps, org.String(), request)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))

	connection, err := models.CreateCodexConnection(db, org, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "subscription-model"}}, time.Now()))
	check, err = CheckWorkspaceSetup(ctx, db, deps, org.String(), request.Repository, "")
	require.NoError(t, err)
	require.False(t, check.ModelSources.BrowserSetupRequired)
	require.Equal(t, "subscription", check.ModelSources.DefaultSource)
	require.Equal(t, "Codex subscription", check.ModelSources.Ready[0].DisplayName)
	connectClaudeForTest(t, db, org, r.User)
	check, err = CheckWorkspaceSetup(ctx, db, deps, org.String(), request.Repository, "")
	require.NoError(t, err)
	require.Equal(t, []string{"subscription", "claude-subscription"}, sourceIDs(check.ModelSources.Ready))
	require.Empty(t, check.ModelSources.DefaultSource)
	t.Run("hosted default hides connected subscriptions", func(t *testing.T) {
		upsertHostedOnboardingProvider(t, db)
		web, err := ListWorkspaceModelSources(ctx, deps, org.String())
		require.NoError(t, err)
		require.Equal(t, []string{"hosted"}, sourceIDs(web.Ready))
		require.Empty(t, web.Connectable)
	})
	_, err = PreviewWorkspaceSetup(ctx, deps, org.String(), request)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	request.ModelSource = "claude-subscription"
	created, err := CreateWorkspaceSetup(ctx, deps, org.String(), request)
	require.NoError(t, err)
	factory, err := models.FindFactory(db, org, uuid.MustParse(created.FactoryId))
	require.NoError(t, err)
	require.Equal(t, models.SubscriptionProviderClaude, factory.SubscriptionProvider())
	require.Equal(t, r.User.String(), factory.OnboardingConfigValue().CodexDefaultOwnerID)
	require.Equal(t, models.FactoryOnboardingAgentHarnessClaudeCode, factory.OnboardingConfigValue().AgentHarness)
}

func TestWorkspaceSetupSelectsGrokBuildWithHostedDefault(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	template := seedWorkspaceSetupCatalog(t, r)
	upsertHostedOnboardingProvider(t, db)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces"}
	check := func() *pb.WorkspaceModelSources {
		t.Helper()
		result, err := CheckWorkspaceSetup(ctx, db, deps, org.String(), request.Repository, "")
		require.NoError(t, err)
		return result.GetModelSources()
	}
	reject := func(source string) {
		t.Helper()
		request.ModelSource = source
		_, err := CreateWorkspaceSetup(ctx, deps, org.String(), request)
		require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
		require.ErrorContains(t, err, source)
		workspaces, err := models.ListFactories(db, org)
		require.NoError(t, err)
		require.Empty(t, workspaces)
	}
	reject("unknown-source")
	reject(modelSourceCursorSubscription)
	connectCursorForTest(t, db, org, r.User, cursor.Model{ID: "grok"})
	require.NoError(t, models.DisableExperimentalFeature(org, features.FeatureCursor))
	reject(modelSourceCursorSubscription)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))

	require.NoError(t, models.SetOrganizationCreatedByAccount(db, org, r.Account.ID))
	draft, err := models.CreateFactory(db, org, "New workspace", "", "")
	require.NoError(t, err)
	require.NoError(t, draft.SetInitialOnboardingAttempt(db, uuid.New()))
	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, org, draft.ID, models.UsageProviderCursor, models.UsageFundingSourceSubscription, []string{"other-model"}, &inherit)
	require.NoError(t, err)
	require.Equal(t, []string{modelSourceHosted}, sourceIDs(check().Ready))
	_, err = PreviewWorkspaceSetup(ctx, deps, org.String(), request)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	_, err = models.UpsertFactoryLLMModelAllowlist(db, org, draft.ID, models.UsageProviderCursor, models.UsageFundingSourceSubscription, []string{"grok"}, &inherit)
	require.NoError(t, err)
	choices := check()
	require.Equal(t, []string{modelSourceHosted, modelSourceCursorSubscription}, sourceIDs(choices.Ready))
	require.Equal(t, modelSourceHosted, choices.DefaultSource)
	web, err := ListWorkspaceModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, []string{modelSourceHosted}, sourceIDs(web.Ready))

	preview, err := PreviewWorkspaceSetup(ctx, deps, org.String(), request)
	require.NoError(t, err)
	require.Equal(t, modelSourceCursorSubscription, preview.ModelSource)
	request.SourceSha, request.WorkspaceName = preview.SourceSha, preview.WorkspaceName
	connection, err := models.FindCursorConnection(db, org, r.User)
	require.NoError(t, err)
	require.NotNil(t, connection)
	require.NoError(t, connection.Disconnect(db, time.Now()))
	_, err = CreateWorkspaceSetup(ctx, deps, org.String(), request)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	unchanged, err := models.FindFactory(db, org, draft.ID)
	require.NoError(t, err)
	require.False(t, unchanged.IsAwaitingFirstApply())
	connectCursorForTest(t, db, org, r.User, cursor.Model{ID: "grok"})
	created, err := CreateWorkspaceSetup(ctx, deps, org.String(), request)
	require.NoError(t, err)
	require.Equal(t, preview.ModelSource, created.ModelSource)
	workspace, err := models.FindFactory(db, org, uuid.MustParse(created.FactoryId))
	require.NoError(t, err)
	require.Equal(t, draft.ID, workspace.ID)
	require.Equal(t, models.SubscriptionProviderCursor, workspace.SubscriptionProvider())
	require.Equal(t, models.FactoryOnboardingAgentHarnessCursor, workspace.OnboardingConfigValue().AgentHarness)
	require.Equal(t, r.User.String(), workspace.OnboardingConfigValue().CodexDefaultOwnerID)

	require.Equal(t, modelSourceHosted, check().DefaultSource)
	request.ModelSource, request.SourceSha, request.WorkspaceName = "", "", ""
	created, err = CreateWorkspaceSetup(ctx, deps, org.String(), request)
	require.NoError(t, err)
	require.Equal(t, modelSourceHosted, created.ModelSource)
	workspace, err = models.FindFactory(db, org, uuid.MustParse(created.FactoryId))
	require.NoError(t, err)
	require.Equal(t, models.FactoryOnboardingAgentHarnessSuperPlane, workspace.OnboardingConfigValue().AgentHarness)
	require.Empty(t, workspace.SubscriptionProvider())
}

func TestWorkspaceSetupRequiresRepositoryAccessAtConfirmation(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	org := r.Organization.ID.String()
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	template := seedWorkspaceSetupCatalog(t, r)
	upsertHostedOnboardingProvider(t, db)
	t.Setenv("GITHUB_CLIENT_ID", "test-client")
	t.Setenv("GITHUB_CLIENT_SECRET", "test-secret")
	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces"}
	preview, err := PreviewWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	request.SourceSha, request.WorkspaceName = preview.SourceSha, preview.WorkspaceName

	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, nil))
	list, err := ListWorkspaceSetupRepositories(ctx, deps, org, &pb.ListWorkspaceSetupRepositoriesRequest{})
	require.NoError(t, err)
	require.Empty(t, list.Repositories)
	check, err := CheckWorkspaceSetup(ctx, db, deps, org, request.Repository, "")
	require.NoError(t, err)
	require.True(t, check.RepositoryAccessRequired)
	require.Empty(t, check.Repository)
	_, err = CreateWorkspaceSetup(ctx, deps, org, request)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	require.Contains(t, grpcerrors.StatusMessage(err), "repository")
	workspaces, err := models.ListFactories(db, r.Organization.ID)
	require.NoError(t, err)
	require.Empty(t, workspaces)
}

func TestWorkspaceSetupCreatesTheFirstWorkspaceFromALinkedRepository(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	org := r.Organization.ID.String()
	db := database.DB(ctx)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	template := seedWorkspaceSetupCatalog(t, r)
	upsertHostedOnboardingProvider(t, db)
	deps := testIntakeDependencies(r)
	list, err := ListWorkspaceSetupRepositories(ctx, deps, org, &pb.ListWorkspaceSetupRepositoriesRequest{})
	require.NoError(t, err)
	require.Equal(t, []string{"config/workspaces"}, list.Repositories)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces"}
	preview, err := PreviewWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	require.Equal(t, "trunk", preview.Branch)
	require.Equal(t, template.SHA, preview.SourceSha)
	require.Empty(t, preview.FactoryId)
	require.Equal(t, ".superplane/main.yml", preview.ManifestPath)
	require.Len(t, preview.Files, 2)
	require.Equal(t, ".superplane/template-files/shared/scan.yml", preview.Files[1].Path)
	require.Contains(t, preview.Files[0].Content, "uses: template-files/shared/scan.yml")
	factories, err := models.ListFactories(db, r.Organization.ID)
	require.NoError(t, err)
	require.Empty(t, factories)

	request.SourceSha = preview.SourceSha
	request.WorkspaceName = preview.WorkspaceName
	result, err := CreateWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	require.NotEmpty(t, result.WorkspaceKey)
	require.Contains(t, result.WorkspaceUrl, "/workspaces/")
	factory, err := models.FindFactory(db, r.Organization.ID, uuid.MustParse(result.FactoryId))
	require.NoError(t, err)
	require.True(t, factory.IsAwaitingFirstApply())
	require.Equal(t, models.FactoryOnboardingAgentHarnessSuperPlane, factory.OnboardingConfigValue().AgentHarness)
	require.False(t, factory.IsOnboardingComplete())
	require.Equal(t, "config/workspaces", factory.OnboardingConfigValue().AppRepository)
	require.Equal(t, "trunk", factory.OnboardingConfigValue().DefaultBranch)
	lines, err := factory.ListLines(db)
	require.NoError(t, err)
	require.Empty(t, lines)
	_, err = models.FindCanvasByName(db, r.Organization.ID, &factory.ID, "Scan dependencies")
	require.Error(t, err)
	_, err = models.FindFactoryConfigurationSource(db, r.Organization.ID, factory.ID)
	require.Error(t, err)

	other, err := PreviewWorkspaceSetup(ctx, deps, org, &pb.WorkspaceSetupRequest{
		Template: template.Handle, Repository: request.Repository,
	})
	require.NoError(t, err)
	require.Equal(t, result.WorkspaceName+" 2", other.WorkspaceName)
	require.Contains(t, other.Files[0].Content, "name: "+other.WorkspaceName)
}

func TestWorkspaceSetupFinishesInitialOnboarding(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cli         bool
		profileEdit bool
		maintainer  bool
	}{
		{name: "web draft takes the repository owner name"},
		{name: "web draft preserves a custom slug", profileEdit: true},
		{name: "provisional CLI organization takes the repository owner name", cli: true},
		{name: "provisional CLI organization preserves a custom slug", cli: true, profileEdit: true},
		{name: "maintainer can finish without renaming a CLI organization", cli: true, maintainer: true},
		{name: "maintainer can finish without renaming a web draft", maintainer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
			db := database.DB(ctx)
			org := r.Organization
			support.AssignOpenSystemTrial(t, org.ID)
			template := seedWorkspaceSetupCatalog(t, r)
			upsertHostedOnboardingProvider(t, db)
			require.NoError(t, models.SetOrganizationCreatedByAccount(db, org.ID, r.Account.ID))
			var draftID uuid.UUID
			attemptID := uuid.New()
			if tc.cli {
				require.NoError(t, org.SetCLIWorkspaceOnboarding(db, attemptID))
			} else {
				draft, err := models.CreateFactory(db, org.ID, "New workspace", "", "")
				require.NoError(t, err)
				require.NoError(t, draft.SetInitialOnboardingAttempt(db, attemptID))
				draftID = draft.ID
			}
			if !tc.cli {
				draft, err := models.FindFactory(db, org.ID, draftID)
				require.NoError(t, err)
				enabled, oldKey, oldProvider := true, uuid.NewString(), string(models.SubscriptionProviderClaude)
				owner := r.User.String()
				require.NoError(t, draft.UpdateOnboarding(db, models.FactoryOnboardingPatch{
					AgentIntegrationID: &oldKey, CodexSubscription: &enabled, CodexDefaultOwnerID: &owner, MemberSubscriptionProvider: &oldProvider,
				}))
			}
			if tc.profileEdit {
				org.Slug = "custom-organization-slug"
				require.NoError(t, org.UpdateSettings(db))
			} else {
				_, err := models.CreateOrganization("config", "")
				require.NoError(t, err)
			}

			deps := testIntakeDependencies(r)
			request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces"}
			preview, err := PreviewWorkspaceSetup(ctx, deps, org.ID.String(), request)
			require.NoError(t, err)
			if tc.cli {
				workspaces, err := models.ListFactories(db, org.ID)
				require.NoError(t, err)
				require.Empty(t, workspaces)
			}
			request.SourceSha, request.WorkspaceName = preview.SourceSha, preview.WorkspaceName
			if tc.maintainer {
				require.NoError(t, r.AuthService.RemoveRole(r.User.String(), models.RoleOrgAdmin, org.ID.String(), models.DomainTypeOrganization))
				require.NoError(t, r.AuthService.AssignRole(r.User.String(), models.RoleOrgMaintainer, org.ID.String(), models.DomainTypeOrganization))
			}
			result, err := CreateWorkspaceSetup(ctx, deps, org.ID.String(), request)
			require.NoError(t, err)
			workspaces, err := models.ListFactories(db, org.ID)
			require.NoError(t, err)
			require.Len(t, workspaces, 1)
			require.Equal(t, result.FactoryId, workspaces[0].ID.String())
			if !tc.cli {
				require.Equal(t, draftID, workspaces[0].ID)
			}
			require.Equal(t, preview.WorkspaceName, workspaces[0].Name)
			require.True(t, workspaces[0].IsAwaitingFirstApply())
			config := workspaces[0].OnboardingConfigValue()
			require.Empty(t, config.AgentIntegrationID)
			require.Empty(t, config.SubscriptionProvider())
			require.Empty(t, config.CodexDefaultOwnerID)
			require.True(t, workspaces[0].HasInitialOnboardingAttempt(attemptID))
			updated, err := models.FindOrganizationByIDInTransaction(db, org.ID.String())
			require.NoError(t, err)
			require.False(t, updated.IsPendingCLIWorkspaceOnboarding(r.Account.ID))
			if tc.maintainer {
				require.Equal(t, org.Name, result.OrganizationName)
				require.Contains(t, result.WorkspaceUrl, "/"+org.Slug+"/workspaces/")
			} else if tc.profileEdit {
				require.Equal(t, org.Name, result.OrganizationName)
				require.Contains(t, result.WorkspaceUrl, "/custom-organization-slug/workspaces/")
			} else {
				require.Equal(t, "config", result.OrganizationName)
				require.Contains(t, result.WorkspaceUrl, "/config-2/workspaces/")
			}
		})
	}
}

const setupEditableManifest = `apiVersion: v2
kind: Factory
name: Dependency review
stages:
  - id: backlog
    name: Backlog
    automations:
      - {id: scan, name: Scan dependencies, uses: automations/scan.yml}
  - id: done
    name: Done
    automations: []
`

func TestWorkspaceSetupHonorsTheDraftHostedModelPolicy(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	template := seedWorkspaceSetupCatalog(t, r)
	upsertHostedOnboardingProvider(t, db)
	require.NoError(t, models.SetOrganizationCreatedByAccount(db, org, r.Account.ID))
	draft, err := models.CreateFactory(db, org, "New workspace", "", "")
	require.NoError(t, err)
	require.NoError(t, draft.SetInitialOnboardingAttempt(db, uuid.New()))
	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, org, draft.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted, []string{}, &inherit)
	require.NoError(t, err)

	deps := testIntakeDependencies(r)
	check, err := CheckWorkspaceSetup(ctx, db, deps, org.String(), "config/workspaces", "")
	require.NoError(t, err)
	require.Empty(t, check.GetModelSources().GetReady())
	_, err = CreateWorkspaceSetup(ctx, deps, org.String(), &pb.WorkspaceSetupRequest{
		Template: template.Handle, Repository: "config/workspaces", ModelSource: modelSourceHosted,
	})
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	stored, err := models.FindFactory(db, org, draft.ID)
	require.NoError(t, err)
	require.False(t, stored.IsAwaitingFirstApply())
}

func TestWorkspaceSetupFirstApplyUsesFilesEditedAfterDownload(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	org := r.Organization.ID.String()
	db := database.DB(ctx)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	seedAutomationTestFleets(t, "e1-large-amd64")
	template := seedWorkspaceSetupCatalog(t, r)
	upsertHostedOnboardingProvider(t, db)
	template.ManifestPath = "scan.yml"
	template.Files = map[string]string{"scan.yml": setupEditableManifest, "automations/scan.yml": setupTestAutomation}
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, template.Repository, []models.WorkspaceTemplate{template}))

	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces"}
	preview, err := PreviewWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	request.SourceSha, request.WorkspaceName = preview.SourceSha, preview.WorkspaceName
	created, err := CreateWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	factory, err := models.FindFactory(db, r.Organization.ID, uuid.MustParse(created.FactoryId))
	require.NoError(t, err)
	require.True(t, factory.IsAwaitingFirstApply())

	// The user edits one downloaded file before the first apply.
	bundle := &pb.FactoryConfigurationBundle{ManifestPath: created.ManifestPath}
	for _, file := range created.Files {
		content := file.Content
		if strings.HasSuffix(file.Path, "scan.yml") && !strings.HasSuffix(file.Path, "main.yml") {
			require.Contains(t, content, "echo clean")
			content = strings.Replace(content, "echo clean", "echo edited locally", 1)
		}
		bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: file.Path, Content: content})
	}
	plan, err := PlanFactoryConfiguration(ctx, deps, org, &pb.PlanFactoryConfigurationRequest{FactoryId: created.WorkspaceKey, Bundle: bundle})
	require.NoError(t, err)
	require.Empty(t, plan.Diagnostics)
	_, err = models.FindCanvasByName(db, r.Organization.ID, &factory.ID, "Scan dependencies")
	require.Error(t, err)
	_, err = ApplyFactoryConfiguration(ctx, deps, org, &pb.ApplyFactoryConfigurationRequest{FactoryId: created.WorkspaceKey, Bundle: bundle, BaseStateToken: plan.BaseStateToken})
	require.NoError(t, err)

	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.False(t, saved.IsAwaitingFirstApply())
	require.True(t, saved.IsOnboardingComplete())
	canvas, err := models.FindCanvasByName(db, r.Organization.ID, &factory.ID, "Scan dependencies")
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	var scriptFound bool
	for _, node := range live.Nodes {
		if models.IsScriptOnlyRunner(node.ComponentName(), node.Configuration) {
			require.Contains(t, fmt.Sprint(node.Configuration), "echo edited locally")
			require.NotContains(t, fmt.Sprint(node.Configuration), "echo clean")
			scriptFound = true
		}
	}
	require.True(t, scriptFound)
}

func TestWorkspaceSetupRequiresBillingForTheCurrentOrganization(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("GITHUB_CLIENT_ID", "test-client")
	t.Setenv("GITHUB_CLIENT_SECRET", "test-secret")
	t.Setenv(billing.BillingEnabledEnv, "yes")
	t.Setenv("BASE_URL", "https://superplane.example")
	template := seedWorkspaceSetupCatalog(t, r)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)

	check, err := CheckWorkspaceSetup(ctx, db, testIntakeDependencies(r), r.Organization.ID.String(), "config/workspaces", "")
	require.NoError(t, err)
	require.True(t, check.BillingRequired)
	require.Equal(t, "config/workspaces", check.Repository)
	_, err = CreateWorkspaceSetup(ctx, testIntakeDependencies(r), r.Organization.ID.String(), &pb.WorkspaceSetupRequest{
		Template: template.Handle, Repository: "config/workspaces",
	})
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.Contains(t, grpcerrors.StatusMessage(err), "https://superplane.example/"+r.Organization.Slug+"/organization/billing")
	factories, err := models.ListFactories(db, r.Organization.ID)
	require.NoError(t, err)
	require.Empty(t, factories)
}

func TestWorkspaceSetupBindsTheSelectedBitbucketRepository(t *testing.T) {
	f := newConfigurationFixture(t)
	source, granted, _ := configureBitbucketSource(t, f)
	org := f.r.Organization.ID
	db := database.DB(f.ctx)
	deps := testIntakeDependencies(f.r)
	support.AssignOpenSystemTrial(t, org)
	template := seedWorkspaceSetupCatalog(t, f.r)

	const host = "bitbucket.org"
	list, err := ListWorkspaceSetupRepositories(f.ctx, deps, org.String(), &pb.ListWorkspaceSetupRepositoriesRequest{RepositoryHost: host})
	require.NoError(t, err)
	require.Equal(t, []string{source.Repository}, list.Repositories)
	check, err := CheckWorkspaceSetup(f.ctx, db, deps, org.String(), source.Repository, host)
	require.NoError(t, err)
	require.Equal(t, source.Repository, check.Repository)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: source.Repository, RepositoryHost: host}
	preview, err := PreviewWorkspaceSetup(f.ctx, deps, org.String(), request)
	require.NoError(t, err)
	require.Equal(t, "trunk", preview.Branch)
	request.SourceSha, request.WorkspaceName = preview.SourceSha, preview.WorkspaceName
	require.Equal(t, source.RepositoryExternalID, preview.BitbucketRepositoryId)
	request.BitbucketRepositoryId = uuid.NewString()
	_, err = CreateWorkspaceSetup(f.ctx, deps, org.String(), request)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	request.BitbucketRepositoryId = preview.BitbucketRepositoryId

	granted.Store(false)
	_, err = CreateWorkspaceSetup(f.ctx, deps, org.String(), request)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	granted.Store(true)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureOrganizationBYOK))
	createReadyOnboardingIntegration(t, org, "openai")
	deps.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(string, core.ListResourcesContext) ([]core.IntegrationResource, error) {
			granted.Store(false)
			return []core.IntegrationResource{{Type: "model", ID: "gpt-5"}}, nil
		},
	})
	request.ModelSource = "openai"
	_, err = CreateWorkspaceSetup(f.ctx, deps, org.String(), request)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	granted.Store(true)
	stubProviderModels(deps.Registry, "openai", []string{"gpt-5"})
	created, err := CreateWorkspaceSetup(f.ctx, deps, org.String(), request)
	require.NoError(t, err)
	workspace, err := models.FindFactory(db, org, uuid.MustParse(created.FactoryId))
	require.NoError(t, err)
	config := workspace.OnboardingConfigValue()
	require.Equal(t, models.ProviderBitbucket, config.EffectiveVCSProvider())
	require.Equal(t, source.RepositoryExternalID, config.AppRepositoryExternalID)
	require.Equal(t, source.IntegrationID.String(), config.VCSIntegrationID)
}

func TestWorkspaceSetupBitbucketSearchContinuesAcrossEmptyPagesAndInstallations(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	t.Setenv(config.EnvBitbucketForgeAppID, "ari:cloud:ecosystem::app/pagination-test")
	t.Setenv(config.EnvBitbucketForgeInstallURL, "https://bitbucket.example/install")
	account := uuid.NewString()
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(r.Account.ID, models.ProviderBitbucket, account, "writer", "Writer", "")))
	now := time.Now()
	for i, name := range []string{"large", "other"} {
		require.NoError(t, db.Create(&models.BitbucketForgeInstallation{
			InstallationID: name, WorkspaceUUID: uuid.NewString(), WorkspaceSlug: name,
			SystemToken: []byte("token"), TokenExpiresAt: now.Add(time.Hour), LastDeliveryAt: now, InstalledAt: now.Add(time.Duration(i) * time.Second),
		}).Error)
	}
	bitbucketapp.SetSystemTokenSource(func(id string) (string, time.Time, error) {
		return id, now.Add(time.Hour), nil
	})
	t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })

	calls := 0
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls++
		switch req.URL.Path {
		case "/workspaces/large/permissions", "/workspaces/other/permissions":
			_, _ = fmt.Fprint(w, `{"values":[]}`)
		case "/workspaces/large/permissions/repositories":
			if !strings.Contains(req.URL.Query().Get("q"), account) {
				t.Error("provider request did not filter permissions to the linked account")
			}
			page := 1
			_, _ = fmt.Sscanf(req.URL.Query().Get("page"), "%d", &page)
			if fail && page == 6 {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			if page < 8 {
				_, _ = fmt.Fprintf(w, `{"values":[],"next":"/workspaces/large/permissions/repositories?page=%d"}`, page+1)
			} else {
				_, _ = fmt.Fprintf(w, `{"values":[{"permission":"read","repository":{"full_name":"large/api","uuid":%q}}]}`, uuid.NewString())
			}
		case "/workspaces/other/permissions/repositories":
			_, _ = fmt.Fprintf(w, `{"values":[{"permission":"write","repository":{"full_name":"other/api","uuid":%q}}]}`, uuid.NewString())
		default:
			t.Errorf("unexpected provider request %s", req.URL)
			http.NotFound(w, req)
		}
	}))
	defer server.Close()
	defer bitbucket.UseDirectory(bitbucket.Directory{BaseURL: server.URL, HTTP: server.Client()})()
	request := &pb.ListWorkspaceSetupRepositoriesRequest{RepositoryHost: "bitbucket.org", Search: "API"}
	list := func() (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
		return ListWorkspaceSetupRepositories(ctx, testIntakeDependencies(r), r.Organization.ID.String(), request)
	}
	first, err := list()
	require.NoError(t, err)
	require.Empty(t, first.Repositories)
	require.NotEmpty(t, first.NextCursor)
	require.LessOrEqual(t, calls, 10)
	request.Cursor = first.NextCursor
	fail = true
	_, err = list()
	require.Error(t, err)
	fail = false
	second, err := list()
	require.NoError(t, err)
	require.Equal(t, []string{"other/api"}, second.Repositories)
	require.Empty(t, second.NextCursor)
}
func seedWorkspaceSetupCatalog(t *testing.T, r *support.ResourceRegistry) models.WorkspaceTemplate {
	t.Helper()
	saveInstallationGitHubApp(t)
	db := database.DB(t.Context())
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "config"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{
		{RepositoryID: 404, FullName: "config/workspaces", DefaultBranch: "old"},
		{RepositoryID: 405, FullName: "config/restricted", DefaultBranch: "trunk"},
	}))
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(r.Account.ID, models.ProviderGitHub, "606", "contributor", "", "")))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 606, ProviderLogin: "contributor"}}))
	template := models.WorkspaceTemplate{
		Handle: "@config/scan", Repository: "config/templates", SHA: strings.Repeat("b", 40), ManifestPath: "templates/scan.yml",
		Files: map[string]string{
			"templates/scan.yml": strings.ReplaceAll(setupTestManifest, "automations/scan.yml", "../shared/scan.yml"),
			"shared/scan.yml":    setupTestAutomation,
		},
	}
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, template.Repository, []models.WorkspaceTemplate{template}))
	previous := http.DefaultTransport
	http.DefaultTransport = setupGitHub{}
	t.Cleanup(func() { http.DefaultTransport = previous })
	return template
}

func TestWorkspaceSetupUsesRepositoryGrantsForOrganizationAPIKey(t *testing.T) {
	r := support.Setup(t)
	saveInstallationGitHubApp(t)
	t.Setenv("GITHUB_CLIENT_ID", "test-client")
	t.Setenv("GITHUB_CLIENT_SECRET", "test-secret")
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	support.AssignOpenSystemTrial(t, orgID)
	unsetOnboardingHostedDefault(t, db)
	agentID := createReadyOnboardingIntegration(t, orgID, "claude")
	stubProviderModels(r.Registry, "claude", []string{"claude-sonnet-4-6"})
	key, err := models.CreateAPIKey(db, orgID, "Workspace setup", nil, r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(key.ID.String(), models.RoleOrgMaintainer, orgID.String(), models.DomainTypeOrganization))
	ctx := authentication.SetUserIdInMetadata(t.Context(), key.ID.String())

	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "config",
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{
		{RepositoryID: 404, FullName: "config/workspaces"},
		{RepositoryID: 405, FullName: "config/other"},
	}))
	integration, err := models.FindOrCreateVCSProviderBinding(db, orgID, models.ProviderGitHub, 303, "config")
	require.NoError(t, err)
	require.NoError(t, models.GrantVCSProviderBindingRepository(db, integration.ID, models.ProviderGitHub, 404))
	otherOrg, err := models.CreateOrganization("Other organization", "")
	require.NoError(t, err)
	otherIntegration, err := models.FindOrCreateVCSProviderBinding(db, otherOrg.ID, models.ProviderGitHub, 303, "config")
	require.NoError(t, err)
	require.NoError(t, models.GrantVCSProviderBindingRepository(db, otherIntegration.ID, models.ProviderGitHub, 405))

	repositories, err := ListWorkspaceSetupRepositories(ctx, testIntakeDependencies(r), orgID.String(), &pb.ListWorkspaceSetupRepositoriesRequest{})
	require.NoError(t, err)
	require.Equal(t, []string{"config/workspaces"}, repositories.GetRepositories())

	template := models.WorkspaceTemplate{
		Handle: "@config/scan", Repository: "config/templates", SHA: strings.Repeat("b", 40), ManifestPath: "scan.yml",
		Files: map[string]string{"scan.yml": setupTestManifest, "automations/scan.yml": setupTestAutomation},
	}
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, template.Repository, []models.WorkspaceTemplate{template}))
	previous := http.DefaultTransport
	http.DefaultTransport = setupGitHub{}
	t.Cleanup(func() { http.DefaultTransport = previous })

	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{
		Template: template.Handle, Repository: "config/workspaces",
	}
	preview, err := PreviewWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.NoError(t, err)
	require.Equal(t, "config/workspaces", preview.Repository)
	setup, err := CreateWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.NoError(t, err)
	factory, err := models.FindFactory(db, orgID, uuid.MustParse(setup.FactoryId))
	require.NoError(t, err)
	require.Equal(t, integration.ID.String(), factory.OnboardingConfigValue().VCSIntegrationID)
	require.Equal(t, agentID, factory.OnboardingConfigValue().AgentIntegrationID)
	// A key that has never been opened in web onboarding can fund the first apply.
	agent := resolveIntakeAgent(db, factory)
	require.NotNil(t, agent)
	route, err := models.ResolveAutomationModel(db, orgID, &factory.ID, key.ID, agent.component(), map[string]any{"credentials": agent.credentials()}, "")
	require.NoError(t, err)
	require.Equal(t, "claude-sonnet-4-6", route.Model)

	request.Repository = "config/other"
	_, err = PreviewWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	require.Contains(t, grpcerrors.StatusMessage(err), "GitHub repository")
}

type setupGitHub struct{}

func (setupGitHub) RoundTrip(request *http.Request) (*http.Response, error) {
	var status int
	var body string
	switch {
	case request.Method == http.MethodPost && request.URL.Path == "/app/installations/303/access_tokens":
		status = http.StatusCreated
		body = fmt.Sprintf(`{"token":"setup-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case request.Method == http.MethodGet && request.URL.Path == "/repositories/404":
		status = http.StatusOK
		body = `{"id":404,"full_name":"config/workspaces","default_branch":"trunk"}`
	default:
		return nil, fmt.Errorf("unexpected GitHub request %s %s", request.Method, request.URL)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
}
