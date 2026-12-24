package middleware

import (
	"net/http"
	"strings"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const githubDeliveryHeader = "X-Github-Delivery"

// GitHubDeliveryID returns only a delivery ID in GitHub's UUID format.
func GitHubDeliveryID(r *http.Request) string {
	values := r.Header.Values(githubDeliveryHeader)
	if len(values) != 1 || len(values[0]) != 36 || uuid.Validate(values[0]) != nil {
		return ""
	}
	return values[0]
}

// SetWebhookSentryRequest attaches an allowlisted summary of a webhook request.
func SetWebhookSentryRequest(scope *sentry.Scope, r *http.Request, route string) {
	// Clear the inherited request so the SDK cannot attach its buffered body.
	scope.SetRequest(nil)
	if r == nil {
		return
	}

	summary := &sentry.Request{Method: r.Method, URL: route}
	if deliveryID := GitHubDeliveryID(r); deliveryID != "" {
		summary.Headers = map[string]string{githubDeliveryHeader: deliveryID}
	}
	scope.AddEventProcessor(func(event *sentry.Event, _ *sentry.EventHint) *sentry.Event {
		event.Request = summary
		return event
	})
}

// WebhookSentryRoute returns the matched webhook route without request identifiers.
func WebhookSentryRoute(r *http.Request) string {
	if r == nil {
		return ""
	}
	route := mux.CurrentRoute(r)
	if route == nil {
		return ""
	}
	template, err := route.GetPathTemplate()
	if err != nil {
		return ""
	}
	if template == "/api/v1/polar/webhooks" {
		return template
	}

	if route.GetName() == IntegrationRequestRoute {
		// Providers dispatch by the final path segment. Retain only known suffixes.
		segment := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		switch segment {
		case "events", "cloud-build-events", "artifact-push-events", "artifact-analysis-events", "pubsub-events", "webhook", "interactions", "messages":
			return template + "/" + segment
		}
		return ""
	}

	for _, suffix := range []string{
		"/webhooks/{webhookID}", "/github/app/webhook", "/sentry/app/webhook", "/linear/webhook",
		"/bitbucket/forge/lifecycle", "/bitbucket/forge/events", "/bitbucket/forge/scheduled",
		"/bitbucket/forge/bootstrap", "/bitbucket/forge/uninstall",
	} {
		if strings.HasSuffix(template, suffix) {
			return template
		}
	}
	return ""
}
