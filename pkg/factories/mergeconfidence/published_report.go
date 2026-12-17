package mergeconfidence

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/superplanehq/superplane/pkg/models/factory"
)

const (
	publishedReportMaxChecks = 10
	publishedCheckLabelMax   = 80
	publishedCheckSummaryMax = 1000
	publishedCheckDefaultMax = 5
)

var (
	publishedCheckID       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	publishedCommitSHA     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	publishedCheckSeverity = map[string]int{
		factory.CheckLevelPositive: 0,
		factory.CheckLevelCaution:  1,
		factory.CheckLevelCritical: 2,
	}
)

// PublishedCheck is one check that an automation reports for a pull request.
type PublishedCheck struct {
	ID       string
	Label    string
	Score    float64
	MaxScore float64
	Level    string
	Summary  string
}

// PublishedReport builds a complete report from automation checks. The
// overall rating is the weakest score and the most severe level. Every error
// is a message for the automation author.
func PublishedReport(reviewedCommit string, checks []PublishedCheck) (ReportData, error) {
	if !publishedCommitSHA.MatchString(reviewedCommit) {
		return ReportData{}, publishedReportError("Enter the full reviewed commit SHA.")
	}
	if len(checks) == 0 || len(checks) > publishedReportMaxChecks {
		return ReportData{}, publishedReportError(fmt.Sprintf("Report from 1 to %d checks.", publishedReportMaxChecks))
	}

	report := ReportData{Complete: true, Checks: make([]ReportCheck, 0, len(checks)), ReviewedCommit: reviewedCommit}
	seen := map[string]bool{}
	weakest, level := math.Inf(1), factory.CheckLevelPositive
	for _, check := range checks {
		normalized, err := normalizePublishedCheck(check)
		if err != nil {
			return ReportData{}, err
		}
		if seen[normalized.ID] {
			return ReportData{}, publishedReportError(fmt.Sprintf("Report check %q once.", normalized.ID))
		}
		seen[normalized.ID] = true
		report.Checks = append(report.Checks, normalized)
		weakest = math.Min(weakest, normalized.Score)
		if publishedCheckSeverity[normalized.Level] > publishedCheckSeverity[level] {
			level = normalized.Level
		}
	}
	report.OverallScore = &weakest
	report.OverallLevel = level
	return report, nil
}

func normalizePublishedCheck(check PublishedCheck) (ReportCheck, error) {
	id := strings.TrimSpace(check.ID)
	if !publishedCheckID.MatchString(id) {
		return ReportCheck{}, publishedReportError("Use lowercase letters, digits, and dashes for each check ID.")
	}
	label := strings.TrimSpace(check.Label)
	if label == "" {
		label = checkLabel(id)
	}
	if utf8.RuneCountInString(label) > publishedCheckLabelMax {
		return ReportCheck{}, publishedReportError(fmt.Sprintf("Keep the label of check %q to %d characters.", id, publishedCheckLabelMax))
	}
	maxScore := check.MaxScore
	if maxScore == 0 {
		maxScore = publishedCheckDefaultMax
	}
	if maxScore != publishedCheckDefaultMax || check.Score < 1 || check.Score > maxScore || math.Trunc(check.Score) != check.Score {
		return ReportCheck{}, publishedReportError(fmt.Sprintf("Score check %q with a whole number from 1 to 5.", id))
	}
	if _, known := publishedCheckSeverity[check.Level]; !known {
		return ReportCheck{}, publishedReportError(fmt.Sprintf("Use positive, caution, or critical as the level of check %q.", id))
	}
	summary := strings.TrimSpace(check.Summary)
	if summary == "" || utf8.RuneCountInString(summary) > publishedCheckSummaryMax {
		return ReportCheck{}, publishedReportError(fmt.Sprintf("Write a summary of 1 to %d characters for check %q.", publishedCheckSummaryMax, id))
	}
	return ReportCheck{ID: id, Label: label, Score: check.Score, MaxScore: maxScore, Summary: summary, Level: check.Level}, nil
}

func publishedReportError(message string) error {
	return errors.New(message)
}
