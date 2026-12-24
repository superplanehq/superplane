package pricebook

import (
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/llm/modelid"
)

// ModelMatch is one catalog key that prices a model id.
type ModelMatch struct {
	Key  string
	Mode string
}

// CatalogModelID returns the provider's catalog id without gateway prefixes.
func CatalogModelID(model string) string { return modelid.CatalogModelID(model) }

// NormalizeModelID lowercases a model id and strips a single provider prefix.
func NormalizeModelID(model string) string {
	return normalizeModelID(model)
}

// MatchModel returns the index of the best rule for a model within one provider.
func MatchModel(model string, rules []ModelMatch) (int, bool) {
	catalogID := exactModelID(model)
	for i, rule := range rules {
		if rule.Mode == "exact" && catalogID != "" && exactModelID(rule.Key) == catalogID {
			return i, true
		}
	}
	normalized := normalizeModelID(model)
	if index := longestPrefixMatch(normalized, rules); index >= 0 {
		return index, true
	}
	parts := strings.Split(normalized, "-")
	for i, rule := range rules {
		if rule.Mode != "family" {
			continue
		}
		token := strings.ToLower(strings.TrimSpace(rule.Key))
		if token != "" && slices.Contains(parts, token) {
			return i, true
		}
	}
	return 0, false
}

func longestPrefixMatch(normalized string, rules []ModelMatch) int {
	index, length := -1, 0
	for i, rule := range rules {
		if rule.Mode != "prefix" {
			continue
		}
		prefix := strings.ToLower(strings.TrimSpace(rule.Key))
		if len(prefix) > length && strings.HasPrefix(normalized, prefix) {
			index, length = i, len(prefix)
		}
	}
	return index
}
