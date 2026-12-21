package public

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestGitHubConfigurationSyncAPIUpdatesTwoWorkspacesAndRecovers(t *testing.T) {
	resources := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(resources.Organization.ID, features.FeatureFactories))
	enableConfigurationSyncTestModel(t, resources)
	github := newConfigurationSyncGitHub(t)
	server, token := automationAPITestServer(t, resources)
	api := configurationSyncAPI{t: t, server: server, token: token, organization: resources.Organization.ID}
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(resources.Account.ID, models.ProviderGitHub, "42", "writer", "Writer", "")))
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "acme"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{RepositoryID: 404, FullName: "acme/config", DefaultBranch: "main"}}))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 42, ProviderLogin: "writer"}}))
	taskConnection, err := models.CreateIntegration(uuid.New(), resources.Organization.ID, models.ProviderGitHub, "task-repositories", map[string]any{})
	require.NoError(t, err)
	require.NoError(t, db.Model(taskConnection).Update("state", models.IntegrationStateReady).Error)

	factoryIDs := []string{}
	manifests := map[string]string{}
	paths := []string{".superplane/first.yml", ".superplane/second.yml"}
	for index, name := range []string{"First managed workspace", "Second managed workspace"} {
		created := api.call(http.MethodPost, "/api/v1/factories", map[string]any{"name": name}, http.StatusOK)
		var factoryResponse pb.CreateFactoryResponse
		require.NoError(t, protojson.Unmarshal(created.Body.Bytes(), &factoryResponse))
		factoryID := factoryResponse.Factory.Id
		factoryIDs = append(factoryIDs, factoryID)
		factory, err := models.FindFactory(db, resources.Organization.ID, uuid.MustParse(factoryID))
		require.NoError(t, err)
		support.CompleteFactoryOnboarding(t, factory)
		vcs, agent, repository, harness := taskConnection.ID.String(), "", "demo/example", models.FactoryOnboardingAgentHarnessSuperPlane
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcs, AgentIntegrationID: &agent, AppRepository: &repository, BacklogRepository: &repository, AgentHarness: &harness}))
		runnerResponse := api.call(http.MethodPost, "/api/v1/factories/"+factoryID+"/automations", map[string]any{"name": "Phase runner"}, http.StatusOK)
		var runner pb.CreateFactoryAutomationResponse
		require.NoError(t, protojson.Unmarshal(runnerResponse.Body.Bytes(), &runner))
		runnerID := uuid.MustParse(runner.Automation.Id)
		materializedResponse := api.call(http.MethodPost, "/api/v1/factories/"+factoryID+"/app-templates/line-implementation:materialize", map[string]any{
			"app_id": runnerID.String(), "install_params": map[string]string{"appRepository": repository, "defaultBranch": "main"},
			"integrations": []map[string]string{{"type": models.ProviderGitHub, "id": taskConnection.ID.String(), "name": taskConnection.InstallationName}},
		}, http.StatusOK)
		var materialized pb.MaterializeFactoryAppTemplateResponse
		require.NoError(t, protojson.Unmarshal(materializedResponse.Body.Bytes(), &materialized))
		api.call(http.MethodPut, "/api/v1/canvases/"+runnerID.String()+"/staging", map[string]any{"operations": []map[string]string{
			{"path": "canvas.yaml", "content": base64.StdEncoding.EncodeToString([]byte(materialized.CanvasYaml))},
			{"path": "console.yaml", "content": base64.StdEncoding.EncodeToString([]byte(materialized.ConsoleYaml))},
		}}, http.StatusOK)
		api.call(http.MethodPost, "/api/v1/canvases/"+runnerID.String()+"/staging/commit", map[string]any{"commit_message": "Install phase runner"}, http.StatusOK)
		version, err := models.FindLiveCanvasVersionInTransaction(db, runnerID)
		require.NoError(t, err)
		entrypoint := ""
		for _, node := range version.Nodes {
			if node.ComponentName() == "onRun" {
				entrypoint = node.ID
			}
		}
		require.NotEmpty(t, entrypoint)
		lineResponse := api.call(http.MethodPost, "/api/v1/factories/"+factoryID+"/lines", map[string]any{
			"name": "Delivery", "steps": []map[string]any{{"type": models.FactoryLineStepTypeRunApp, "app": map[string]string{"app": runnerID.String(), "entrypoint": entrypoint}}},
		}, http.StatusOK)
		var line pb.CreateFactoryLineResponse
		require.NoError(t, protojson.Unmarshal(lineResponse.Body.Bytes(), &line))
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{ProvisionedLineID: &line.Line.Id, ProvisionedAppID: &runner.Automation.Id}))
		exported := api.call(http.MethodGet, "/api/v1/factories/"+factoryID+"/configuration", nil, http.StatusOK)
		var configuration pb.ExportFactoryConfigurationResponse
		require.NoError(t, protojson.Unmarshal(exported.Body.Bytes(), &configuration))
		require.Len(t, configuration.Bundle.Files, 1)
		for _, file := range configuration.Bundle.Files {
			if file.Path == configuration.Bundle.ManifestPath {
				manifests[paths[index]] = file.Content
				continue
			}
			if existing, ok := manifests[file.Path]; ok {
				require.Equal(t, existing, file.Content)
			}
			manifests[file.Path] = file.Content
		}
		configured := api.call(http.MethodPut, "/api/v1/factories/"+factoryID+"/configuration/source", map[string]any{"repository_id": 404, "branch": "main", "manifest_path": paths[index]}, http.StatusOK)
		var configuredResponse pb.ConfigureFactoryConfigurationSourceResponse
		require.NoError(t, protojson.Unmarshal(configured.Body.Bytes(), &configuredResponse))
		require.Equal(t, "pending", configuredResponse.Source.Status)
		require.NotEqual(t, taskConnection.ID.String(), configuredResponse.Source.Source.IntegrationId)
	}
	github.publish("initial", manifests)
	workerContext, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		workers.NewFactoryConfigurationSyncWorker(factoryactions.IntakeDependencies{Registry: resources.Registry, Encryptor: resources.Encryptor, AuthService: resources.AuthService, WebhookBaseURL: "http://localhost"}).Start(workerContext)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("configuration worker did not stop")
		}
	})
	api.waitFor(factoryIDs, "initial", "successful")
	for _, factoryID := range factoryIDs {
		require.Empty(t, api.source(factoryID).LatestAttempt.Changes, "matching exports are successful no-ops")
	}

	sharedPath := ".superplane/shared/check.yml"
	shared := "apiVersion: v2\nkind: Automation\nname: Shared check\ntriggers:\n  - uses: manual\nsteps:\n  - name: Marker\n    bash: echo first\n"
	for _, path := range paths {
		changed := strings.Replace(manifests[path], "automations: []", "automations:\n      - id: shared-check\n        uses: shared/check.yml", 1)
		require.NotEqual(t, manifests[path], changed)
		manifests[path] = changed
	}
	manifests[sharedPath] = shared
	github.publish("added", manifests)
	api.push("added", paths)
	api.waitFor(factoryIDs, "added", "successful")
	first := api.automation(factoryIDs[0])
	second := api.automation(factoryIDs[1])
	require.NotEqual(t, first.ID, second.ID, "the same public ID creates an independent automation in each workspace")
	firstRecord, err := models.FindAutomationSource(db, resources.Organization.ID, first.ID)
	require.NoError(t, err)
	secondRecord, err := models.FindAutomationSource(db, resources.Organization.ID, second.ID)
	require.NoError(t, err)
	require.NotEqual(t, firstRecord.ArtifactID, secondRecord.ArtifactID, "each workspace owns a separate canvas")
	require.Equal(t, uuid.MustParse(factoryIDs[0]), first.FactoryID)
	require.Equal(t, uuid.MustParse(factoryIDs[1]), second.FactoryID)
	require.Contains(t, first.YAML, "echo first")
	require.Contains(t, second.YAML, "echo first")

	manifests[sharedPath] = strings.Replace(shared, "echo first", "echo second", 1)
	github.publish("shared-update", manifests)
	api.push("shared-update", []string{sharedPath})
	api.waitFor(factoryIDs, "shared-update", "successful")
	updated := []automations.Automation{api.automation(factoryIDs[0]), api.automation(factoryIDs[1])}
	for index, previous := range []automations.Automation{first, second} {
		require.Equal(t, previous.ID, updated[index].ID)
		require.Equal(t, previous.Revision+1, updated[index].Revision)
		require.Contains(t, updated[index].YAML, "echo second")
	}
	api.call(http.MethodPut, "/api/v2/automations/"+first.ID.String(), map[string]any{
		"yaml": strings.Replace(first.YAML, "echo first", "echo stale", 1), "expected_revision": first.Revision,
	}, http.StatusConflict)
	require.Equal(t, updated[0].YAML, api.automation(factoryIDs[0]).YAML)

	validFirstManifest := manifests[paths[0]]
	manifests[paths[0]] = validFirstManifest + "\nrepositories: {}\n"
	manifests[sharedPath] = strings.Replace(shared, "echo first", "echo third", 1)
	github.publish("invalid", manifests)
	api.push("invalid", []string{paths[0], sharedPath})
	api.waitFor(factoryIDs[:1], "invalid", "failed")
	api.waitFor(factoryIDs[1:], "invalid", "successful")
	failedSource := api.source(factoryIDs[0])
	require.True(t, failedSource.Enabled)
	require.Equal(t, "shared-update", failedSource.SuccessfulCommit)
	require.Empty(t, failedSource.LatestAttempt.Changes)
	require.NotEmpty(t, failedSource.Diagnostics)
	require.Equal(t, paths[0], failedSource.Diagnostics[0].Path)
	require.Equal(t, "repositories", failedSource.Diagnostics[0].Field)
	require.Contains(t, failedSource.Diagnostics[0].Message, "workspace settings")
	require.Positive(t, failedSource.Diagnostics[0].Line)
	failedAutomation := api.automation(factoryIDs[0])
	require.Equal(t, updated[0].Revision, failedAutomation.Revision)
	require.Equal(t, updated[0].YAML, failedAutomation.YAML)
	api.call(http.MethodPut, "/api/v2/automations/"+failedAutomation.ID.String(), map[string]any{
		"yaml": strings.Replace(failedAutomation.YAML, "echo second", "echo manual", 1), "expected_revision": failedAutomation.Revision,
	}, http.StatusOK)
	manual := api.automation(factoryIDs[0])
	require.Contains(t, manual.YAML, "echo manual")
	require.Equal(t, failedAutomation.Revision+1, manual.Revision)
	independent := api.automation(factoryIDs[1])
	require.Contains(t, independent.YAML, "echo third")
	require.Equal(t, updated[1].Revision+1, independent.Revision)
	afterFailure := []automations.Automation{manual, independent}

	manifests[paths[0]] = validFirstManifest
	manifests[sharedPath] = strings.Replace(shared, "echo first", "echo recovered", 1)
	github.publish("recovered", manifests)
	api.push("recovered", []string{paths[0], sharedPath})
	api.waitFor(factoryIDs, "recovered", "successful")
	for index, factoryID := range factoryIDs {
		recovered := api.automation(factoryID)
		require.Equal(t, updated[index].ID, recovered.ID)
		require.Equal(t, afterFailure[index].Revision+1, recovered.Revision)
		require.Contains(t, recovered.YAML, "echo recovered")
		source := api.source(factoryID)
		require.Empty(t, source.Diagnostics)
		require.Equal(t, "recovered", source.SuccessfulCommit)
		require.NotEmpty(t, source.LatestAttempt.Changes)
	}

	// A fresh manual save remains valid; retrying the same SHA restores GitHub values.
	beforeRetry := []automations.Automation{api.automation(factoryIDs[0]), api.automation(factoryIDs[1])}
	api.call(http.MethodPut, "/api/v2/automations/"+beforeRetry[0].ID.String(), map[string]any{
		"yaml": strings.Replace(beforeRetry[0].YAML, "echo recovered", "echo local", 1), "expected_revision": beforeRetry[0].Revision,
	}, http.StatusOK)
	manual = api.automation(factoryIDs[0])
	require.Contains(t, manual.YAML, "echo local")
	github.rename("renamed/configuration")
	api.call(http.MethodPost, "/api/v1/factories/"+factoryIDs[0]+"/configuration/source:sync", nil, http.StatusOK)
	api.waitFor(factoryIDs[:1], "recovered", "successful")
	restored := api.automation(factoryIDs[0])
	require.Contains(t, restored.YAML, "echo recovered")
	require.Equal(t, manual.Revision+1, restored.Revision)
	require.Equal(t, beforeRetry[1].Revision, api.automation(factoryIDs[1]).Revision)
	stableRevisions := []int64{restored.Revision, beforeRetry[1].Revision}

	// A revoked installation can remain in the cached catalog until its webhook arrives.
	github.setTokenStatus(http.StatusForbidden)
	api.push("recovered", []string{sharedPath})
	api.waitFor(factoryIDs, "", "failed")
	for _, factoryID := range factoryIDs {
		source, err := models.FindFactoryConfigurationSource(db, resources.Organization.ID, uuid.MustParse(factoryID))
		require.NoError(t, err)
		require.True(t, source.Enabled)
		require.Nil(t, source.RunAt, "unavailable source access waits for a new push or manual retry")
		require.Equal(t, "recovered", api.source(factoryID).SuccessfulCommit)
	}
	github.setTokenStatus(http.StatusCreated)
	api.push("recovered", []string{sharedPath})
	api.waitFor(factoryIDs, "recovered", "successful")
	for index, factoryID := range factoryIDs {
		current := api.automation(factoryID)
		require.Equal(t, stableRevisions[index], current.Revision)
		require.Empty(t, api.source(factoryID).LatestAttempt.Changes)
	}
}

type configurationSyncAPI struct {
	t            *testing.T
	server       *Server
	token        string
	organization uuid.UUID
}

func (a configurationSyncAPI) request(method, path string, input any) *httptest.ResponseRecorder {
	a.t.Helper()
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		require.NoError(a.t, err)
	}
	return execRequest(a.server, requestParams{method: method, path: path, body: body, contentType: "application/json", authCookie: a.token, headers: map[string]string{"X-Organization-Id": a.organization.String()}})
}

func (a configurationSyncAPI) call(method, path string, input any, status int) *httptest.ResponseRecorder {
	a.t.Helper()
	response := a.request(method, path, input)
	require.Equal(a.t, status, response.Code, response.Body.String())
	return response
}

func (a configurationSyncAPI) source(factoryID string) *pb.FactoryConfigurationSource {
	a.t.Helper()
	response := a.call(http.MethodGet, "/api/v1/factories/"+factoryID+"/configuration/source", nil, http.StatusOK)
	var described pb.DescribeFactoryConfigurationSourceResponse
	require.NoError(a.t, protojson.Unmarshal(response.Body.Bytes(), &described))
	return described.Source
}

func (a configurationSyncAPI) waitFor(factoryIDs []string, commit, status string) {
	a.t.Helper()
	require.EventuallyWithT(a.t, func(c *assert.CollectT) {
		for _, factoryID := range factoryIDs {
			response := a.request(http.MethodGet, "/api/v1/factories/"+factoryID+"/configuration/source", nil)
			if !assert.Equal(c, http.StatusOK, response.Code, response.Body.String()) {
				continue
			}
			var described pb.DescribeFactoryConfigurationSourceResponse
			if !assert.NoError(c, protojson.Unmarshal(response.Body.Bytes(), &described)) {
				continue
			}
			assert.Equal(c, status, described.Source.Status, factoryID)
			assert.Equal(c, commit, described.Source.AttemptedCommit, factoryID)
		}
	}, 15*time.Second, 20*time.Millisecond)
}

func (a configurationSyncAPI) automation(factoryID string) automations.Automation {
	a.t.Helper()
	response := a.call(http.MethodGet, "/api/v2/automations?factory_id="+factoryID, nil, http.StatusOK)
	var listed struct {
		Automations []automations.Summary `json:"automations"`
	}
	require.NoError(a.t, json.Unmarshal(response.Body.Bytes(), &listed))
	var sharedID uuid.UUID
	for _, automation := range listed.Automations {
		if automation.Name == "Shared check" {
			sharedID = automation.ID
		}
	}
	require.NotEqual(a.t, uuid.Nil, sharedID)
	response = a.call(http.MethodGet, "/api/v2/automations/"+sharedID.String(), nil, http.StatusOK)
	var automation automations.Automation
	require.NoError(a.t, json.Unmarshal(response.Body.Bytes(), &automation))
	return automation
}

func (a configurationSyncAPI) push(commit string, modified []string) {
	a.t.Helper()
	payload, err := json.Marshal(map[string]any{"installation": map[string]int64{"id": 303}, "repository": map[string]int64{"id": 404}, "ref": "refs/heads/main", "after": commit, "commits": []map[string]any{{"modified": modified}}})
	require.NoError(a.t, err)
	var source models.FactoryConfigurationSource
	require.NoError(a.t, database.DB(a.t.Context()).Where("organization_id = ? AND enabled = TRUE", a.organization).First(&source).Error)
	hook, err := models.FindFactoryConfigurationSyncWebhook(database.DB(a.t.Context()), &source)
	require.NoError(a.t, err)
	secret, err := a.server.encryptor.Decrypt(a.t.Context(), hook.Secret, []byte(hook.ID.String()))
	require.NoError(a.t, err)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(payload)
	response := execRequest(a.server, requestParams{method: http.MethodPost, path: "/webhooks/" + hook.ID.String(), body: payload, contentType: "application/json", headers: map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": "sha256=" + hex.EncodeToString(mac.Sum(nil))}})
	require.Equal(a.t, http.StatusOK, response.Code, response.Body.String())
}

func enableConfigurationSyncTestModel(t *testing.T, resources *support.ResourceRegistry) {
	t.Helper()
	db := database.DB(t.Context())
	support.AssignOpenSystemTrial(t, resources.Organization.ID)
	provider, model := models.UsageProviderOpenRouter, "anthropic/claude-sonnet-4-6"
	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{Provider: provider, Enabled: true, APIKey: []byte("test-hosted-key"), ManagementKey: []byte("test-management-key"), AllowedModels: datatypes.JSONSlice[string]{model}})
	require.NoError(t, err)
	previous, err := models.GetInstallationLLMSettings(db)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, database.DB(context.Background()).Model(previous).Updates(map[string]any{"default_hosted_provider": previous.DefaultHostedProvider, "default_hosted_model": previous.DefaultHostedModel}).Error)
	})
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{DefaultHostedProvider: &provider, DefaultHostedModel: &model})
	require.NoError(t, err)
}

type configurationSyncGitHub struct {
	t           *testing.T
	mu          sync.RWMutex
	head        string
	tokenStatus int
	repository  string
	responses   map[string]any
}

func newConfigurationSyncGitHub(t *testing.T) *configurationSyncGitHub {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	t.Setenv(config.EnvGitHubAppID, "1234")
	t.Setenv(config.EnvGitHubAppSlug, "configuration-sync-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	t.Setenv(config.EnvGitHubAppWebhookSecret, "sync-webhook-secret")
	fixture := &configurationSyncGitHub{t: t, tokenStatus: http.StatusCreated, repository: "acme/config", responses: map[string]any{}}
	server := httptest.NewServer(http.HandlerFunc(fixture.serve))
	t.Cleanup(server.Close)
	destination, err := url.Parse(server.URL)
	require.NoError(t, err)
	previous := http.DefaultTransport
	http.DefaultTransport = configurationSyncTransport{destination: destination, base: previous}
	t.Cleanup(func() { http.DefaultTransport = previous })
	return fixture
}

func (f *configurationSyncGitHub) publish(commit string, files map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const api = "/repos/acme/config/git/"
	f.responses[api+"commits/"+commit] = map[string]any{"sha": commit, "tree": map[string]string{"sha": "root-" + commit}}
	f.responses[api+"trees/root-"+commit] = map[string]any{"tree": []map[string]string{{"path": ".superplane", "mode": "040000", "type": "tree", "sha": "config-" + commit}}}
	configEntries := []map[string]any{{"path": "automations", "mode": "040000", "type": "tree", "sha": "automations-" + commit}, {"path": "shared", "mode": "040000", "type": "tree", "sha": "shared-" + commit}, {"path": "unrelated.yml", "mode": "100644", "type": "blob", "sha": "unrelated-" + commit}}
	for _, name := range []string{"first", "second"} {
		configEntries = append(configEntries, map[string]any{"path": name + ".yml", "mode": "100644", "type": "blob", "sha": name + "-" + commit, "size": len(files[".superplane/"+name+".yml"])})
		f.responses[api+"blobs/"+name+"-"+commit] = map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(files[".superplane/"+name+".yml"]))}
	}
	f.responses[api+"trees/automations-"+commit] = map[string]any{"tree": []map[string]any{{"path": "phase-runner.yaml", "mode": "100644", "type": "blob", "sha": "runner-" + commit, "size": len(files[".superplane/automations/phase-runner.yaml"])}}}
	f.responses[api+"blobs/runner-"+commit] = map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(files[".superplane/automations/phase-runner.yaml"]))}
	f.responses[api+"trees/config-"+commit] = map[string]any{"tree": configEntries}
	f.responses[api+"trees/shared-"+commit] = map[string]any{"tree": []map[string]any{{"path": "check.yml", "mode": "100644", "type": "blob", "sha": "check-" + commit, "size": len(files[".superplane/shared/check.yml"])}}}
	f.responses[api+"blobs/check-"+commit] = map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(files[".superplane/shared/check.yml"]))}
	f.head = commit
}

func (f *configurationSyncGitHub) rename(repository string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repository = repository
}

func (f *configurationSyncGitHub) setTokenStatus(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenStatus = status
}

func (f *configurationSyncGitHub) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/app/installations/303/access_tokens" {
		f.mu.RLock()
		tokenStatus := f.tokenStatus
		f.mu.RUnlock()
		if tokenStatus != http.StatusCreated {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tokenStatus)
			writeConfigurationSyncJSON(f.t, w, map[string]string{"message": "installation access is unavailable"})
			return
		}
		var requested struct {
			RepositoryIDs []int64 `json:"repository_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&requested); !assert.NoError(f.t, err) {
			http.Error(w, "invalid token request", http.StatusBadRequest)
			return
		}
		assert.Equal(f.t, []int64{404}, requested.RepositoryIDs, "source tokens stay restricted to the configured repository")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		writeConfigurationSyncJSON(f.t, w, map[string]any{"token": "configuration-source-token", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
		return
	}
	f.mu.RLock()
	requestPath := strings.Replace(r.URL.Path, "/repos/"+f.repository+"/", "/repos/acme/config/", 1)
	value, exists := f.responses[requestPath]
	if requestPath == "/repositories/404" {
		value, exists = map[string]any{"id": 404, "full_name": f.repository}, true
	}
	if requestPath == "/repos/acme/config/collaborators" {
		value, exists = []map[string]any{{"id": 42, "login": "writer", "permissions": map[string]bool{"push": true}}}, true
	}
	if requestPath == "/repos/acme/config/git/ref/heads/main" {
		value, exists = map[string]any{"ref": "refs/heads/main", "object": map[string]string{"type": "commit", "sha": f.head}}, true
	}
	f.mu.RUnlock()
	if !exists {
		f.t.Errorf("unexpected GitHub request; unrelated manifests must not be read: %s", r.URL.Path)
		http.NotFound(w, r)
		return
	}
	writeConfigurationSyncJSON(f.t, w, value)
}

func writeConfigurationSyncJSON(t *testing.T, w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	assert.NoError(t, json.NewEncoder(w).Encode(value))
}

type configurationSyncTransport struct {
	destination *url.URL
	base        http.RoundTripper
}

func (t configurationSyncTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Host != "api.github.com" {
		return nil, fmt.Errorf("unexpected outbound host %s", request.URL.Host)
	}
	forwarded := request.Clone(request.Context())
	forwarded.URL.Scheme = t.destination.Scheme
	forwarded.URL.Host = t.destination.Host
	return t.base.RoundTrip(forwarded)
}

func TestBitbucketConfigurationSyncAPIQueuesAuthenticatedPushesAndApplies(t *testing.T) {
	resources := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(resources.Organization.ID, features.FeatureFactories))
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	useForgeTestApp(t, privateKey)
	server, token := automationAPITestServer(t, resources)
	api := configurationSyncAPI{t: t, server: server, token: token, organization: resources.Organization.ID}
	installationID, workspaceID, repositoryID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(resources.Account.ID, models.ProviderBitbucket, uuid.NewString(), "writer", "Writer", "")))
	now := time.Now()
	require.NoError(t, db.Create(&models.BitbucketForgeInstallation{InstallationID: installationID, WorkspaceUUID: workspaceID, WorkspaceSlug: "acme", SystemToken: []byte("encrypted"), TokenExpiresAt: now.Add(time.Hour), LastDeliveryAt: now, InstalledAt: now}).Error)
	bitbucketapp.SetSystemTokenSource(func(id string) (string, time.Time, error) {
		if id != installationID {
			return "", time.Time{}, bitbucketapp.ErrReconnect
		}
		return "source-token", now.Add(time.Hour), nil
	})
	t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
	var mu sync.Mutex
	head := ""
	files := map[string]string{}
	var blocked, fetching chan struct{}
	directory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workspaces/acme/permissions/repositories":
			writeConfigurationSyncJSON(t, w, map[string]any{"values": []map[string]any{{"permission": "write", "repository": map[string]string{"uuid": repositoryID, "full_name": "acme/config"}}}})
			return
		case "/workspaces/acme/permissions":
			writeConfigurationSyncJSON(t, w, map[string]any{"values": []any{}})
			return
		case "/2.0/repositories/acme/config":
			writeConfigurationSyncJSON(t, w, map[string]string{"uuid": "{" + repositoryID + "}", "full_name": "acme/config"})
			return
		case "/repositories/acme":
			writeConfigurationSyncJSON(t, w, map[string]any{"values": []map[string]string{{"uuid": repositoryID, "full_name": "acme/config"}}})
			return
		}
		mu.Lock()
		commit := head
		pause, started := blocked, fetching
		content, exists := files[r.URL.Path]
		mu.Unlock()
		root := "/2.0/repositories/{" + workspaceID + "}/{" + repositoryID + "}"
		if r.URL.Path == root+"/refs/branches/release/config" {
			writeConfigurationSyncJSON(t, w, map[string]any{"target": map[string]string{"hash": commit}})
			return
		}
		if r.URL.Query().Get("format") == "meta" {
			kind := "commit_directory"
			if exists {
				kind = "commit_file"
			}
			writeConfigurationSyncJSON(t, w, map[string]any{"type": kind, "size": len(content), "attributes": []string{}})
			return
		}
		if exists {
			if pause != nil {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-pause:
				case <-r.Context().Done():
					return
				}
			}
			_, _ = w.Write([]byte(content))
			return
		}
		t.Errorf("unexpected Bitbucket request: %s", r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(directory.Close)
	t.Cleanup(bitbucket.UseDirectory(bitbucket.Directory{BaseURL: directory.URL, HTTP: directory.Client()}))
	destination, err := url.Parse(directory.URL)
	require.NoError(t, err)
	previous := http.DefaultTransport
	http.DefaultTransport = configurationSyncBitbucketTransport{destination: destination, base: previous}
	t.Cleanup(func() { http.DefaultTransport = previous })
	factory, err := models.CreateFactory(db, resources.Organization.ID, "Before sync", "", "SYNC")
	require.NoError(t, err)
	support.CompleteFactoryOnboarding(t, factory)
	line, err := factory.CreateLine(db, "Delivery", nil)
	require.NoError(t, err)
	exported := api.call(http.MethodGet, "/api/v1/factories/"+factory.ID.String()+"/configuration?line_id="+line.ID.String(), nil, http.StatusOK)
	var configuration pb.ExportFactoryConfigurationResponse
	require.NoError(t, protojson.Unmarshal(exported.Body.Bytes(), &configuration))
	manifest := strings.Replace(configuration.Bundle.Files[0].Content, "name: Before sync", "name: After sync", 1)
	require.NotEqual(t, configuration.Bundle.Files[0].Content, manifest)
	publish := func(commit, content string) {
		mu.Lock()
		defer mu.Unlock()
		files["/2.0/repositories/{"+workspaceID+"}/{"+repositoryID+"}/src/"+commit+"/"+configuration.Bundle.ManifestPath] = content
		head = commit
	}
	initial := strings.Repeat("1", 40)
	publish(initial, manifest)
	path := "/api/v1/factories/" + factory.ID.String() + "/configuration/source"
	api.call(http.MethodPut, path, map[string]any{"provider": "bitbucket", "repository": "acme/config", "branch": "release/config", "manifest_path": configuration.Bundle.ManifestPath, "line_id": line.ID.String()}, http.StatusOK)
	source, err := models.FindFactoryConfigurationSource(db, resources.Organization.ID, factory.ID)
	require.NoError(t, err)
	hook, err := models.FindFactoryConfigurationSyncWebhook(db, source)
	require.NoError(t, err)
	require.Equal(t, models.WebhookStatePending, api.source(factory.ID.String()).WebhookStatus)
	workerContext, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		workers.NewFactoryConfigurationSyncWorker(factoryactions.IntakeDependencies{Registry: resources.Registry, Encryptor: resources.Encryptor, AuthService: resources.AuthService}).Start(workerContext)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("configuration worker did not stop")
		}
	})
	api.waitFor([]string{factory.ID.String()}, initial, "successful")
	current, err := models.FindFactory(db, resources.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, "After sync", current.Name)
	// Failed delivery setup must leave manual sync usable.
	require.NoError(t, hook.Fail(db, "Forge subscription setup failed"))
	manual := strings.Repeat("2", 40)
	publish(manual, manifest)
	api.call(http.MethodPost, path+":sync", nil, http.StatusOK)
	api.waitFor([]string{factory.ID.String()}, manual, "successful")
	require.Equal(t, models.FactoryConfigurationSyncTriggerManual, api.source(factory.ID.String()).LatestAttempt.Trigger)
	integration, err := models.FindIntegrationInTransaction(db, source.OrganizationID, source.IntegrationID)
	require.NoError(t, err)
	metadata, err := (&bitbucket.BitbucketWebhookHandler{}).Setup(core.WebhookHandlerContext{
		HTTP:        &http.Client{Timeout: time.Minute},
		Integration: workercontexts.NewIntegrationContext(db, nil, integration, resources.Encryptor, resources.Registry, nil),
		Webhook:     workercontexts.NewWebhookContext(db, hook, resources.Encryptor, "http://localhost"),
	})
	require.NoError(t, err)
	require.NoError(t, hook.ReadyWithMetadata(db, metadata))
	post := func(installation, workspace, repository, branch, commit, timestamp string, closed bool, mainbranch *bool) int {
		body, err := json.Marshal(map[string]any{"eventType": "avi:bitbucket:push:repository", "timestamp": timestamp, "workspace": map[string]string{"uuid": workspace}, "repository": map[string]string{"uuid": repository}, "push": map[string]any{"ref": branch, "after": commit, "closed": closed, "mainbranch": mainbranch}})
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPost, "/api/v1/bitbucket/forge/events", strings.NewReader(string(body)))
		request.Header.Set("Authorization", "Bearer "+signForgeInvocation(t, privateKey, installation, workspaceID))
		request.Header.Set("x-forge-oauth-system", signForgeSystemToken(t, time.Now().Add(time.Hour)))
		response := httptest.NewRecorder()
		server.HandleBitbucketForgeEvent(response, request)
		return response.Code
	}
	branchPush := false
	commit := strings.Repeat("a", 40)
	timestamp := time.Now().UTC().Format(time.RFC3339Nano)
	assertIdle := func() {
		current, err := models.FindFactoryConfigurationSource(db, resources.Organization.ID, factory.ID)
		require.NoError(t, err)
		require.Nil(t, current.RunAt)
		require.Equal(t, models.FactoryConfigurationSyncStatusSuccessful, current.Status)
	}
	for _, tc := range []struct {
		installation, workspace, repository, branch string
		closed                                      bool
		mainbranch                                  *bool
	}{
		{installationID, workspaceID, repositoryID, "other", false, &branchPush},
		{installationID, workspaceID, repositoryID, "release/config", true, &branchPush},
		{installationID, workspaceID, repositoryID, "release/config", false, nil},
		{uuid.NewString(), workspaceID, repositoryID, "release/config", false, &branchPush},
		{installationID, workspaceID, uuid.NewString(), "release/config", false, &branchPush},
	} {
		require.Equal(t, http.StatusNoContent, post(tc.installation, tc.workspace, tc.repository, tc.branch, commit, timestamp, tc.closed, tc.mainbranch))
		assertIdle()
	}
	require.Equal(t, http.StatusBadRequest, post(installationID, uuid.NewString(), repositoryID, "release/config", commit, timestamp, false, &branchPush))
	manifest = strings.Replace(manifest, "name: After sync", "name: Push applied", 1)
	publish(commit, manifest)
	require.Equal(t, http.StatusNoContent, post(installationID, workspaceID, repositoryID, "release/config", commit, timestamp, false, &branchPush))
	api.waitFor([]string{factory.ID.String()}, commit, "successful")
	require.Equal(t, models.FactoryConfigurationSyncTriggerPush, api.source(factory.ID.String()).LatestAttempt.Trigger)
	previousAttempt := api.source(factory.ID.String()).LatestAttemptId
	require.Equal(t, http.StatusNoContent, post(installationID, workspaceID, repositoryID, "release/config", commit, timestamp, false, &branchPush))
	assertIdle()
	require.Equal(t, previousAttempt, api.source(factory.ID.String()).LatestAttemptId)
	current, err = models.FindFactory(db, resources.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, "Push applied", current.Name)
	invalid := strings.Repeat("b", 40)
	publish(invalid, manifest+"\nunknown: invalid\n")
	require.Equal(t, http.StatusNoContent, post(installationID, workspaceID, repositoryID, "release/config", invalid, time.Now().UTC().Format(time.RFC3339Nano), false, &branchPush))
	api.waitFor([]string{factory.ID.String()}, invalid, "failed")
	require.Equal(t, commit, api.source(factory.ID.String()).SuccessfulCommit)
	require.NotEmpty(t, api.source(factory.ID.String()).Diagnostics)
	current, err = models.FindFactory(db, resources.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, "Push applied", current.Name)
	// Disable and retire the subscription while an HTTP fetch is active.
	publish(strings.Repeat("c", 40), strings.Replace(manifest, "Push applied", "Stale result", 1))
	mu.Lock()
	blocked = make(chan struct{})
	fetching = make(chan struct{}, 1)
	release, started := blocked, fetching
	mu.Unlock()
	api.call(http.MethodPost, path+":sync", nil, http.StatusOK)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start fetching")
	}
	api.call(http.MethodPost, path+":disable", nil, http.StatusOK)
	close(release)
	cancel()
	<-done
	_, err = models.FindFactoryConfigurationSyncWebhook(db, source)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.False(t, api.source(factory.ID.String()).Enabled)
	current, err = models.FindFactory(db, resources.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, "Push applied", current.Name)
}

type configurationSyncBitbucketTransport struct {
	destination *url.URL
	base        http.RoundTripper
}

func (t configurationSyncBitbucketTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Host != "api.bitbucket.org" {
		return t.base.RoundTrip(request)
	}
	forwarded := request.Clone(request.Context())
	forwarded.URL.Scheme = t.destination.Scheme
	forwarded.URL.Host = t.destination.Host
	return t.base.RoundTrip(forwarded)
}
