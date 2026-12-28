package cursor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const RequestTimeout = 10 * time.Second
const maxCatalogBytes = 1 << 20

var ErrCatalogUnavailable = errors.New("Cursor model catalog is unavailable")
var ErrCatalogAccessDenied = errors.New("Cursor denied model catalog access")

type Model struct {
	ID       string    `json:"id"`
	Name     string    `json:"displayName"`
	Default  bool      `json:"isDefault,omitempty"`
	Variants []Variant `json:"variants,omitempty"`
}

type Variant struct {
	Name    string      `json:"displayName"`
	Params  []Parameter `json:"params"`
	Default bool        `json:"isDefault,omitempty"`
	MaxMode bool        `json:"isMaxMode,omitempty"`
}

// Key is stable across catalog reordering and changes to display names.
// Only complete combinations from the provider can be selected.
func (v Variant) Key() string {
	values := url.Values{}
	for _, p := range v.Params {
		if p.ID == "" || p.Value == "" || p.ID == "maxMode" || values.Has(p.ID) {
			return ""
		}
		values.Set(p.ID, p.Value)
	}
	if v.MaxMode {
		values.Set("maxMode", "true")
	}
	return values.Encode()
}

// ListModels follows Cursor.models.list in SDK 1.5.3. The SDK does not
// guarantee a default marker; use it only if the response includes one.
func ListModels(ctx context.Context, client *http.Client, apiKey string) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.cursor.com/v1/models", nil)
	if err != nil {
		return nil, ErrCatalogUnavailable
	}
	request.Header.Set("Authorization", "Bearer "+apiKey)
	request.Header.Set("x-cursor-client-type", "sdk")
	request.Header.Set("x-cursor-client-version", "sdk-1.5.3")
	request.Header.Set("x-ghost-mode", "true")
	if client == nil {
		client = http.DefaultClient
	}
	boundedClient := *client
	boundedClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := boundedClient.Do(request)
	if err != nil {
		return nil, ErrCatalogUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return nil, ErrCatalogAccessDenied
	}
	if response.StatusCode != http.StatusOK {
		return nil, ErrCatalogUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxCatalogBytes+1))
	if err != nil || len(body) > maxCatalogBytes {
		return nil, ErrCatalogUnavailable
	}
	var catalog struct {
		Items []Model `json:"items"`
	}
	if err := json.Unmarshal(body, &catalog); err != nil || catalog.Items == nil {
		return nil, ErrCatalogUnavailable
	}
	seen := make(map[string]struct{}, len(catalog.Items))
	models := make([]Model, 0, len(catalog.Items))
	for _, model := range catalog.Items {
		if model.ID == "" || strings.TrimSpace(model.ID) != model.ID || strings.ContainsRune(model.ID, 0) {
			return nil, ErrCatalogUnavailable
		}
		if _, exists := seen[model.ID]; exists {
			continue
		}
		seen[model.ID] = struct{}{}
		if model.Name == "" || strings.ContainsRune(model.Name, 0) {
			model.Name = model.ID
		}
		models = append(models, model)
	}
	slices.SortFunc(models, func(a, b Model) int { return strings.Compare(a.ID, b.ID) })
	return models, nil
}
