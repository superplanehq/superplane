package billinghttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/pricebook"
	"github.com/superplanehq/superplane/ee/billing/pricebooksync"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type adminPriceBookVersion struct {
	Version     string `json:"version"`
	EffectiveAt string `json:"effective_at"`
	CreatedAt   string `json:"created_at"`
}

type adminPriceBookModelRate struct {
	Provider                  string `json:"provider"`
	MatchKey                  string `json:"match_key"`
	MatchMode                 string `json:"match_mode"`
	InputCentsPerMillion      int64  `json:"input_cents_per_million"`
	OutputCentsPerMillion     int64  `json:"output_cents_per_million"`
	CacheReadCentsPerMillion  int64  `json:"cache_read_cents_per_million"`
	CacheWriteCentsPerMillion int64  `json:"cache_write_cents_per_million"`
	ReasoningCentsPerMillion  int64  `json:"reasoning_cents_per_million"`
	Selected                  bool   `json:"selected"`
}

type adminPriceBookVMRate struct {
	MatchKey        string `json:"match_key"`
	MatchMode       string `json:"match_mode"`
	MicrosPerSecond int64  `json:"micros_per_second"`
}

type adminPriceBooksResponse struct {
	CurrentVersion string                    `json:"current_version"`
	Version        string                    `json:"version"`
	EffectiveAt    string                    `json:"effective_at"`
	CreatedAt      string                    `json:"created_at"`
	StoredOnly     bool                      `json:"stored_only,omitempty"`
	Versions       []adminPriceBookVersion   `json:"versions"`
	Models         []adminPriceBookModelRate `json:"models"`
	VMs            []adminPriceBookVMRate    `json:"vms"`
}

type adminPriceBooksSaveRequest struct {
	BaseVersion string                    `json:"base_version"`
	Models      []adminPriceBookModelRate `json:"models"`
	VMs         []adminPriceBookVMRate    `json:"vms"`
}

type adminPriceBookCurrentRequest struct {
	Version string `json:"version"`
}

type adminPriceBookSyncResponse struct {
	adminPriceBooksResponse
	UpdatedCount     int      `json:"updated_count"`
	AddedCount       int      `json:"added_count"`
	SkippedProviders []string `json:"skipped_providers"`
}

type adminPriceBookSelection struct {
	version    string
	storedOnly bool
}

func (s *Server) adminGetPriceBooks(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	selection := adminPriceBookSelection{
		version:    strings.TrimSpace(query.Get("version")),
		storedOnly: query.Get("stored_only") == "true",
	}
	payload, status, message := loadAdminPriceBooks(database.DB(r.Context()), selection)
	if status != http.StatusOK {
		http.Error(w, message, status)
		return
	}
	if selection.storedOnly {
		payload.StoredOnly = true
		payload.Models = filterStoredModelRates(payload.Models, query.Get("provider"), query.Get("model"))
	}
	respondJSON(w, payload)
}

func (s *Server) adminSavePriceBooks(w http.ResponseWriter, r *http.Request) {
	var req adminPriceBooksSaveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.BaseVersion) == "" {
		http.Error(w, "Base version is required", http.StatusBadRequest)
		return
	}

	rates := make([]billingmodels.UsagePriceBookRate, 0, len(req.Models)+len(req.VMs))
	for _, model := range req.Models {
		mode := model.MatchMode
		if strings.TrimSpace(mode) == "" {
			mode = billingmodels.UsagePriceBookMatchExact
		}
		rates = append(rates, billingmodels.UsagePriceBookRate{
			UsageKind:                 models.UsageKindModel,
			Provider:                  model.Provider,
			MatchKey:                  model.MatchKey,
			MatchMode:                 mode,
			InputCentsPerMillion:      model.InputCentsPerMillion,
			OutputCentsPerMillion:     model.OutputCentsPerMillion,
			CacheReadCentsPerMillion:  model.CacheReadCentsPerMillion,
			CacheWriteCentsPerMillion: model.CacheWriteCentsPerMillion,
			ReasoningCentsPerMillion:  model.ReasoningCentsPerMillion,
		})
	}
	for _, vm := range req.VMs {
		mode := vm.MatchMode
		if strings.TrimSpace(mode) == "" {
			mode = billingmodels.UsagePriceBookMatchExact
		}
		rates = append(rates, billingmodels.UsagePriceBookRate{
			UsageKind:       models.UsageKindCompute,
			MatchKey:        vm.MatchKey,
			MatchMode:       mode,
			MicrosPerSecond: vm.MicrosPerSecond,
		})
	}

	var published *billingmodels.UsagePriceBook
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		book, pubErr := billingmodels.PublishUsagePriceBook(tx, rates, req.BaseVersion)
		if pubErr != nil {
			return pubErr
		}
		published = book
		return nil
	})
	if err != nil {
		writePublishPriceBookError(w, err)
		return
	}
	reloadCurrentPriceBook(r.Context())

	payload, status, message := loadAdminPriceBooks(database.DB(r.Context()), adminPriceBookSelection{version: published.Version})
	if status != http.StatusOK {
		log.Errorf("admin: failed to load published price book %s: %s", published.Version, message)
		http.Error(w, "Failed to load price books", http.StatusInternalServerError)
		return
	}
	respondJSON(w, payload)
}

func (s *Server) adminActivatePriceBook(w http.ResponseWriter, r *http.Request) {
	var req adminPriceBookCurrentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Version) == "" {
		http.Error(w, "Version is required", http.StatusBadRequest)
		return
	}

	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		return billingmodels.ActivateUsagePriceBook(tx, req.Version)
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "Price book not found", http.StatusNotFound)
			return
		}
		log.Errorf("admin: failed to activate price book %s: %v", req.Version, err)
		http.Error(w, "Failed to activate price book", http.StatusInternalServerError)
		return
	}
	reloadCurrentPriceBook(r.Context())

	payload, status, message := loadAdminPriceBooks(database.DB(r.Context()), adminPriceBookSelection{version: strings.TrimSpace(req.Version)})
	if status != http.StatusOK {
		http.Error(w, message, status)
		return
	}
	respondJSON(w, payload)
}

func (s *Server) adminDeletePriceBook(w http.ResponseWriter, r *http.Request) {
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	if version == "" {
		http.Error(w, "Version is required", http.StatusBadRequest)
		return
	}

	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		return billingmodels.DeleteUsagePriceBook(tx, version)
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "Price book not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, billingmodels.ErrUsagePriceBookCurrent) {
			http.Error(w, "You cannot delete the current price book. Switch to another version first.", http.StatusConflict)
			return
		}
		if errors.Is(err, billingmodels.ErrUsagePriceBookLast) {
			http.Error(w, "You cannot delete the last price book.", http.StatusConflict)
			return
		}
		log.Errorf("admin: failed to delete price book %s: %v", version, err)
		http.Error(w, "Failed to delete price book", http.StatusInternalServerError)
		return
	}

	payload, status, message := loadAdminPriceBooks(database.DB(r.Context()), adminPriceBookSelection{})
	if status != http.StatusOK {
		http.Error(w, message, status)
		return
	}
	respondJSON(w, payload)
}

func (s *Server) adminSyncPriceBooks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	provider := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	if provider == "" {
		provider = models.UsageProviderOpenRouter
	}
	if provider != models.UsageProviderOpenRouter {
		http.Error(w, catalogPricesUnavailableMessage(provider), http.StatusBadRequest)
		return
	}
	svc := pricebooksync.New(s.encryptor, s.registry.HTTPContext())
	result, err := svc.Sync(ctx, database.DB(ctx), pricebooksync.Options{SkipWhenUnchanged: false})
	if err != nil {
		if errors.Is(err, pricebooksync.ErrNoPricedCatalogProvider) {
			http.Error(w, "No enabled provider publishes catalog prices", http.StatusBadRequest)
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "Price book not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, billingmodels.ErrUsagePriceBookConflict) {
			writePublishPriceBookError(w, err)
			return
		}
		log.Errorf("admin: failed to sync price book from provider catalog: %v", err)
		http.Error(w, "Unable to update model rates from the provider", http.StatusBadGateway)
		return
	}

	payload, status, message := loadAdminPriceBooks(database.DB(ctx), adminPriceBookSelection{version: result.Book.Version})
	if status != http.StatusOK {
		log.Errorf("admin: failed to load synced price book %s: %s", result.Book.Version, message)
		http.Error(w, "Failed to load price books", http.StatusInternalServerError)
		return
	}
	respondJSON(w, adminPriceBookSyncResponse{
		adminPriceBooksResponse: payload,
		UpdatedCount:            result.UpdatedCount,
		AddedCount:              result.AddedCount,
		SkippedProviders:        result.SkippedProviders,
	})
}

// reloadCurrentPriceBook installs the committed catalog into the in-memory
// book. The process keeps the previous book when the reload fails.
func reloadCurrentPriceBook(ctx context.Context) {
	if err := billingmodels.LoadCurrentPriceBook(database.DB(ctx)); err != nil {
		log.Errorf("admin: failed to reload the current price book: %v", err)
	}
}

const adminPriceBookConflictMessage = "The current price book changed. Load the latest version and try again."

func catalogPricesUnavailableMessage(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case models.UsageProviderAnthropic:
		return "The Anthropic API does not publish prices."
	case models.UsageProviderOpenAI:
		return "The OpenAI API does not publish prices."
	default:
		return "This provider does not publish catalog prices."
	}
}

func writePublishPriceBookError(w http.ResponseWriter, err error) {
	if errors.Is(err, billingmodels.ErrUsagePriceBookConflict) {
		http.Error(w, adminPriceBookConflictMessage, http.StatusConflict)
		return
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
}

func loadAdminPriceBooks(tx *gorm.DB, selection adminPriceBookSelection) (adminPriceBooksResponse, int, string) {
	books, err := billingmodels.ListUsagePriceBooks(tx)
	if err != nil {
		log.Errorf("admin: failed to list price books: %v", err)
		return adminPriceBooksResponse{}, http.StatusInternalServerError, "Failed to load price books"
	}

	if len(books) == 0 {
		if selection.version != "" {
			return adminPriceBooksResponse{}, http.StatusNotFound, "Price book not found"
		}
		return emptyAdminPriceBooksResponse(), http.StatusOK, ""
	}

	current, err := billingmodels.FindCurrentUsagePriceBook(tx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return adminPriceBooksResponse{}, http.StatusNotFound, "Price book not found"
		}
		log.Errorf("admin: failed to load current price book: %v", err)
		return adminPriceBooksResponse{}, http.StatusInternalServerError, "Failed to load price books"
	}

	selected := *current
	if selection.version != "" {
		found, findErr := billingmodels.FindUsagePriceBook(tx, selection.version)
		if findErr != nil {
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				return adminPriceBooksResponse{}, http.StatusNotFound, "Price book not found"
			}
			log.Errorf("admin: failed to load price book %s: %v", selection.version, findErr)
			return adminPriceBooksResponse{}, http.StatusInternalServerError, "Failed to load price books"
		}
		selected = *found
	}

	rows, err := billingmodels.ListUsagePriceBookRates(tx, selected.Version)
	if err != nil {
		log.Errorf("admin: failed to list price book rates for %s: %v", selected.Version, err)
		return adminPriceBooksResponse{}, http.StatusInternalServerError, "Failed to load price books"
	}

	var allowlist map[hostedAllowlistKey]bool
	if !selection.storedOnly {
		providers, err := models.ListHostedLLMProviders(tx)
		if err != nil {
			log.Errorf("admin: failed to list providers: %v", err)
			return adminPriceBooksResponse{}, http.StatusInternalServerError, "Failed to load providers"
		}
		allowlist = hostedModelAllowlist(providers)
	}

	return buildAdminPriceBooksResponse(current.Version, selected, books, rows, allowlist), http.StatusOK, ""
}

func emptyAdminPriceBooksResponse() adminPriceBooksResponse {
	return adminPriceBooksResponse{
		Versions: []adminPriceBookVersion{},
		Models:   []adminPriceBookModelRate{},
		VMs:      []adminPriceBookVMRate{},
	}
}

func buildAdminPriceBooksResponse(
	currentVersion string,
	selected billingmodels.UsagePriceBook,
	books []billingmodels.UsagePriceBook,
	rows []billingmodels.UsagePriceBookRate,
	allowlist map[hostedAllowlistKey]bool,
) adminPriceBooksResponse {
	versions := make([]adminPriceBookVersion, 0, len(books))
	for _, book := range books {
		versions = append(versions, adminPriceBookVersion{
			Version:     book.Version,
			EffectiveAt: book.EffectiveAt.Format(time.RFC3339),
			CreatedAt:   book.CreatedAt.Format(time.RFC3339),
		})
	}

	modelRates := make([]adminPriceBookModelRate, 0)
	vmRates := make([]adminPriceBookVMRate, 0)
	for _, row := range rows {
		switch strings.TrimSpace(row.UsageKind) {
		case models.UsageKindModel:
			modelRates = append(modelRates, adminPriceBookModelRate{
				Provider:                  row.Provider,
				MatchKey:                  row.MatchKey,
				MatchMode:                 row.MatchMode,
				InputCentsPerMillion:      row.InputCentsPerMillion,
				OutputCentsPerMillion:     row.OutputCentsPerMillion,
				CacheReadCentsPerMillion:  row.CacheReadCentsPerMillion,
				CacheWriteCentsPerMillion: row.CacheWriteCentsPerMillion,
				ReasoningCentsPerMillion:  row.ReasoningCentsPerMillion,
				Selected:                  allowlist[hostedAllowlistKey{provider: row.Provider, model: row.MatchKey}],
			})
		case models.UsageKindCompute:
			vmRates = append(vmRates, adminPriceBookVMRate{
				MatchKey:        row.MatchKey,
				MatchMode:       row.MatchMode,
				MicrosPerSecond: row.MicrosPerSecond,
			})
		}
	}

	if allowlist != nil && selected.Version == currentVersion {
		modelRates = appendAllowlistedModelRates(modelRates, allowlist)
	}

	return adminPriceBooksResponse{
		CurrentVersion: currentVersion,
		Version:        selected.Version,
		EffectiveAt:    selected.EffectiveAt.Format(time.RFC3339),
		CreatedAt:      selected.CreatedAt.Format(time.RFC3339),
		Versions:       versions,
		Models:         modelRates,
		VMs:            vmRates,
	}
}

func filterStoredModelRates(rates []adminPriceBookModelRate, provider, model string) []adminPriceBookModelRate {
	provider = strings.ToLower(strings.TrimSpace(provider))
	filtered := make([]adminPriceBookModelRate, 0, len(rates))
	for _, rate := range rates {
		rate.Provider = strings.ToLower(strings.TrimSpace(rate.Provider))
		if provider == "" || rate.Provider == provider {
			filtered = append(filtered, rate)
		}
	}
	if strings.TrimSpace(model) == "" {
		return filtered
	}

	byProvider := make(map[string][]adminPriceBookModelRate)
	for _, rate := range filtered {
		byProvider[rate.Provider] = append(byProvider[rate.Provider], rate)
	}
	matches := filtered[:0]
	for _, providerRates := range byProvider {
		rules := make([]pricebook.ModelMatch, 0, len(providerRates))
		for _, rate := range providerRates {
			rules = append(rules, pricebook.ModelMatch{Key: rate.MatchKey, Mode: rate.MatchMode})
		}
		if i, ok := pricebook.MatchModel(model, rules); ok {
			matches = append(matches, providerRates[i])
		}
	}
	slices.SortFunc(matches, compareAdminModelRates)
	return matches
}

type hostedAllowlistKey struct {
	provider string
	model    string
}

func hostedModelAllowlist(providers []models.HostedLLMProvider) map[hostedAllowlistKey]bool {
	allowlist := map[hostedAllowlistKey]bool{}
	for _, provider := range providers {
		if !provider.OffersHostedModels() {
			continue
		}
		for _, model := range provider.AllowedModels {
			key := strings.ToLower(strings.TrimSpace(pricebook.CatalogModelID(model)))
			if key == "" {
				continue
			}
			allowlist[hostedAllowlistKey{provider: provider.Provider, model: key}] = true
		}
	}
	return allowlist
}

func appendAllowlistedModelRates(modelRates []adminPriceBookModelRate, allowlist map[hostedAllowlistKey]bool) []adminPriceBookModelRate {
	present := map[hostedAllowlistKey]struct{}{}
	for _, rate := range modelRates {
		present[hostedAllowlistKey{provider: rate.Provider, model: rate.MatchKey}] = struct{}{}
	}
	for key := range allowlist {
		if _, ok := present[key]; ok {
			continue
		}
		rate, _ := pricebook.Lookup(key.provider, key.model)
		modelRates = append(modelRates, adminPriceBookModelRate{
			Provider:                  key.provider,
			MatchKey:                  key.model,
			MatchMode:                 billingmodels.UsagePriceBookMatchExact,
			InputCentsPerMillion:      rate.Input,
			OutputCentsPerMillion:     rate.Output,
			CacheReadCentsPerMillion:  rate.CacheRead,
			CacheWriteCentsPerMillion: rate.CacheWrite,
			ReasoningCentsPerMillion:  rate.Reasoning,
			Selected:                  true,
		})
	}
	slices.SortFunc(modelRates, compareAdminModelRates)
	return modelRates
}

func compareAdminModelRates(a, b adminPriceBookModelRate) int {
	if order := strings.Compare(a.Provider, b.Provider); order != 0 {
		return order
	}
	if order := strings.Compare(a.MatchKey, b.MatchKey); order != 0 {
		return order
	}
	return strings.Compare(a.MatchMode, b.MatchMode)
}
