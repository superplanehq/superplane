package public

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli"
	"github.com/superplanehq/superplane/pkg/cli/commands/spending"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	pb "github.com/superplanehq/superplane/pkg/protos/admin/spending"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
)

const usagePath = "/admin/api/installation/spending/usage"

func TestAdminSpendingGatewayAndCLIRequireCurrentInstallationAdmin(t *testing.T) {
	t.Setenv("SUPERPLANE_INSTALLATION_TYPE", "single-host")
	t.Setenv("FLEET_MANAGER_API_TOKEN", "fleet-manager-token")
	server, r, _ := setupAdminTestServer(t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	admin := spendingPersonalToken(t, r.User)
	operator := support.CreateUser(t, r, r.Organization.ID)
	orgAdmin := support.CreateUser(t, r, r.Organization.ID)
	require.NoError(t, r.AuthService.AssignRole(orgAdmin.ID.String(), models.RoleOrgAdmin, r.Organization.ID.String(), models.DomainTypeOrganization))
	db := database.DB(t.Context())
	key, err := models.CreateAPIKey(db, r.Organization.ID, "Spending test", nil, r.User, nil, nil)
	require.NoError(t, err)
	keyToken, err := crypto.Base64String(64)
	require.NoError(t, err)
	require.NoError(t, key.UpdateTokenHash(db, crypto.HashToken(keyToken)))
	require.NoError(t, r.AuthService.AssignRole(key.ID.String(), models.RoleOrgAdmin, r.Organization.ID.String(), models.DomainTypeOrganization))
	orgResponse := execRequest(server, requestParams{method: http.MethodGet, path: "/api/v1/me", authToken: keyToken})
	require.Equal(t, http.StatusOK, orgResponse.Code, orgResponse.Body.String())

	check := func(t *testing.T, token string, status int) {
		t.Helper()
		response := execRequest(server, requestParams{method: http.MethodGet, path: usagePath, authToken: token})
		require.Equal(t, status, response.Code, response.Body.String())
		output, err := runSpendingCLI(t, server, token, true, "list-usage", "--installation", "--output", "json")
		if status == http.StatusOK {
			require.NoError(t, err)
			assert.Contains(t, output, `"events": []`)
			return
		}
		require.Error(t, err)
		assert.Empty(t, output)
	}

	check(t, admin, http.StatusOK)
	for _, tc := range []struct {
		name, token string
		status      int
	}{
		{"ordinary user", spendingPersonalToken(t, operator.ID), http.StatusNotFound},
		{"organization admin", spendingPersonalToken(t, orgAdmin.ID), http.StatusNotFound},
		{"organization key", keyToken, http.StatusUnauthorized},
		{"Fleet Manager", "fleet-manager-token", http.StatusUnauthorized},
		{"anonymous", "", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) { check(t, tc.token, tc.status) })
	}
	require.NoError(t, models.DemoteFromInstallationAdmin(r.Account.ID.String()))
	check(t, admin, http.StatusNotFound)
	for _, args := range [][]string{{"list-usage"}, {"list-usage", "--installation=false"}} {
		_, err := runSpendingCLI(t, server, admin, false, args...)
		require.ErrorContains(t, err, "--installation is required")
	}
}

func TestAdminSpendingUsageExportsRecordedEvents(t *testing.T) {
	server, r, _ := setupAdminTestServer(t)
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	token := spendingPersonalToken(t, r.User)
	boundary := time.Now().UTC().Truncate(24 * time.Hour)
	workspace := uuid.New()
	first := models.WorkspaceUsageEvent{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: &workspace,
		CanvasRunID: uuid.New(), NodeExecutionID: uuid.New(), NodeID: "not-exported",
		OccurredAt: boundary, CreatedAt: boundary.Add(time.Minute),
		UsageKind: models.UsageKindModel, Provider: "anthropic", Model: "claude-test", FundingSource: "byok",
		InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4, ReasoningTokens: 5, TotalTokens: 90,
		Currency: "usd", ProviderCostMicros: 9007199254740993, CostMicros: 42, PriceBookVersion: "2026-08-19.2+provider",
		IdempotencyKey: uuid.NewString(),
	}
	seed := func(change func(*models.WorkspaceUsageEvent)) uuid.UUID {
		t.Helper()
		row := first
		row.ID, row.IdempotencyKey = uuid.New(), uuid.NewString()
		change(&row)
		require.NoError(t, database.DB(t.Context()).Create(&row).Error)
		return row.ID
	}
	require.NoError(t, database.DB(t.Context()).Create(&first).Error)
	retry := seed(func(row *models.WorkspaceUsageEvent) {
		row.FactoryID, row.PriceBookVersion, row.ProviderCostMicros, row.CostMicros = nil, "2026-08-19.2", 0, 0
	})
	otherOrg := seed(func(row *models.WorkspaceUsageEvent) {
		row.OrganizationID, row.PriceBookVersion = uuid.New(), "2026-08-19.2"
		row.FundingSource, row.ProviderCostMicros = models.UsageFundingSourceHosted, 40
	})
	seed(func(row *models.WorkspaceUsageEvent) {
		row.UsageKind, row.MachineType = models.UsageKindCompute, "test-runner"
	})
	before := seed(func(row *models.WorkspaceUsageEvent) { row.OccurredAt = boundary.Add(-time.Microsecond) })
	for _, change := range []func(*models.WorkspaceUsageEvent){
		func(row *models.WorkspaceUsageEvent) { row.Provider = "custom" },
		func(row *models.WorkspaceUsageEvent) { row.Model = "claude-other" },
		func(row *models.WorkspaceUsageEvent) {
			row.FundingSource, row.PriceBookVersion = "subscription", "2026-08-19.2+subscription"
			row.ProviderCostMicros, row.CostMicros = 0, 0
		},
		func(row *models.WorkspaceUsageEvent) { row.CanvasRunID = uuid.New() },
		func(row *models.WorkspaceUsageEvent) { row.NodeExecutionID = uuid.New() },
	} {
		seed(change)
	}

	get := func(params url.Values, status int) *pb.ListUsageResponse {
		t.Helper()
		response := execRequest(server, requestParams{method: http.MethodGet, path: usagePath + "?" + params.Encode(), authToken: token})
		require.Equal(t, status, response.Code, response.Body.String())
		if status != http.StatusOK {
			return nil
		}
		var page pb.ListUsageResponse
		require.NoError(t, protojson.Unmarshal(response.Body.Bytes(), &page))
		return &page
	}
	date := boundary.Format(time.DateOnly)
	offset := boundary.In(time.FixedZone("offset", 3600)).Format(time.RFC3339)
	earlier := get(url.Values{"to": {date}}, http.StatusOK)
	require.Len(t, earlier.Events, 1)
	assert.Equal(t, before.String(), earlier.Events[0].Id)
	later := get(url.Values{"from": {offset}}, http.StatusOK)
	require.Len(t, later.Events, 8)
	for _, event := range later.Events {
		assert.Equal(t, boundary, event.OccurredAt.AsTime())
		if event.Id == otherOrg.String() {
			assert.Equal(t, "price_book", event.GetCostSource())
			assert.Equal(t, first.CostMicros, event.BilledCostMicros)
		}
		if event.FundingSource == "subscription" {
			assert.Equal(t, "subscription", event.GetCostSource())
		}
	}
	assert.Contains(t, usageEventIDs(later), otherOrg.String())
	fraction := boundary.Add(1).Format(time.RFC3339Nano)
	assert.Empty(t, get(url.Values{"from": {fraction}}, http.StatusOK).Events)
	assert.Len(t, get(url.Values{"to": {fraction}}, http.StatusOK).Events, 9)

	params := url.Values{
		"from": {offset}, "organization": {first.OrganizationID.String()}, "provider": {first.Provider},
		"model": {first.Model}, "fundingSource": {first.FundingSource}, "runId": {first.CanvasRunID.String()},
		"nodeExecutionId": {first.NodeExecutionID.String()}, "limit": {"1"},
	}
	page := get(params, http.StatusOK)
	require.Len(t, page.Events, 1)
	require.NotEmpty(t, page.GetNextCursor())
	params.Set("cursor", page.GetNextCursor())
	params.Del("from")
	next := get(params, http.StatusOK)
	require.Len(t, next.Events, 1)
	assert.Nil(t, next.NextCursor)
	assert.Equal(t, page.From.AsTime(), next.From.AsTime())
	assert.Equal(t, page.To.AsTime(), next.To.AsTime())
	assert.ElementsMatch(t, []string{first.ID.String(), retry.String()}, append(usageEventIDs(page), usageEventIDs(next)...))
	for _, event := range []*pb.ModelUsageEvent{page.Events[0], next.Events[0]} {
		assert.Equal(t, []int64{1, 2, 3, 4, 5, 90}, []int64{event.InputTokens, event.OutputTokens, event.CacheReadTokens, event.CacheWriteTokens, event.ReasoningTokens, event.TotalTokens})
		assert.Equal(t, first.OrganizationID.String(), event.OrganizationId)
		assert.Equal(t, first.CanvasRunID.String(), event.GetRunId())
		assert.Equal(t, first.NodeExecutionID.String(), event.GetNodeExecutionId())
		assert.Equal(t, first.CreatedAt, event.CreatedAt.AsTime())
		assert.Equal(t, "usd", event.Currency)
		if event.Id == first.ID.String() {
			assert.Equal(t, workspace.String(), event.GetWorkspaceId())
			assert.Equal(t, first.ProviderCostMicros, event.ProviderCostMicros)
			assert.Equal(t, first.CostMicros, event.RecordedCostMicros)
			assert.Zero(t, event.BilledCostMicros)
			assert.Equal(t, first.PriceBookVersion, event.GetPriceBookVersion())
			assert.Equal(t, "provider", event.GetCostSource())
			continue
		}
		assert.Nil(t, event.WorkspaceId)
		assert.Nil(t, event.CostSource)
		assert.Equal(t, "2026-08-19.2", event.GetPriceBookVersion())
		assert.Zero(t, event.ProviderCostMicros)
		assert.Zero(t, event.BilledCostMicros)
	}
	params.Set("from", boundary.AddDate(0, 0, -1).Format(time.DateOnly))
	get(params, http.StatusBadRequest)
	params.Del("from")
	params.Set("provider", "custom")
	get(params, http.StatusBadRequest)
	for _, invalid := range []url.Values{
		{"cursor": {"invalid"}}, {"limit": {"0"}}, {"limit": {"101"}},
		{"from": {date}, "to": {offset}}, {"from": {"yesterday"}}, {"runId": {"not-a-uuid"}},
	} {
		get(invalid, http.StatusBadRequest)
	}

	for _, format := range []string{"text", "json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			output, err := runSpendingCLI(t, server, token, true, "list-usage", "--installation", "--from", date, "--output", format)
			require.NoError(t, err)
			assert.Contains(t, output, first.ID.String())
			assert.Contains(t, output, "9007199254740993")
			assert.NotContains(t, output, first.IdempotencyKey)
			assert.NotContains(t, output, "not-exported")
			if format == "json" {
				type cliEvent struct {
					ID                                                       string
					ProviderCostMicros, RecordedCostMicros, BilledCostMicros int64
				}
				var page struct {
					From, To time.Time
					Events   []cliEvent
				}
				require.NoError(t, json.Unmarshal([]byte(output), &page))
				assert.Equal(t, boundary, page.From)
				assert.True(t, page.To.After(page.From))
				assert.Contains(t, page.Events, cliEvent{
					ID: first.ID.String(), ProviderCostMicros: first.ProviderCostMicros, RecordedCostMicros: first.CostMicros,
				})
				assert.NotContains(t, output, "nextCursor")
			}
			if format == "yaml" {
				assert.Contains(t, output, "providerCostMicros: 9007199254740993")
			}
		})
	}
	cliArgs := []string{"list-usage", "--installation", "--output", "json", "--limit", "1",
		"--organization", first.OrganizationID.String(), "--provider", first.Provider, "--model", first.Model,
		"--funding-source", first.FundingSource, "--run-id", first.CanvasRunID.String(), "--node-execution-id", first.NodeExecutionID.String(),
		"--from", offset}
	output, err := runSpendingCLI(t, server, token, true, cliArgs...)
	require.NoError(t, err)
	type cliPage struct {
		NextCursor string
		Events     []struct{ ID string }
	}
	var firstCLIPage, secondCLIPage cliPage
	require.NoError(t, json.Unmarshal([]byte(output), &firstCLIPage))
	require.Len(t, firstCLIPage.Events, 1)
	require.NotEmpty(t, firstCLIPage.NextCursor)
	output, err = runSpendingCLI(t, server, token, true, append(cliArgs, "--cursor", firstCLIPage.NextCursor)...)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(output), &secondCLIPage))
	require.Len(t, secondCLIPage.Events, 1)
	assert.ElementsMatch(t, []string{first.ID.String(), retry.String()}, []string{firstCLIPage.Events[0].ID, secondCLIPage.Events[0].ID})
	assert.NotContains(t, output, "nextCursor")
}

func spendingPersonalToken(t *testing.T, user uuid.UUID) string {
	t.Helper()
	token, err := crypto.Base64String(32)
	require.NoError(t, err)
	require.NoError(t, models.CreateUserAPIToken(database.DB(t.Context()), models.NewUserAPIToken(user, "Spending export", crypto.HashToken(token))))
	return token
}

func usageEventIDs(page *pb.ListUsageResponse) []string {
	ids := make([]string, 0, len(page.Events))
	for _, event := range page.Events {
		ids = append(ids, event.Id)
	}
	return ids
}

func runSpendingCLI(t *testing.T, server *Server, token string, expectRequest bool, args ...string) (string, error) {
	t.Helper()
	requests := make(chan string, 10)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.URL.Path
		server.Router.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	command := spending.NewCommand(core.BindOptions{NewAPIClient: func() *openapi_client.APIClient {
		return cli.NewAPIClient(&cli.ClientConfig{BaseURL: endpoint.URL, APIToken: token, HTTPClient: endpoint.Client()})
	}})
	command.PersistentFlags().String("output", "", "")
	command.SetArgs(args)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&output)
	command.SilenceUsage, command.SilenceErrors = true, true
	err := command.ExecuteContext(t.Context())
	if expectRequest {
		require.Len(t, requests, 1)
		assert.Equal(t, "GET "+usagePath, <-requests)
	}
	assert.Empty(t, requests)
	return strings.TrimSpace(output.String()), err
}
