package mergeconfidence

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublishedReport(t *testing.T) {
	const head = "0123456789abcdef0123456789abcdef01234567"
	valid := PublishedCheck{ID: "security", Score: 4, Level: "caution", Summary: "Check the token scope."}

	t.Run("rates the report by its weakest check", func(t *testing.T) {
		report, err := PublishedReport(head, []PublishedCheck{valid, {ID: "tests", Label: "Tests", Score: 5, MaxScore: 5, Level: "positive", Summary: "Covered."}})
		require.NoError(t, err)
		assert.True(t, report.Complete)
		require.NotNil(t, report.OverallScore)
		assert.Equal(t, 4.0, *report.OverallScore)
		assert.Equal(t, "caution", report.OverallLevel)
		assert.Equal(t, 5.0, report.Checks[0].MaxScore, "an omitted maximum uses the five-point scale")
	})

	for name, tc := range map[string]struct {
		commit string
		checks []PublishedCheck
	}{
		"short commit":      {commit: "abc123", checks: []PublishedCheck{valid}},
		"no checks":         {commit: head},
		"duplicate check":   {commit: head, checks: []PublishedCheck{valid, valid}},
		"fractional score":  {commit: head, checks: []PublishedCheck{{ID: "security", Score: 3.5, Level: "caution", Summary: "x"}}},
		"other scale":       {commit: head, checks: []PublishedCheck{{ID: "security", Score: 3, MaxScore: 10, Level: "caution", Summary: "x"}}},
		"unknown level":     {commit: head, checks: []PublishedCheck{{ID: "security", Score: 3, Level: "neutral", Summary: "x"}}},
		"invalid check ID":  {commit: head, checks: []PublishedCheck{{ID: "Security!", Score: 3, Level: "caution", Summary: "x"}}},
		"empty summary":     {commit: head, checks: []PublishedCheck{{ID: "security", Score: 3, Level: "caution", Summary: "  "}}},
		"oversized summary": {commit: head, checks: []PublishedCheck{{ID: "security", Score: 3, Level: "caution", Summary: strings.Repeat("x", 1001)}}},
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			_, err := PublishedReport(tc.commit, tc.checks)
			assert.Error(t, err)
		})
	}
}
