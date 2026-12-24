package pricebook

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchModel_LongestPrefixWins(t *testing.T) {
	rules := []ModelMatch{
		{Key: "gpt-4o", Mode: "prefix"},
		{Key: "gpt-4o-mini", Mode: "prefix"},
	}

	mini, ok := MatchModel("openai/gpt-4o-mini-2024-07-18", rules)
	require.True(t, ok)
	assert.Equal(t, "gpt-4o-mini", rules[mini].Key)

	full, ok := MatchModel("gpt-4o-2024-08-06", rules)
	require.True(t, ok)
	assert.Equal(t, "gpt-4o", rules[full].Key)
}

func TestMatchModel_FamilyFallback(t *testing.T) {
	rules := []ModelMatch{
		{Key: "opus", Mode: "family"},
		{Key: "sonnet", Mode: "family"},
	}

	got, ok := MatchModel("claude-3-5-sonnet-20241022", rules)
	require.True(t, ok)
	assert.Equal(t, "sonnet", rules[got].Key)
}

func TestCatalogModelID(t *testing.T) {
	assert.Equal(t, "x-ai/grok-4.6", CatalogModelID("openrouter/x-ai/grok-4.6"))
	assert.Equal(t, "x-ai/grok-4.6", CatalogModelID("x-ai/grok-4.6"))
	assert.Equal(t, "anthropic/claude-sonnet-4-6", CatalogModelID("openrouter/openrouter/anthropic/claude-sonnet-4-6"))
	assert.Equal(t, "claude-sonnet-4-6", CatalogModelID("claude-sonnet-4-6"))
	assert.Equal(t, "kimi-k3", CatalogModelID("custom/kimi-k3"))
	assert.Equal(t, "openrouter/free", CatalogModelID("openrouter/free"))
	assert.Equal(t, "openrouter/free", CatalogModelID("openrouter/openrouter/free"))
}

func TestCentsPerMillionFromUSDPerToken(t *testing.T) {
	cents, ok := CentsPerMillionFromUSDPerToken("0.000003")
	assert.True(t, ok)
	assert.Equal(t, int64(300), cents)

	cents, ok = CentsPerMillionFromUSDPerToken("")
	assert.True(t, ok)
	assert.Equal(t, int64(0), cents)

	_, ok = CentsPerMillionFromUSDPerToken("-0.1")
	assert.False(t, ok)

	_, ok = CentsPerMillionFromUSDPerToken("not-a-number")
	assert.False(t, ok)
}
