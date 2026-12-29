package factories

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type modelSourceQueryCountKey struct{}

func TestListModelSourcesHidesGrokBuildConnectionForIneligibleMember(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.SetHostedDefaultModel(t, "")
	support.AssignOpenSystemTrial(t, org)
	connectCursorForTest(t, db, org, r.User, cursor.Model{ID: "grok", Default: true})
	connectClaudeForTest(t, db, org, r.User)

	connectionStatuses := func(ctx context.Context) map[string]string {
		t.Helper()
		response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
		require.NoError(t, err)
		statuses := make(map[string]string, len(response.GetSources()))
		for _, source := range response.GetSources() {
			statuses[source.GetId()] = source.GetConnectionStatus()
		}
		return statuses
	}
	require.Equal(t, sourceConnected, connectionStatuses(ctx)[modelSourceCursorSubscription])
	response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
	require.NoError(t, err)
	require.Contains(t, findDiscoveredModelSource(t, response, modelSourceCursorSubscription).GetReason(), "your connection")

	for _, redacted := range []metadata.MD{
		metadata.Pairs("x-user-id", r.User.String(), authentication.TokenScopesMetadataKey, `["factories:read"]`),
		metadata.Pairs("x-user-id", r.User.String(), authentication.SupportSessionMetadataKey, "true"),
	} {
		require.Equal(t, sourceUnknown, connectionStatuses(metadata.NewIncomingContext(ctx, redacted))[modelSourceCursorSubscription])
	}

	require.NoError(t, r.Account.Block(db, time.Now()))
	statuses := connectionStatuses(ctx)
	require.Equal(t, sourceUnknown, statuses[modelSourceCursorSubscription])
	require.Equal(t, sourceConnected, statuses[modelSourceClaudeSubscription])
}

func TestListModelSourcesSkipsCatalogsWhenCreationIsBlocked(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	ctx := onboardingContext(r)
	org := r.Organization.ID
	support.SetHostedDefaultModel(t, "")
	createReadyOnboardingIntegration(t, org, "openai")
	support.AssignOpenSystemTrial(t, org)
	db := database.DB(ctx)
	require.NoError(t, db.Model(&billingmodels.OrganizationBillingPlan{}).
		Where("organization_id = ?", org).
		Update("trial_ends_at", time.Now().Add(-time.Hour)).Error)

	var catalogCalls atomic.Int32
	catalog := []core.IntegrationResource{{Type: "model", ID: "text-embedding-3-large"}}
	var catalogErr error
	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(string, core.ListResourcesContext) ([]core.IntegrationResource, error) {
			catalogCalls.Add(1)
			return catalog, catalogErr
		},
	})
	deps := onboardingDeps(r)
	scoped := metadata.NewIncomingContext(t.Context(), metadata.Pairs(
		"x-user-id", r.User.String(),
		authentication.TokenScopesMetadataKey, `["factories:read","integrations:read"]`,
	))
	for _, blocked := range []struct {
		name, reason string
		ctx          context.Context
	}{
		{"permissions", "credential does not allow workspace creation", scoped},
		{"billing", "/organization/billing", ctx},
	} {
		t.Run(blocked.name, func(t *testing.T) {
			before := catalogCalls.Load()
			response, err := ListModelSources(blocked.ctx, deps, org.String())
			require.NoError(t, err)
			require.Equal(t, before, catalogCalls.Load(), "provider catalog calls")
			require.Empty(t, response.GetDefaultSource())
			for _, source := range response.GetSources() {
				if source.GetId() == modelSourceOpenAI {
					require.Equal(t, sourceConnected, source.GetConnectionStatus())
					require.Equal(t, creationIneligible, source.GetWorkspaceCreation())
					require.Contains(t, source.GetReason(), blocked.reason)
					return
				}
			}
			t.Fatal("missing OpenAI model source")
		})
	}

	stored, err := billingmodels.FindOrganizationBillingPlan(db, org)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Equal(t, billingmodels.BillingPlanTrial, stored.Plan)

	support.AssignOpenSystemTrial(t, org)
	before := catalogCalls.Load()
	response, err := ListModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, before+1, catalogCalls.Load(), "provider catalog calls")
	require.Empty(t, response.GetDefaultSource())

	catalog[0].ID = "gpt-5"
	response, err = ListModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, modelSourceOpenAI, response.GetDefaultSource())

	for _, result := range []struct {
		name, state string
		err         error
	}{
		{name: "timeout", state: sourceUnknown, err: context.DeadlineExceeded},
		{name: "rate limited", state: sourceUnknown, err: core.NewProviderAPIError(http.StatusTooManyRequests, "rate limited", nil)},
		{name: "truncated response", state: sourceUnknown, err: io.ErrUnexpectedEOF},
		{name: "outage", state: sourceUnknown, err: core.NewProviderAPIError(http.StatusServiceUnavailable, "unavailable", nil)},
		{name: "invalid key", state: creationIneligible, err: core.NewProviderAPIError(http.StatusUnauthorized, "invalid key", nil)},
	} {
		t.Run(result.name, func(t *testing.T) {
			catalogErr = result.err
			response, err := ListModelSources(ctx, deps, org.String())
			require.NoError(t, err)
			require.Empty(t, response.GetDefaultSource())
			source := findDiscoveredModelSource(t, response, modelSourceOpenAI)
			require.Equal(t, sourceConnected, source.GetConnectionStatus())
			require.Equal(t, result.state, source.GetWorkspaceCreation())
			if result.state == sourceUnknown {
				require.NotEmpty(t, response.GetDefaultSourceUnavailableReason())
			}
		})
	}
}

func TestListModelSourcesKeepsNewlyConnectedCatalogUnknown(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	ctx := onboardingContext(r)
	org := r.Organization.ID
	support.SetHostedDefaultModel(t, "")
	support.AssignOpenSystemTrial(t, org)
	createReadyOnboardingIntegration(t, org, "openai")
	duringCatalog := atomic.Bool{}
	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(_ string, _ core.ListResourcesContext) ([]core.IntegrationResource, error) {
			if duringCatalog.CompareAndSwap(false, true) {
				id := uuid.New()
				_, err := models.CreateIntegration(id, org, "openrouter", "New provider", nil)
				if err != nil {
					return nil, err
				}
				err = database.DB(ctx).Model(&models.Integration{}).Where("id = ?", id).Update("state", models.IntegrationStateReady).Error
				if err != nil {
					return nil, err
				}
			}
			return []core.IntegrationResource{{ID: "gpt-5"}}, nil
		},
	})
	response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
	require.NoError(t, err)
	source := findDiscoveredModelSource(t, response, modelSourceOpenRouter)
	require.Equal(t, sourceConnected, source.GetConnectionStatus())
	require.Equal(t, sourceUnknown, source.GetWorkspaceCreation())
	require.Empty(t, response.GetDefaultSource())
	require.NotEmpty(t, response.GetDefaultSourceUnavailableReason())
}

func TestListModelSourcesDropsEligibilityWhenTheCheckedKeyIsRemoved(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	for _, tc := range []struct {
		name, status, eligibility string
		alternate                 bool
	}{
		{"last key removed", sourceDisconnected, creationIneligible, false},
		{"unchecked key remains", sourceConnected, sourceUnknown, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			ctx := onboardingContext(r)
			org := r.Organization.ID
			db := database.DB(ctx)
			support.SetHostedDefaultModel(t, "")
			support.AssignOpenSystemTrial(t, org)
			key := createReadyOnboardingIntegration(t, org, "openai")
			if tc.alternate {
				createReadyOnboardingIntegration(t, org, "openai")
				require.NoError(t, db.Model(&models.Integration{}).Where("id = ?", key).Update("created_at", time.Now().Add(-time.Minute)).Error)
			}
			r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
				ListResources: func(_ string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
					var err error
					if ctx.Integration.ID().String() == key {
						err = db.Delete(&models.Integration{}, "id = ?", key).Error
					}
					return []core.IntegrationResource{{Type: "model", ID: "gpt-5"}}, err
				},
			})
			response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
			require.NoError(t, err)
			require.Empty(t, response.GetDefaultSource())
			for _, source := range response.GetSources() {
				if source.GetId() == modelSourceOpenAI {
					require.Equal(t, tc.status, source.GetConnectionStatus())
					require.Equal(t, tc.eligibility, source.GetWorkspaceCreation())
					return
				}
			}
			t.Fatal("missing OpenAI model source")
		})
	}
}

func TestListModelSourcesDropsEligibilityWhenTheCheckedKeyRotates(t *testing.T) {
	for _, tc := range []struct {
		name         string
		rejectOldKey bool
	}{{name: "usable key"}, {name: "rejected key", rejectOldKey: true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(billing.BillingEnabledEnv, "yes")
			r := support.Setup(t)
			ctx := onboardingContext(r)
			org := r.Organization.ID
			db := database.DB(ctx)
			support.SetHostedDefaultModel(t, "")
			support.AssignOpenSystemTrial(t, org)
			key := uuid.MustParse(createReadyOnboardingIntegration(t, org, "openai"))
			integration, err := models.FindIntegrationInTransaction(db, org, key)
			require.NoError(t, err)
			secrets := contexts.NewIntegrationSecretStorage(db, r.Encryptor, integration)
			const secretName, oldKey, newKey = "apiKey", "original-test-key", "rotated-test-key"
			require.NoError(t, secrets.Create(core.IntegrationSecretDefinition{Name: secretName, Value: oldKey}))
			r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
				ListResources: func(_ string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
					value, err := ctx.Integration.Secrets().Get(secretName)
					if err != nil {
						return nil, err
					}
					if value == oldKey {
						// Change the secret in place after the catalog reads it.
						err = secrets.Update(secretName, newKey)
						if err == nil && tc.rejectOldKey {
							return nil, core.NewProviderAPIError(http.StatusUnauthorized, "invalid key", nil)
						}
					}
					return []core.IntegrationResource{{Type: "model", ID: "gpt-5"}}, err
				},
			})

			deps := onboardingDeps(r)
			response, err := ListModelSources(ctx, deps, org.String())
			require.NoError(t, err)
			source := findDiscoveredModelSource(t, response, modelSourceOpenAI)
			require.Equal(t, sourceConnected, source.GetConnectionStatus())
			require.Equal(t, sourceUnknown, source.GetWorkspaceCreation())
			require.NotEmpty(t, response.GetDefaultSourceUnavailableReason())
			require.Empty(t, response.GetDefaultSource())

			response, err = ListModelSources(ctx, deps, org.String())
			require.NoError(t, err)
			require.Equal(t, creationEligible, findDiscoveredModelSource(t, response, modelSourceOpenAI).GetWorkspaceCreation())
			require.Equal(t, modelSourceOpenAI, response.GetDefaultSource())
		})
	}
}

func TestListModelSourcesReusesConnectionAndDraftPolicyReads(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	org := r.Organization.ID
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	support.SetHostedDefaultModel(t, "")
	support.AssignOpenSystemTrial(t, org)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureOrganizationBYOK))
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureOrganizationBYOKCustomProvider))

	draft, err := models.CreateFactory(db, org, "New workspace", "", "")
	require.NoError(t, err)
	require.NoError(t, draft.SetInitialOnboardingAttempt(db, uuid.New()))
	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, org, draft.ID, models.UsageProviderOpenAI, models.UsageFundingSourceSubscription, []string{}, &inherit)
	require.NoError(t, err)
	_, err = models.UpsertFactoryLLMModelAllowlist(db, org, draft.ID, models.UsageProviderOpenAI, models.UsageFundingSourceBYOK, []string{}, &inherit)
	require.NoError(t, err)

	now := time.Now()
	codex, err := models.CreateCodexConnection(db, org, r.User, now)
	require.NoError(t, err)
	require.NoError(t, db.Model(codex).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1,
		"bundle_ciphertext": []byte("test-bundle"),
	}).Error)
	require.NoError(t, codex.StoreUsage(db, nil, []models.CodexModel{{Model: "gpt-5"}}, now))
	connectClaudeForTest(t, db, org, r.User)
	deps := onboardingDeps(r)
	for _, app := range []string{"claude", "openrouter"} {
		createReadyOnboardingIntegration(t, org, app)
		deps.Registry.Integrations[app] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			ListResources: func(_ string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
				_, err := ctx.Integration.GetSecrets()
				return nil, err
			},
		})
	}

	var codexReads, claudeReads, byokPolicyReads, memberReads, planReads, grantReads, secretReads, orgPolicyReads atomic.Int32
	const callback = "test:model_source_connection_reads"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Context.Value(modelSourceQueryCountKey{}) != true {
			return
		}
		switch tx.Statement.Table {
		case "users":
			memberReads.Add(1)
		case "casbin_rule":
			orgPolicyReads.Add(1)
		case (billingmodels.OrganizationBillingPlan{}).TableName():
			planReads.Add(1)
		case "organization_feature_grants":
			grantReads.Add(1)
		case "app_installation_secrets":
			secretReads.Add(1)
		case codex.TableName():
			codexReads.Add(1)
		case (models.FactoryClaudeConnection{}).TableName():
			claudeReads.Add(1)
		case (models.FactoryLLMModelAllowlist{}).TableName():
			if slices.Contains(tx.Statement.Vars, any(models.UsageFundingSourceBYOK)) {
				byokPolicyReads.Add(1)
			}
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })

	response, err := ListModelSources(context.WithValue(ctx, modelSourceQueryCountKey{}, true), deps, org.String())
	require.NoError(t, err)
	require.EqualValues(t, 1, codexReads.Load(), "Codex connection reads")
	require.EqualValues(t, 1, claudeReads.Load(), "Claude connection reads")
	require.EqualValues(t, 1, byokPolicyReads.Load(), "draft BYOK policy reads")
	require.EqualValues(t, 1, memberReads.Load(), "membership reads")
	require.EqualValues(t, 1, planReads.Load(), "billing plan reads")
	require.EqualValues(t, 1, grantReads.Load(), "feature grant reads")
	require.EqualValues(t, 1, secretReads.Load(), "provider secret reads")
	require.EqualValues(t, 2, orgPolicyReads.Load(), "organization policy and grouping rules are each read once")
	require.Contains(t, findDiscoveredModelSource(t, response, modelSourceOpenAI).GetReason(), "allow an agent model")
	require.Equal(t, modelSourceClaudeSubscription, response.GetDefaultSource())
	for _, source := range response.GetSources() {
		if source.GetId() == modelSourceSubscription || source.GetId() == modelSourceClaudeSubscription {
			require.Equal(t, "connected", source.GetConnectionStatus(), source.GetId())
		}
	}
}

func TestListModelSourcesSeparatesConnectionsFromWorkspaceCreation(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	deps := onboardingDeps(r)
	upsertHostedOnboardingProvider(t, db)
	t.Run("billing blocks creation", func(t *testing.T) {
		response, err := ListModelSources(ctx, deps, org.String())
		require.NoError(t, err)
		require.Empty(t, response.GetDefaultSource())
		for _, source := range response.GetSources() {
			if source.GetId() == "hosted" {
				require.Equal(t, "ineligible", source.GetWorkspaceCreation())
				require.Contains(t, source.GetReason(), "/organization/billing")
				return
			}
		}
		t.Fatal("missing hosted model source")
	})
	support.AssignOpenSystemTrial(t, org)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	connectCursorForTest(t, db, org, r.User, cursor.Model{ID: "grok", Default: true})
	other := support.CreateUser(t, r, org)
	connectClaudeForTest(t, db, org, other.ID)
	connection, err := models.CreateCodexConnection(db, org, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1,
		"bundle_ciphertext": []byte("private-codex-bundle"), "account_label": "private-codex-account",
	}).Error)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "subscription-model"}}, time.Now()))

	response, err := ListModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, "hosted", response.GetDefaultSource())
	for _, want := range []struct{ id, connection, creation string }{
		{"hosted", "not_applicable", "eligible"},
		{"subscription", "connected", "ineligible"},
		{"cursor-subscription", "connected", "ineligible"},
		{"claude-subscription", "disconnected", "ineligible"},
	} {
		t.Run(want.id, func(t *testing.T) {
			for _, source := range response.GetSources() {
				if source.GetId() == want.id {
					require.Equal(t, want.connection, source.GetConnectionStatus())
					require.Equal(t, want.creation, source.GetWorkspaceCreation())
					if want.creation == "ineligible" {
						require.NotEmpty(t, source.GetReason())
					}
					if want.id == modelSourceClaudeSubscription || want.id == modelSourceCursorSubscription {
						require.Contains(t, source.GetReason(), "hosted default")
					}
					return
				}
			}
			t.Fatalf("missing model source %s", want.id)
		})
	}
	payload, err := protojson.Marshal(response)
	require.NoError(t, err)
	require.NotContains(t, string(payload), "private-codex-account")
	require.NotContains(t, string(payload), other.ID.String())
	require.NotContains(t, string(payload), connection.ID.String())

	scoped := metadata.NewIncomingContext(ctx, metadata.Pairs("x-user-id", r.User.String(), authentication.TokenScopesMetadataKey, `["factories:read"]`))
	response, err = ListModelSources(scoped, deps, org.String())
	require.NoError(t, err)
	require.Empty(t, response.GetDefaultSource())
	for _, source := range response.GetSources() {
		if source.GetId() == "subscription" || source.GetId() == "cursor-subscription" {
			require.Equal(t, "unknown", source.GetConnectionStatus())
		}
		if source.GetId() == "hosted" {
			require.Equal(t, "ineligible", source.GetWorkspaceCreation())
		}
	}
}

func TestListModelSourcesHidesProviderReadinessWithoutIntegrationRead(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	org := r.Organization.ID
	operator := support.CreateUser(t, r, org)
	operatorContext := authentication.SetUserIdInMetadata(t.Context(), operator.ID.String())
	creatorContext := metadata.NewIncomingContext(t.Context(), metadata.Pairs(
		"x-user-id", r.User.String(),
		authentication.TokenScopesMetadataKey, `["factories:read","factories:create","factories:update"]`,
	))
	deps := onboardingDeps(r)
	support.SetHostedDefaultModel(t, "")
	support.AssignOpenSystemTrial(t, org)
	stubProviderModels(deps.Registry, "openai", []string{"gpt-5"})

	before, err := ListModelSources(operatorContext, deps, org.String())
	require.NoError(t, err)
	creatorBefore, err := ListModelSources(creatorContext, deps, org.String())
	require.NoError(t, err)
	createReadyOnboardingIntegration(t, org, "openai")
	after, err := ListModelSources(operatorContext, deps, org.String())
	require.NoError(t, err)
	require.True(t, proto.Equal(before, after), "provider readiness changed the operator response")
	creatorAfter, err := ListModelSources(creatorContext, deps, org.String())
	require.NoError(t, err)
	require.True(t, proto.Equal(creatorBefore, creatorAfter), "provider readiness changed the scoped creator response")
	require.Empty(t, creatorAfter.GetDefaultSource())
	require.Contains(t, creatorAfter.GetDefaultSourceUnavailableReason(), "permission")

	admin, err := ListModelSources(onboardingContext(r), deps, org.String())
	require.NoError(t, err)
	require.Equal(t, "openai", admin.GetDefaultSource())
	for _, source := range after.GetSources() {
		if source.GetId() == "openai" {
			require.Equal(t, "unknown", source.GetConnectionStatus())
			require.Equal(t, "ineligible", source.GetWorkspaceCreation())
			require.Contains(t, source.GetReason(), "permission is required")
			return
		}
	}
	t.Fatal("missing OpenAI model source")
}

func TestListModelSourcesRequiresIntegrationReadForProviderStatus(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	org := r.Organization.ID
	operator := support.CreateUser(t, r, org)
	deps := onboardingDeps(r)
	stubProviderModels(deps.Registry, "openai", []string{"gpt-5"})
	createReadyOnboardingIntegration(t, org, "openai")
	db := database.DB(t.Context())
	for _, app := range []string{"openai", "claude"} {
		key := models.NewIntegration(uuid.New(), org, app, support.RandomName(app), map[string]any{})
		require.NoError(t, db.Create(key).Error)
	}
	support.AssignOpenSystemTrial(t, org)

	for _, provider := range []struct {
		name   string
		hosted bool
	}{
		{"enabled provider", false},
		{"disabled provider", true},
	} {
		t.Run(provider.name, func(t *testing.T) {
			if provider.hosted {
				upsertHostedOnboardingProvider(t, database.DB(t.Context()))
			} else {
				support.SetHostedDefaultModel(t, "")
			}
			for _, caller := range []struct {
				name, member, scopes string
				canReadIntegrations  bool
			}{
				{"admin session", r.User.String(), "", true},
				{"workspace read scope only", r.User.String(), `["factories:read"]`, false},
				{"admin with integration read scope", r.User.String(), `["factories:read","integrations:read"]`, true},
				{"operator with integration read scope", operator.ID.String(), `["factories:read","integrations:read"]`, false},
			} {
				t.Run(caller.name, func(t *testing.T) {
					md := metadata.Pairs("x-user-id", caller.member)
					if caller.scopes != "" {
						md.Set(authentication.TokenScopesMetadataKey, caller.scopes)
					}
					ctx := metadata.NewIncomingContext(t.Context(), md)
					response, err := ListModelSources(ctx, deps, org.String())
					require.NoError(t, err)
					connections := map[string]string{
						"anthropic":  "unknown",
						"openai":     "unknown",
						"openrouter": "unknown",
					}
					if caller.canReadIntegrations {
						connections["openai"] = "connected"
						connections["openrouter"] = "disconnected"
					}
					for _, source := range response.GetSources() {
						connection, providerListed := connections[source.GetId()]
						if !providerListed {
							continue
						}
						require.Equal(t, connection, source.GetConnectionStatus(), source.GetId())
						if provider.hosted {
							require.Equal(t, "ineligible", source.GetWorkspaceCreation())
							require.Contains(t, source.GetReason(), "not enabled")
						}
						delete(connections, source.GetId())
					}
					require.Empty(t, connections, "missing provider model sources")
				})
			}
		})
	}
}

func TestListModelSourcesReportsBillingOutcomesWithoutHidingConnections(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	upsertHostedOnboardingProvider(t, db)
	connectClaudeForTest(t, db, org, r.User)
	plan := billingmodels.BillingPlan{
		Key: "discovery_" + uuid.NewString()[:8], Name: "Card required", Category: "paid",
		Visibility: "private", CreditFrequency: "none", CreditExpiration: "never",
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err := billingmodels.SetAdminOrganizationPlan(db, org, plan.Key, nil)
	require.NoError(t, err)
	plan.RequirePaymentMethod = true
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	t.Setenv("POLAR_ACCESS_TOKEN", "test")
	const privateProviderBody = "test-provider-response-that-must-not-be-logged"
	logger := log.StandardLogger()
	hooks := logger.ReplaceHooks(make(log.LevelHooks))
	hook := logtest.NewGlobal()
	t.Cleanup(func() { logger.ReplaceHooks(hooks) })

	t.Run("plan read unavailable", func(t *testing.T) {
		require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureOrganizationBYOK))
		const queryCallback = "test:discovery_plan_read_failure"
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register(queryCallback, func(tx *gorm.DB) {
			if tx.Statement.Context.Value(modelSourceQueryCountKey{}) == true &&
				tx.Statement.Table == (billingmodels.OrganizationBillingPlan{}).TableName() {
				_ = tx.AddError(errors.New("cannot read billing plan"))
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(queryCallback)) })

		response, err := ListModelSources(context.WithValue(ctx, modelSourceQueryCountKey{}, true), onboardingDeps(r), org.String())
		require.NoError(t, err)
		require.Contains(t, response.GetDefaultSourceUnavailableReason(), "could not verify billing")
		require.Equal(t, sourceConnected, findDiscoveredModelSource(t, response, modelSourceClaudeSubscription).GetConnectionStatus())
		require.Equal(t, sourceUnknown, findDiscoveredModelSource(t, response, modelSourceOpenAI).GetWorkspaceCreation())
	})

	for _, tc := range []struct {
		name, creation, reason string
		status                 int
	}{
		{"payment provider unavailable", "unknown", "could not verify billing", http.StatusServiceUnavailable},
		{"payment method missing", "ineligible", "Add a payment method", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				if tc.status != http.StatusOK {
					_, _ = fmt.Fprintf(w, `{"error":%q}`, privateProviderBody)
					return
				}
				_, _ = w.Write([]byte(`{"items":[],"pagination":{"max_page":1}}`))
			}))
			t.Cleanup(server.Close)
			t.Setenv("POLAR_API_BASE_URL", server.URL)

			response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
			require.NoError(t, err)
			require.Empty(t, response.GetDefaultSource())
			hosted := findDiscoveredModelSource(t, response, "hosted")
			require.Equal(t, tc.creation, hosted.GetWorkspaceCreation())
			require.Contains(t, hosted.GetReason(), tc.reason)
			claude := findDiscoveredModelSource(t, response, "claude-subscription")
			require.Equal(t, "connected", claude.GetConnectionStatus())
			require.Equal(t, "ineligible", claude.GetWorkspaceCreation())
		})
	}
	for _, entry := range hook.AllEntries() {
		require.NotContains(t, entry.Message, privateProviderBody)
		require.NotContains(t, fmt.Sprint(entry.Data), privateProviderBody)
	}
}

func TestListModelSourcesReportsStoppedCodexSignInUntilRunnerDeletion(t *testing.T) {
	t.Run("failed sign-in", func(t *testing.T) {
		testStoppedCodexSignIn(t, models.RunnerTaskStateFailed, "disconnected")
	})
	t.Run("canceled sign-in", func(t *testing.T) {
		testStoppedCodexSignIn(t, models.RunnerTaskStateCanceled, "disconnected")
	})
	t.Run("lost runner", func(t *testing.T) {
		testStoppedCodexSignIn(t, models.RunnerTaskStateLost, "reconnect_required")
	})
}

func testStoppedCodexSignIn(t *testing.T, terminalState, statusAfterCleanup string) {
	t.Helper()
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	deps := onboardingDeps(r)
	support.AssignOpenSystemTrial(t, org)
	support.SetHostedDefaultModel(t, "")
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("codex-login")
	require.NoError(t, fleet.Create(db))
	now := time.Now()
	lastSeen := now.Add(-2 * time.Minute)
	runner := &models.Runner{
		ID: uuid.New(), FleetID: fleet.ID, State: models.RunnerStateIdle,
		RunnerVersion: "test", Ephemeral: true, LastSeenAt: &lastSeen,
	}
	require.NoError(t, db.Create(runner).Error)
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: org, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
		QueuedAt: now, PayloadCiphertext: []byte("encrypted"),
	}
	require.NoError(t, db.Create(task).Error)
	connection, err := models.CreateCodexConnection(db, org, r.User, now)
	require.NoError(t, err)
	require.NoError(t, connection.BeginLogin(db, task.ID, now))
	require.NoError(t, task.Reserve(db, runner.ID))
	require.NoError(t, task.Start(db, runner, "test", now))

	discoverCodex := func(t *testing.T) *pb.ModelSourceStatus {
		t.Helper()
		response, err := ListModelSources(ctx, deps, org.String())
		require.NoError(t, err)
		return findDiscoveredModelSource(t, response, "subscription")
	}
	assertHostedCleanup := func(t *testing.T, status, detail string) {
		t.Helper()
		upsertHostedOnboardingProvider(t, db)
		source := discoverCodex(t)
		require.Equal(t, status, source.GetConnectionStatus())
		require.Equal(t, "ineligible", source.GetWorkspaceCreation())
		require.Contains(t, source.GetReason(), detail)
		require.Contains(t, source.GetReason(), "hosted default")
	}
	require.Equal(t, "pending", discoverCodex(t).GetConnectionStatus())

	switch terminalState {
	case models.RunnerTaskStateFailed:
		completed, err := task.Complete(db, runner, "failed", datatypes.JSON([]byte(`{}`)), 1, "Sign-in stopped", false, time.Now())
		require.NoError(t, err)
		require.True(t, completed)
	case models.RunnerTaskStateCanceled:
		require.NoError(t, task.RequestCancel(db, now))
		source := discoverCodex(t)
		require.Equal(t, "canceling", source.GetConnectionStatus())
		require.Contains(t, source.GetReason(), "Wait for cleanup to finish")
		completed, err := task.Complete(db, runner, "canceled", datatypes.JSON([]byte(`{}`)), 1, "Sign-in stopped", true, now)
		require.NoError(t, err)
		require.True(t, completed)
	case models.RunnerTaskStateLost:
		require.NoError(t, connection.StoreBundle(db, task.ID, connection.ReservationGeneration, 1, []byte("test-bundle"), "", false, now))
		t.Run("hosted default while finishing", func(t *testing.T) {
			assertHostedCleanup(t, "finishing", "Codex saved your credentials. Wait for cleanup to finish.")
		})
		lostTask, err := runner.MarkLost(db, now.Add(-time.Minute), time.Now())
		require.NoError(t, err)
		require.NotNil(t, lostTask)
		require.NoError(t, models.MarkCodexConnectionUncertain(db, lostTask.ID, time.Now()))
		t.Run("hosted default while canceling", func(t *testing.T) {
			assertHostedCleanup(t, "canceling", "Wait for cleanup to finish before you try again.")
		})
	}
	source := discoverCodex(t)
	require.Equal(t, "canceling", source.GetConnectionStatus())
	require.Equal(t, "ineligible", source.GetWorkspaceCreation())
	require.Contains(t, source.GetReason(), "Wait for cleanup to finish")
	lease, err := models.FindCodexLoginLease(db, connection.ID)
	require.NoError(t, err)
	require.NotNil(t, lease)

	require.NoError(t, runner.MarkProviderDeleted(db, time.Now()))
	source = discoverCodex(t)
	require.Equal(t, statusAfterCleanup, source.GetConnectionStatus())
	if statusAfterCleanup == "reconnect_required" {
		require.Contains(t, source.GetReason(), "Reconnect your subscription")
	}
}

func TestListModelSourcesWaitsForAllCodexRunLeasesBeforeReconnecting(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	support.SetHostedDefaultModel(t, "")
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("codex-run")
	require.NoError(t, fleet.Create(db))
	now := time.Now()
	connection, err := models.CreateCodexConnection(db, org, r.User, now)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
	}).Error)
	workspace, err := models.CreateFactory(db, org, support.RandomName("workspace"), "", "")
	require.NoError(t, err)
	var tasks [2]models.RunnerTask
	for i := range tasks {
		task := &tasks[i]
		*task = models.RunnerTask{
			ID: uuid.New(), OrganizationID: org, FleetID: fleet.ID,
			Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
			QueuedAt: now, PayloadCiphertext: []byte("encrypted"),
		}
		require.NoError(t, db.Create(task).Error)
		run := support.CreateCodexOwnedRunInWorkspace(t, db, connection, workspace.ID, task.ID)
		_, err := models.ReserveFactoryCodexConnection(db, org, workspace.ID, run, task.ID, now, r.Encryptor)
		require.NoError(t, err)
	}
	require.NoError(t, connection.MarkReconnectRequired(db, now))
	assertReconnectReason := func(want string) {
		t.Helper()
		response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
		require.NoError(t, err)
		source := findDiscoveredModelSource(t, response, "subscription")
		require.Equal(t, "reconnect_required", source.GetConnectionStatus())
		require.Contains(t, source.GetReason(), want)
	}
	for i := range tasks {
		assertReconnectReason("Wait for active Codex runs")
		require.NoError(t, tasks[i].RequestCancel(db, now))
		require.NoError(t, models.ReleaseCodexReservationForTask(db, tasks[i].ID, now))
	}
	assertReconnectReason("Reconnect your subscription")
}

func TestListModelSourcesReportsClaudeSignInLifecycle(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	support.SetHostedDefaultModel(t, "")
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("claude-login")
	require.NoError(t, fleet.Create(db))
	now := time.Now()
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: org, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
		QueuedAt: now, PayloadCiphertext: []byte("encrypted"),
	}
	require.NoError(t, db.Create(task).Error)
	connection, err := models.FindOrCreateClaudeConnection(db, org, r.User, now)
	require.NoError(t, err)
	_, err = connection.BeginLogin(db, task.ID, now)
	require.NoError(t, err)

	assertStatus := func(want string) string {
		t.Helper()
		response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
		require.NoError(t, err)
		claude := findDiscoveredModelSource(t, response, "claude-subscription")
		require.Equal(t, want, claude.GetConnectionStatus())
		return claude.GetReason()
	}
	assertStatus("pending")
	require.NoError(t, db.Model(connection).Update("login_started_at", now.Add(-models.ClaudeLoginTimeout-time.Minute)).Error)
	assertStatus("disconnected")
	require.NoError(t, db.Model(connection).Update("login_started_at", now).Error)
	runner := &models.Runner{
		ID: uuid.New(), FleetID: fleet.ID, State: models.RunnerStateIdle,
		RunnerVersion: "test", Ephemeral: true,
	}
	require.NoError(t, db.Create(runner).Error)
	require.NoError(t, task.Reserve(db, runner.ID))
	require.NoError(t, task.Start(db, runner, "test", now))
	require.NoError(t, connection.RecordAuthorizeURL(db, task.ID, connection.LoginGeneration, 1, "https://example.com", "", now))
	require.NoError(t, connection.SubmitCode(db, []byte("encrypted-code"), now))
	require.NoError(t, task.RequestCancel(db, now))
	require.Contains(t, assertStatus("canceling"), "Wait for cleanup to finish")
	completed, err := task.Complete(db, runner, "canceled", datatypes.JSON([]byte(`{}`)), 1, "Sign-in stopped", true, now)
	require.NoError(t, err)
	require.True(t, completed)
	assertStatus("disconnected")

	_, err = connection.CancelLogin(db, now)
	require.NoError(t, err)
	connectClaudeForTest(t, db, org, r.User)
	connection, err = models.FindClaudeConnection(db, org, r.User)
	require.NoError(t, err)
	_, err = connection.BeginLogin(db, uuid.New(), now)
	require.NoError(t, err)
	assertStatus("connected")
}

func TestListModelSourcesExplainsEmptyProviderPolicy(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	org := r.Organization.ID
	ctx := onboardingContext(r)
	support.SetHostedDefaultModel(t, "")
	support.AssignOpenSystemTrial(t, org)
	_, err := models.UpsertOrganizationBYOKModelAllowlist(database.DB(ctx), org, modelSourceOpenAI, datatypes.JSONSlice[string]{})
	require.NoError(t, err)

	response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
	require.NoError(t, err)
	excluded := findDiscoveredModelSource(t, response, modelSourceOpenAI)
	require.Equal(t, sourceDisconnected, excluded.GetConnectionStatus())
	require.Equal(t, creationIneligible, excluded.GetWorkspaceCreation())
	require.Contains(t, excluded.GetReason(), "administrator")
	available := findDiscoveredModelSource(t, response, modelSourceOpenRouter)
	require.Contains(t, available.GetReason(), "Connect a provider key")
}

func findDiscoveredModelSource(t *testing.T, response *pb.ListModelSourcesResponse, id string) *pb.ModelSourceStatus {
	t.Helper()
	for _, source := range response.GetSources() {
		if source.GetId() == id {
			return source
		}
	}
	t.Fatalf("missing model source %s", id)
	return nil
}
