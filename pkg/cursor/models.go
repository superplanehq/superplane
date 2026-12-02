package cursor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

type Model struct {
	ID   string `json:"id"`
	Name string `json:"displayName"`
}

// ListModels uses the same account catalog as Cursor.models.list in the SDK.
func ListModels(ctx context.Context, apiKey string) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.cursor.com/v1/models", nil)
	if err != nil {
		return nil, err
	}
	request.SetBasicAuth(apiKey, "")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("could not load Cursor models: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("could not load Cursor models (HTTP %d)", response.StatusCode)
	}
	var catalog struct {
		Items []Model `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&catalog); err != nil {
		return nil, fmt.Errorf("could not read Cursor models: %w", err)
	}
	seen := make(map[string]bool)
	models := make([]Model, 0, len(catalog.Items))
	for _, model := range catalog.Items {
		model.ID = strings.TrimSpace(model.ID)
		if model.ID == "" || seen[model.ID] {
			continue
		}
		seen[model.ID] = true
		if model.Name == "" {
			model.Name = model.ID
		}
		models = append(models, model)
	}
	slices.SortFunc(models, func(a, b Model) int { return strings.Compare(a.ID, b.ID) })
	return models, nil
}
