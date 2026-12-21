package contexts

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/pricebook"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestAutomationPortableAndLegacyBillingMatchAcrossSources(t *testing.T) {
	for _, source := range []struct {
		name, component, provider, app, portable, native, funding string
	}{
		{"hosted OpenRouter", models.SuperPlaneRunnerComponent, "openrouter", "", "gpt-6.2-sol", "openai/gpt-6.2-sol", "hosted"},
		{"BYOK OpenAI", "runnerCodex", "openai", "openai", "gpt-6.2-sol", "gpt-6.2-sol", "byok"},
		{"BYOK OpenRouter", "runnerOpenRouter", "openrouter", "openrouter", "gpt-6.2-sol", "openai/gpt-6.2-sol", "byok"},
		{"BYOK Anthropic", "runnerClaudeCode", "anthropic", "claude", "claude-sonnet-4-6", "claude-sonnet-4-6", "byok"},
		{"Codex subscription", "runnerCodex", "openai", "", "gpt-6.2-sol", "gpt-6.2-sol", "subscription"},
	} {
		t.Run(source.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			markup := 2_000
			require.NoError(t, billingmodels.UpsertOrganizationLLMMarkup(db, r.Organization.ID, &markup))
			pricebook.Replace(pricebook.Book{Version: "portable-billing", ExactRates: []pricebook.ExactRate{{
				Provider: source.provider, ModelID: source.native,
				Rate: pricebook.Rate{Input: 100, Output: 200, CacheRead: 10, CacheWrite: 100, Reasoning: 200},
			}}})
			t.Cleanup(pricebook.Reset)
			credentials := map[string]any{"source": "subscription"}
			switch source.funding {
			case models.UsageFundingSourceHosted:
				_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
					Provider: source.provider, Enabled: true, APIKey: []byte("encrypted"), ManagementKey: []byte("encrypted"),
					AllowedModels: []string{source.native},
				})
				require.NoError(t, err)
				_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
					DefaultHostedProvider: &source.provider, DefaultHostedModel: &source.native,
				})
				require.NoError(t, err)
				t.Cleanup(func() {
					cleanup := db.WithContext(context.Background())
					_, err := models.UpdateInstallationLLMSettings(cleanup, models.InstallationLLMSettings{})
					require.NoError(t, err)
					require.NoError(t, cleanup.Where("provider = ?", source.provider).Delete(&models.HostedLLMProvider{}).Error)
				})
				credentials = map[string]any{"source": "hosted"}
			case models.UsageFundingSourceSubscription:
				connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
				require.NoError(t, err)
				require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: source.native}}, time.Now()))
				require.NoError(t, db.Model(connection).Updates(map[string]any{
					"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle"),
				}).Error)
			default:
				require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
				integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, source.app, support.RandomName(source.app), map[string]any{})
				require.NoError(t, err)
				require.NoError(t, db.Model(integration).Update("state", models.IntegrationStateReady).Error)
				_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, source.provider, []string{source.native})
				require.NoError(t, err)
				credentials = map[string]any{"source": "integration", "integration": map[string]any{"name": integration.InstallationName}}
			}
			_, _, run := setupRunnerAppExecution(t, r, factory.ID, source.component)
			for _, pricing := range []struct {
				name, versionSuffix, reportedModel string
				reportedCost                       float64
				providerCost                       int64
			}{
				{"price book", "", "", 0, 150},
				{"provider reported", "+provider", "", 2.5, 2_500_000},
				{"runner result precedence", "+provider", source.native + "-observed", 2.5, 3_500_000},
			} {
				t.Run(pricing.name, func(t *testing.T) {
					var baseline models.WorkspaceUsageEvent
					for index, requested := range []string{source.portable, source.provider + "::" + source.native, "hosted::" + source.provider + "::" + source.native} {
						config := map[string]any{"credentials": credentials}
						route, err := models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, r.User, source.component, config, requested)
						require.NoError(t, err)
						config["model"] = route.Model
						execution := &models.CanvasNodeExecution{ID: uuid.New(), RunID: run.ID, NodeID: "agent"}
						usage := map[string]any{"input_tokens": 100, "output_tokens": 20, "cache_read_input_tokens": 10, "cache_creation_input_tokens": 5, "reasoning_tokens": 2}
						wantModel := source.native
						if pricing.reportedModel != "" {
							usage["model"], usage["cost_usd"] = pricing.reportedModel, 3.5
							wantModel = pricing.reportedModel
						}
						result, err := json.Marshal(map[string]any{
							"usage":          usage,
							"total_cost_usd": pricing.reportedCost,
						})
						require.NoError(t, err)
						record, ok := runner.ParseRunnerLLMUsage(route.Provider, config, result)
						require.True(t, ok)
						require.NoError(t, NewUsageContext(r.Organization.ID, execution).Record(record))
						var entry models.WorkspaceUsageEvent
						require.NoError(t, db.Where("node_execution_id = ?", execution.ID).Take(&entry).Error)
						assert.Equal(t, source.provider, entry.Provider)
						assert.Equal(t, wantModel, entry.Model)
						assert.Equal(t, source.funding, entry.FundingSource)
						assert.EqualValues(t, 100, entry.InputTokens)
						assert.EqualValues(t, 20, entry.OutputTokens)
						assert.EqualValues(t, 10, entry.CacheReadTokens)
						assert.EqualValues(t, 5, entry.CacheWriteTokens)
						assert.EqualValues(t, 2, entry.ReasoningTokens)
						assert.EqualValues(t, 137, entry.TotalTokens)
						cost, suffix := pricing.providerCost, pricing.versionSuffix
						if source.funding == models.UsageFundingSourceSubscription {
							cost, suffix = 0, "+subscription"
						}
						assert.Equal(t, cost, entry.ProviderCostMicros)
						billedCost := cost
						if source.funding == models.UsageFundingSourceHosted {
							billedCost = cost * 12 / 10
						}
						assert.Equal(t, billedCost, entry.CostMicros)
						assert.Equal(t, "portable-billing"+suffix, entry.PriceBookVersion)
						entry.ID, entry.NodeExecutionID = uuid.Nil, uuid.Nil
						entry.IdempotencyKey = ""
						entry.OccurredAt, entry.CreatedAt = time.Time{}, time.Time{}
						if index == 0 {
							baseline = entry
							continue
						}
						assert.Equal(t, baseline, entry, "YAML spelling must not change accounting")
					}
				})
			}
		})
	}
}
