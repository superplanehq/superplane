package runner

import (
	"testing"

	"github.com/superplanehq/superplane/pkg/runners/api"
)

func TestOutputRedactorPublicationText(t *testing.T) {
	redactor := NewOutputRedactor(api.TaskPayload{Environment: []api.EnvironmentVariable{
		{Name: "SHORT_API_KEY", Value: "rMq8kf27"},
		{Name: "REFERENCE_API_KEY", Value: "fixture~url-search-value"},
		{Name: "SPACED_API_KEY", Value: "fixture~with space"},
		{Name: "CUSTOM_LLM_BASE_URL", Value: "https://account:fixture%40provider-password@example.com/v1"},
		{Name: "CUSTOM_LLM_API_TYPE", Value: "openai"},
	}})
	if redactor == nil {
		t.Fatal("expected credential coverage")
	}
	for _, test := range []struct{ name, text, want string }{
		{"short URL credential", "Check [report](https://example.com/report-rMq8kf27_details) and report-rMq8kf27_details.txt", "Check [report](https://example.com/report-[REDACTED]_details) and report-rMq8kf27_details.txt"},
		{"encoded query value", "Check https://example.com/report?reference=fixture%7Eurl-search-value&view=issue%20details", "Check https://example.com/report?reference=[REDACTED]&view=issue%20details"},
		{"form encoding", "Check https://example.com/report?reference=fixture%7Ewith+space", "Check https://example.com/report?reference=[REDACTED]"},
		{"encoded path and fragment", "Check https://example.com/%72Mq8kf27#fixture%7eurl-search-value", "Check https://example.com/[REDACTED]#[REDACTED]"},
		{"provider credentials", "Rotate fixture@provider-password and update https://account:fixture%40provider-password@example.com/v1 for openai", "Rotate [REDACTED] and update [REDACTED] for openai"},
		{"clean link", "Check [status](https://example.com/status?q=a%7Eb#details)", "Check [status](https://example.com/status?q=a%7Eb#details)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := redactor.RedactText(test.text); got != test.want {
				t.Errorf("redacted text = %q, want %q", got, test.want)
			}
		})
	}
}
