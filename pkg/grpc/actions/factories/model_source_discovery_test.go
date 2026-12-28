package factories

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

type modelSourceQueryCountKey struct{}

func TestListModelSourcesHidesGrokBuildConnectionForIneligibleMember(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.SetHostedDefaultModel(t, "")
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

	var catalogCalls atomic.Int32
	catalog := []core.IntegrationResource{{Type: "model", ID: "text-embedding-3-large"}}
	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(string, core.ListResourcesContext) ([]core.IntegrationResource, error) {
			catalogCalls.Add(1)
			return catalog, nil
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
}

func TestListModelSourcesDropsEligibilityWhenTheCheckedKeyIsRemoved(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	for _, tc := range []struct {
		name, status string
		alternate    bool
	}{
		{"last key removed", sourceDisconnected, false},
		{"unchecked key remains", sourceConnected, true},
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
					require.Equal(t, creationIneligible, source.GetWorkspaceCreation())
					return
				}
			}
			t.Fatal("missing OpenAI model source")
		})
	}
}

func TestListModelSourcesReadsEachSubscriptionConnectionOnce(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	org := r.Organization.ID
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	support.SetHostedDefaultModel(t, "")
	support.AssignOpenSystemTrial(t, org)

	draft, err := models.CreateFactory(db, org, "New workspace", "", "")
	require.NoError(t, err)
	require.NoError(t, draft.SetInitialOnboardingAttempt(db, uuid.New()))
	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, org, draft.ID, models.UsageProviderOpenAI, models.UsageFundingSourceSubscription, []string{}, &inherit)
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

	var codexReads, claudeReads atomic.Int32
	const callback = "test:model_source_connection_reads"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Context.Value(modelSourceQueryCountKey{}) != true {
			return
		}
		switch tx.Statement.Table {
		case codex.TableName():
			codexReads.Add(1)
		case (models.FactoryClaudeConnection{}).TableName():
			claudeReads.Add(1)
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })

	response, err := ListModelSources(context.WithValue(ctx, modelSourceQueryCountKey{}, true), onboardingDeps(r), org.String())
	require.NoError(t, err)
	require.EqualValues(t, 1, codexReads.Load(), "Codex connection reads")
	require.EqualValues(t, 1, claudeReads.Load(), "Claude connection reads")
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
