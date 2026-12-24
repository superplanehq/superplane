package billinghttp

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestAdminGetPriceBooks(t *testing.T) {
	server, _, token := setupAdminTestServer(t)

	t.Run("non-admin gets 404", func(t *testing.T) {
		account, err := models.CreateAccount("Regular User", "regular-price-books@example.com")
		require.NoError(t, err)
		signer := jwt.NewSigner("test-client-secret")
		regularToken, err := authentication.GenerateAccountToken(signer, account.ID.String(), time.Now(), time.Hour)
		require.NoError(t, err)

		response := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books",
			authCookie: regularToken,
		})
		assert.Equal(t, http.StatusNotFound, response.Code)
	})

	t.Run("admin loads the current price book", func(t *testing.T) {
		response := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books",
			authCookie: token,
		})
		assert.Equal(t, http.StatusOK, response.Code)

		var body adminPriceBooksResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		assert.Equal(t, "2026-09-23.1", body.CurrentVersion)
		assert.Equal(t, "2026-09-23.1", body.Version)
		require.GreaterOrEqual(t, len(body.Versions), 1)
		assert.Equal(t, "2026-09-23.1", body.Versions[0].Version)
		require.NotEmpty(t, body.Models)
		require.NotEmpty(t, body.VMs)

		assert.True(t, containsModelRate(body.Models, "claude-sonnet-4-6"))
		assert.True(t, containsVMRate(body.VMs, "e1-large-amd64", 70))
		assert.True(t, modelRatesAreSorted(body.Models))
		assert.True(t, vmRatesAreSorted(body.VMs))
	})

	t.Run("admin loads an explicit older version", func(t *testing.T) {
		getBody := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books",
			authCookie: token,
		})
		require.Equal(t, http.StatusOK, getBody.Code)
		var current adminPriceBooksResponse
		require.NoError(t, json.Unmarshal(getBody.Body.Bytes(), &current))

		payload, err := json.Marshal(adminPriceBooksSaveRequest{
			BaseVersion: current.Version,
			Models:      current.Models,
			VMs:         current.VMs,
		})
		require.NoError(t, err)
		save := execRequest(server, requestParams{
			method:      "PUT",
			path:        "/admin/api/price-books",
			authCookie:  token,
			body:        payload,
			contentType: "application/json",
		})
		require.Equal(t, http.StatusOK, save.Code)

		response := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books?version=2026-09-23.1",
			authCookie: token,
		})
		assert.Equal(t, http.StatusOK, response.Code)

		var body adminPriceBooksResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		assert.NotEqual(t, "2026-09-23.1", body.CurrentVersion)
		assert.Equal(t, "2026-09-23.1", body.Version)
		require.NotEmpty(t, body.Models)
		require.NotEmpty(t, body.VMs)
		assert.True(t, containsModelRate(body.Models, "claude-sonnet-4-6"))
		assert.True(t, containsVMRate(body.VMs, "e1-large-amd64", 70))
	})

	t.Run("unknown version returns 404", func(t *testing.T) {
		response := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books?version=does-not-exist",
			authCookie: token,
		})
		assert.Equal(t, http.StatusNotFound, response.Code)
	})
}

func TestAdminGetPriceBooks_StoredOnly(t *testing.T) {
	server, resources, cookie := setupAdminTestServer(t)
	db := database.DB(t.Context())
	current, err := billingmodels.FindCurrentUsagePriceBook(db)
	require.NoError(t, err)
	rates := []billingmodels.UsagePriceBookRate{
		{UsageKind: models.UsageKindModel, Provider: "openrouter", MatchMode: "exact", MatchKey: "openai/gpt-4o-mini"},
		{UsageKind: models.UsageKindModel, Provider: "openrouter", MatchMode: "prefix", MatchKey: "gpt-4o-mini", InputCentsPerMillion: 15},
		{UsageKind: models.UsageKindModel, Provider: "openrouter", MatchMode: "prefix", MatchKey: "gpt-4o", InputCentsPerMillion: 250},
		{UsageKind: models.UsageKindModel, Provider: "openrouter", MatchMode: "family", MatchKey: "mini", InputCentsPerMillion: 40},
		{UsageKind: models.UsageKindModel, Provider: "openai", MatchMode: "exact", MatchKey: "openai/gpt-4o-mini", InputCentsPerMillion: 12},
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := billingmodels.PublishUsagePriceBook(tx, rates, current.Version)
		return err
	}))
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      "openrouter",
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.NewJSONSlice([]string{"openai/gpt-4o-mini", "unknown-lab-model"}),
	})
	require.NoError(t, err)

	response := execRequest(server, requestParams{method: "GET", path: "/admin/api/price-books", authCookie: cookie})
	require.Equal(t, http.StatusOK, response.Code)
	var admin adminPriceBooksResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &admin))
	assert.Contains(t, admin.Models, adminPriceBookModelRate{Provider: "openrouter", MatchKey: "unknown-lab-model", MatchMode: "exact", Selected: true})

	token, err := crypto.Base64String(32)
	require.NoError(t, err)
	require.NoError(t, models.CreateUserAPIToken(db, models.NewUserAPIToken(resources.User, "Read model rates", crypto.HashToken(token))))
	zeroRate := adminPriceBookModelRate{Provider: "openrouter", MatchKey: "openai/gpt-4o-mini", MatchMode: "exact"}
	for _, tc := range []struct {
		name, filters string
		want          []adminPriceBookModelRate
	}{
		{"all stored rows", "", []adminPriceBookModelRate{
			zeroRate,
			{Provider: "openai", MatchKey: "openai/gpt-4o-mini", MatchMode: "exact", InputCentsPerMillion: 12},
			{Provider: "openrouter", MatchKey: "gpt-4o-mini", MatchMode: "prefix", InputCentsPerMillion: 15},
			{Provider: "openrouter", MatchKey: "gpt-4o", MatchMode: "prefix", InputCentsPerMillion: 250},
			{Provider: "openrouter", MatchKey: "mini", MatchMode: "family", InputCentsPerMillion: 40},
		}},
		{"exact wins per provider", "&model=OpenRouter/OpenAI/GPT-4o-mini", []adminPriceBookModelRate{
			zeroRate,
			{Provider: "openai", MatchKey: "openai/gpt-4o-mini", MatchMode: "exact", InputCentsPerMillion: 12},
		}},
		{"isolate provider", "&provider=%20OPENROUTER%20&model=openai/gpt-4o-mini", []adminPriceBookModelRate{zeroRate}},
		{"longest prefix wins", "&model=openai/gpt-4o-mini-preview", []adminPriceBookModelRate{
			{Provider: "openrouter", MatchKey: "gpt-4o-mini", MatchMode: "prefix", InputCentsPerMillion: 15},
		}},
		{"family token fallback", "&model=other-mini-preview", []adminPriceBookModelRate{
			{Provider: "openrouter", MatchKey: "mini", MatchMode: "family", InputCentsPerMillion: 40},
		}},
		{"no synthetic match", "&model=unknown-lab-model", []adminPriceBookModelRate{}},
		{"no compiled-in match", "&model=anthropic/claude-opus-99", []adminPriceBookModelRate{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := execRequest(server, requestParams{
				method:    "GET",
				path:      "/admin/api/price-books?stored_only=true" + tc.filters,
				authToken: token,
			})
			require.Equal(t, http.StatusOK, response.Code)
			var stored adminPriceBooksResponse
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &stored))
			assert.Equal(t, admin.Version, stored.Version)
			assert.Equal(t, admin.EffectiveAt, stored.EffectiveAt)
			assert.ElementsMatch(t, tc.want, stored.Models)
		})
	}
}

func TestAdminSaveAndActivatePriceBooks(t *testing.T) {
	server, _, token := setupAdminTestServer(t)
	t.Cleanup(func() {
		_ = billingmodels.ActivateUsagePriceBook(database.Conn(), "2026-09-23.1")
	})

	getBody := execRequest(server, requestParams{
		method:     "GET",
		path:       "/admin/api/price-books",
		authCookie: token,
	})
	require.Equal(t, http.StatusOK, getBody.Code)
	var current adminPriceBooksResponse
	require.NoError(t, json.Unmarshal(getBody.Body.Bytes(), &current))

	current.Models[0].InputCentsPerMillion = current.Models[0].InputCentsPerMillion + 1
	current.VMs = append(current.VMs, adminPriceBookVMRate{
		MatchKey:        "e1-test-amd64",
		MatchMode:       "exact",
		MicrosPerSecond: 9,
	})

	payload, err := json.Marshal(adminPriceBooksSaveRequest{
		BaseVersion: current.Version,
		Models:      current.Models,
		VMs:         current.VMs,
	})
	require.NoError(t, err)

	save := execRequest(server, requestParams{
		method:      "PUT",
		path:        "/admin/api/price-books",
		authCookie:  token,
		body:        payload,
		contentType: "application/json",
	})
	require.Equal(t, http.StatusOK, save.Code)

	var saved adminPriceBooksResponse
	require.NoError(t, json.Unmarshal(save.Body.Bytes(), &saved))
	assert.NotEqual(t, "2026-09-23.1", saved.CurrentVersion)
	assert.Equal(t, saved.CurrentVersion, saved.Version)
	assert.True(t, containsVMRate(saved.VMs, "e1-test-amd64", 9))

	activate := execRequest(server, requestParams{
		method:      "PUT",
		path:        "/admin/api/price-books/current",
		authCookie:  token,
		body:        []byte(`{"version":"2026-09-23.1"}`),
		contentType: "application/json",
	})
	require.Equal(t, http.StatusOK, activate.Code)
	var restored adminPriceBooksResponse
	require.NoError(t, json.Unmarshal(activate.Body.Bytes(), &restored))
	assert.Equal(t, "2026-09-23.1", restored.CurrentVersion)
	assert.Equal(t, "2026-09-23.1", restored.Version)
	assert.False(t, containsVMRate(restored.VMs, "e1-test-amd64", 9))
}

func TestAdminSavePriceBooks_RejectsStaleBaseVersion(t *testing.T) {
	server, _, token := setupAdminTestServer(t)
	t.Cleanup(func() {
		_ = billingmodels.ActivateUsagePriceBook(database.Conn(), "2026-09-23.1")
	})

	getBody := execRequest(server, requestParams{
		method:     "GET",
		path:       "/admin/api/price-books",
		authCookie: token,
	})
	require.Equal(t, http.StatusOK, getBody.Code)
	var current adminPriceBooksResponse
	require.NoError(t, json.Unmarshal(getBody.Body.Bytes(), &current))

	payload, err := json.Marshal(adminPriceBooksSaveRequest{
		BaseVersion: "missing-base",
		Models:      current.Models,
		VMs:         current.VMs,
	})
	require.NoError(t, err)

	save := execRequest(server, requestParams{
		method:      "PUT",
		path:        "/admin/api/price-books",
		authCookie:  token,
		body:        payload,
		contentType: "application/json",
	})
	require.Equal(t, http.StatusConflict, save.Code)
	assert.Contains(t, save.Body.String(), "The current price book changed")

	after := execRequest(server, requestParams{
		method:     "GET",
		path:       "/admin/api/price-books",
		authCookie: token,
	})
	require.Equal(t, http.StatusOK, after.Code)
	var stillCurrent adminPriceBooksResponse
	require.NoError(t, json.Unmarshal(after.Body.Bytes(), &stillCurrent))
	assert.Equal(t, current.CurrentVersion, stillCurrent.CurrentVersion)
}

func TestAdminSavePriceBooks_RequiresBaseVersion(t *testing.T) {
	server, _, token := setupAdminTestServer(t)

	payload, err := json.Marshal(adminPriceBooksSaveRequest{
		Models: []adminPriceBookModelRate{{
			MatchKey:  "claude-sonnet",
			MatchMode: "prefix",
		}},
	})
	require.NoError(t, err)

	save := execRequest(server, requestParams{
		method:      "PUT",
		path:        "/admin/api/price-books",
		authCookie:  token,
		body:        payload,
		contentType: "application/json",
	})
	require.Equal(t, http.StatusBadRequest, save.Code)
	assert.Contains(t, save.Body.String(), "Base version is required")
}

func TestAdminSyncPriceBooks_RequiresPricedProvider(t *testing.T) {
	server, _, token := setupAdminTestServer(t)

	response := execRequest(server, requestParams{
		method:     "POST",
		path:       "/admin/api/price-books/sync",
		authCookie: token,
	})
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Contains(t, response.Body.String(), "No enabled provider publishes catalog prices")
}

func TestAdminGetPriceBooks_SelectedFlag(t *testing.T) {
	server, _, token := setupAdminTestServer(t)

	t.Run("no allowlist means no selected rates", func(t *testing.T) {
		response := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books",
			authCookie: token,
		})
		assert.Equal(t, http.StatusOK, response.Code)

		var body adminPriceBooksResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		for _, m := range body.Models {
			assert.False(t, m.Selected, "rate %s/%s should not be selected", m.MatchKey, m.MatchMode)
		}
	})

	t.Run("exact allowlist selects matching catalog id", func(t *testing.T) {
		_, err := models.UpsertHostedLLMProvider(database.Conn(), models.HostedLLMProvider{
			Provider:      "anthropic",
			APIKey:        []byte("encrypted"),
			AllowedModels: datatypes.NewJSONSlice([]string{"claude-sonnet-4-6"}),
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = database.Conn().Delete(&models.HostedLLMProvider{}, "provider = 'anthropic'")
		})

		response := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books",
			authCookie: token,
		})
		assert.Equal(t, http.StatusOK, response.Code)

		var body adminPriceBooksResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		sonnet := findModelRate(body.Models, "claude-sonnet-4-6")
		require.NotNil(t, sonnet, "claude-sonnet-4-6 should exist in rates")
		assert.Equal(t, "anthropic", sonnet.Provider)
		assert.True(t, sonnet.Selected, "claude-sonnet-4-6 should be selected when an allowlist entry matches")

		nonSelected := findModelRate(body.Models, "gpt-4o")
		require.NotNil(t, nonSelected, "gpt-4o should exist in rates")
		assert.False(t, nonSelected.Selected, "gpt-4o should not be selected with an anthropic allowlist")
	})

	t.Run("keyless provider allowlist does not select rates", func(t *testing.T) {
		_, err := models.UpsertHostedLLMProvider(database.Conn(), models.HostedLLMProvider{
			Provider:      "anthropic",
			AllowedModels: datatypes.NewJSONSlice([]string{"claude-sonnet-4-6"}),
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = database.Conn().Delete(&models.HostedLLMProvider{}, "provider = 'anthropic'")
		})

		response := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books",
			authCookie: token,
		})
		assert.Equal(t, http.StatusOK, response.Code)

		var body adminPriceBooksResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		sonnet := findModelRate(body.Models, "claude-sonnet-4-6")
		require.NotNil(t, sonnet, "claude-sonnet-4-6 should exist in rates")
		assert.False(t, sonnet.Selected, "claude-sonnet-4-6 should not be selected without a hosted API key")
	})

	t.Run("allowlisted model missing from the book is selected for pricing", func(t *testing.T) {
		_, err := models.UpsertHostedLLMProvider(database.Conn(), models.HostedLLMProvider{
			Provider:      "anthropic",
			APIKey:        []byte("encrypted"),
			AllowedModels: datatypes.NewJSONSlice([]string{"claude-opus-99", "unknown-lab-model"}),
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = database.Conn().Delete(&models.HostedLLMProvider{}, "provider = 'anthropic'")
		})

		response := execRequest(server, requestParams{
			method:     "GET",
			path:       "/admin/api/price-books",
			authCookie: token,
		})
		assert.Equal(t, http.StatusOK, response.Code)

		var body adminPriceBooksResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		assert.True(t, modelRatesAreSorted(body.Models))

		opus := findModelRate(body.Models, "claude-opus-99")
		require.NotNil(t, opus)
		assert.Equal(t, "anthropic", opus.Provider)
		assert.Equal(t, billingmodels.UsagePriceBookMatchExact, opus.MatchMode)
		assert.True(t, opus.Selected)
		assert.Equal(t, int64(1500), opus.InputCentsPerMillion)
		assert.Equal(t, int64(7500), opus.OutputCentsPerMillion)

		unknown := findModelRate(body.Models, "unknown-lab-model")
		require.NotNil(t, unknown)
		assert.Equal(t, "anthropic", unknown.Provider)
		assert.True(t, unknown.Selected)
		assert.Equal(t, int64(0), unknown.InputCentsPerMillion)
		assert.Equal(t, int64(0), unknown.OutputCentsPerMillion)
	})
}

func TestAdminSyncPriceBooks_RejectsProvidersWithoutCatalogPrices(t *testing.T) {
	server, _, token := setupAdminTestServer(t)

	response := execRequest(server, requestParams{
		method:     "POST",
		path:       "/admin/api/price-books/sync?provider=anthropic",
		authCookie: token,
	})
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Contains(t, response.Body.String(), "The Anthropic API does not publish prices.")
}

func TestAdminDeletePriceBook(t *testing.T) {
	server, _, token := setupAdminTestServer(t)

	getBody := execRequest(server, requestParams{
		method:     "GET",
		path:       "/admin/api/price-books",
		authCookie: token,
	})
	require.Equal(t, http.StatusOK, getBody.Code)
	var current adminPriceBooksResponse
	require.NoError(t, json.Unmarshal(getBody.Body.Bytes(), &current))

	payload, err := json.Marshal(adminPriceBooksSaveRequest{
		BaseVersion: current.Version,
		Models:      current.Models,
		VMs:         current.VMs,
	})
	require.NoError(t, err)
	save := execRequest(server, requestParams{
		method:      "PUT",
		path:        "/admin/api/price-books",
		authCookie:  token,
		body:        payload,
		contentType: "application/json",
	})
	require.Equal(t, http.StatusOK, save.Code)
	var saved adminPriceBooksResponse
	require.NoError(t, json.Unmarshal(save.Body.Bytes(), &saved))

	currentDelete := execRequest(server, requestParams{
		method:     "DELETE",
		path:       "/admin/api/price-books?version=" + saved.Version,
		authCookie: token,
	})
	assert.Equal(t, http.StatusConflict, currentDelete.Code)

	activate := execRequest(server, requestParams{
		method:      "PUT",
		path:        "/admin/api/price-books/current",
		authCookie:  token,
		body:        []byte(`{"version":"` + current.Version + `"}`),
		contentType: "application/json",
	})
	require.Equal(t, http.StatusOK, activate.Code)

	deleted := execRequest(server, requestParams{
		method:     "DELETE",
		path:       "/admin/api/price-books?version=" + saved.Version,
		authCookie: token,
	})
	require.Equal(t, http.StatusOK, deleted.Code)
}

func containsModelRate(rates []adminPriceBookModelRate, matchKey string) bool {
	return slices.ContainsFunc(rates, func(rate adminPriceBookModelRate) bool {
		return rate.MatchKey == matchKey
	})
}

func findModelRate(rates []adminPriceBookModelRate, matchKey string) *adminPriceBookModelRate {
	for i := range rates {
		if rates[i].MatchKey == matchKey {
			return &rates[i]
		}
	}
	return nil
}

func containsVMRate(rates []adminPriceBookVMRate, matchKey string, microsPerSecond int64) bool {
	return slices.ContainsFunc(rates, func(rate adminPriceBookVMRate) bool {
		return rate.MatchKey == matchKey && rate.MicrosPerSecond == microsPerSecond
	})
}

func modelRatesAreSorted(rates []adminPriceBookModelRate) bool {
	for i := 1; i < len(rates); i++ {
		previous := rates[i-1]
		current := rates[i]
		if previous.Provider != current.Provider {
			if previous.Provider > current.Provider {
				return false
			}
			continue
		}
		if previous.MatchKey == current.MatchKey {
			if previous.MatchMode > current.MatchMode {
				return false
			}
			continue
		}
		if previous.MatchKey > current.MatchKey {
			return false
		}
	}
	return true
}

func vmRatesAreSorted(rates []adminPriceBookVMRate) bool {
	for i := 1; i < len(rates); i++ {
		if rates[i-1].MatchKey > rates[i].MatchKey {
			return false
		}
	}
	return true
}
