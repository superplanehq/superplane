package middleware

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/grpc"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/logging"
)

const (
	GitHubAppCreatedRoute    = "github-app-created"
	SentryAppSetupRoute      = "sentry-app-setup"
	JiraOAuthCallbackRoute   = "jira-oauth-callback"
	LinearOAuthCallbackRoute = "linear-oauth-callback"
	IntegrationRequestRoute  = "integration-request"
	NodeWebhookRoute         = "node-webhook"

	publicBadgePathPrefix    = "/api/v1/public/badges/"
	publicArtifactPathPrefix = "/api/v1/public/artifacts/"
)

func LoggingMiddleware(logger *log.Logger) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			requestID := requestIDFromHeader(r)
			w.Header().Set(requestIDHeader, requestID)
			r = withRequestLogFields(r, requestID)
			r = grpc.WithServerErrorReport(r)
			// Use a response writer wrapper to capture status code
			lrw := &loggingResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}

			defer func() {
				recovered := recover()
				duration := time.Since(start)

				if !shouldLogRequest(r.URL.Path) {
					if recovered != nil {
						panic(recovered)
					}
					return
				}

				status := lrw.statusCode
				if recovered != nil && status < http.StatusInternalServerError {
					status = http.StatusInternalServerError
				}

				fields := handledRequestFields(r, status, duration)
				logHandledRequest(logger, r, fields, status)

				if recovered != nil {
					captureHTTPPanic(r, status, recovered)
					panic(recovered)
				}

				if shouldCaptureHTTPError(status) {
					captureHTTPError(r, status)
				}
			}()

			next.ServeHTTP(lrw, r)
		})
	}
}

func handledRequestFields(r *http.Request, status int, duration time.Duration) log.Fields {
	fields := log.Fields{
		"method":      r.Method,
		"path":        redactPathCredentials(r.URL.Path),
		"duration_ms": durationMilliseconds(duration),
		"status":      status,
	}

	if ShowFullLogs() {
		fields["remote"] = r.RemoteAddr
		fields["user_agent"] = r.UserAgent()
	}

	if clientIP := ClientIP(r); clientIP != "" {
		fields["client_ip"] = clientIP
	}
	if forwardedIP := untrustedForwardedIP(r); forwardedIP != "" {
		fields["untrusted_forwarded_ip"] = forwardedIP
	}

	if traceID := cloudTraceID(r); traceID != "" {
		fields["trace_id"] = traceID
	}

	for key, value := range logging.RequestLogFields(r.Context()) {
		if text, ok := value.(string); ok && text == "" {
			continue
		}
		fields[key] = value
	}
	if _, ok := fields["action"]; !ok {
		fields["action"] = r.Method
	}
	if _, ok := fields["object"]; !ok {
		fields["object"] = fields["path"]
	}
	if _, ok := fields["outcome"]; !ok {
		fields["outcome"] = "success"
	}
	if status >= http.StatusBadRequest {
		fields["outcome"] = "failure"
	}
	return fields
}

// Public links and invitations carry credentials in the path, not just the query.
func redactPathCredentials(path string) string {
	root, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if rest != "" && (strings.EqualFold(root, "invite") || strings.EqualFold(root, "invitations")) {
		return "/" + root + "/[redacted]"
	}
	for _, prefix := range []string{
		"/api/v1/invitations/", "/api/v1/invite-links/",
		publicBadgePathPrefix, publicArtifactPathPrefix,
	} {
		suffix, ok := strings.CutPrefix(path, prefix)
		if !ok {
			continue
		}
		_, tail, hasTail := strings.Cut(suffix, "/")
		if hasTail {
			return prefix + "[redacted]/" + tail
		}
		return prefix + "[redacted]"
	}
	return path
}

func logHandledRequest(logger *log.Logger, r *http.Request, fields log.Fields, status int) {
	entry := logger.WithFields(fields)
	message := handledRequestMessage(fields)
	if status < http.StatusInternalServerError {
		entry.Info(message)
		return
	}

	if noted, ok := grpc.NotedServerErrorFrom(r.Context()); ok {
		entry = entry.WithError(noted.Cause)
		for key, value := range noted.Tags {
			entry = entry.WithField(key, value)
		}
	}
	entry.Error(message)
}

func handledRequestMessage(fields log.Fields) string {
	path, _ := fields["path"].(string)
	if path == "" {
		return "handled request"
	}
	return "handled request " + path
}

func durationMilliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}

// ClientIP records the connection peer. Forwarding headers are caller-controlled
// unless a deployment verifies the proxy; they are logged separately as hints.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func untrustedForwardedIP(r *http.Request) string {
	for _, header := range []string{"CF-Connecting-IP", "True-Client-IP", "X-Real-IP"} {
		if ip := net.ParseIP(strings.TrimSpace(r.Header.Get(header))); ip != nil {
			return ip.String()
		}
	}
	if ip := net.ParseIP(rightMostForwardedIP(r.Header.Get("X-Forwarded-For"))); ip != nil {
		return ip.String()
	}
	return ""
}

func rightMostForwardedIP(forwarded string) string {
	parts := strings.Split(forwarded, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if ip := strings.TrimSpace(parts[i]); ip != "" {
			return ip
		}
	}
	return ""
}

// cloudTraceID returns the trace id from the GCP load balancer header.
// Format: TRACE_ID/SPAN_ID;o=TRACE_TRUE
func cloudTraceID(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("X-Cloud-Trace-Context"))
	if header == "" {
		return ""
	}

	traceID, _, _ := strings.Cut(header, "/")
	return strings.TrimSpace(traceID)
}

func captureHTTPPanic(r *http.Request, status int, recovered any) {
	hub := sentry.CurrentHub()
	if hub == nil || hub.Client() == nil {
		return
	}

	hub.WithScope(func(scope *sentry.Scope) {
		setSentryRequest(scope, r, false)
		scope.SetTag("status", strconv.Itoa(status))
		hub.Recover(recovered)
		hub.Flush(2 * time.Second)
	})
}

// shouldCaptureHTTPError reports whether a response status should be sent to Sentry.
func shouldCaptureHTTPError(status int) bool {
	return grpc.ReportableHTTPStatus(status)
}

func captureHTTPError(r *http.Request, status int) {
	hub := sentry.CurrentHub()
	if hub == nil || hub.Client() == nil {
		return
	}

	if grpc.ServerErrorAlreadyReported(r.Context()) {
		return
	}

	noted, hasCause := grpc.NotedServerErrorFrom(r.Context())
	hub.WithScope(func(scope *sentry.Scope) {
		request := setSentryRequest(scope, r, noted.OmitRequestBody)
		scope.SetTag("status", strconv.Itoa(status))
		for key, value := range noted.Tags {
			scope.SetTag(key, value)
		}
		if !hasCause {
			hub.CaptureMessage(fmt.Sprintf("HTTP %d %s", status, request.URL.Path))
			return
		}

		setHandlerMessage(scope, noted.Source)
		hub.CaptureException(noted.Cause)
	})
}

func setSentryRequest(scope *sentry.Scope, r *http.Request, omitRequestBody bool) *http.Request {
	request := requestForSentry(r)
	if omitRequestBody || isPasswordLogin(r) || isNodeWebhookCallback(r) {
		request = requestWithoutBody(request)
		scope.SetRequestBody(nil)
	}
	scope.SetRequest(sanitizeSentryRequest(request))
	return request
}

func isPasswordLogin(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/login"
}

func sanitizeSentryRequest(r *http.Request) *http.Request {
	route := mux.CurrentRoute(r)
	if route == nil {
		return r
	}
	path, err := route.GetPathTemplate()
	if err != nil || path != "/api/v1/public/files/{file_id}" {
		return r
	}

	// The signed download query grants access without an account session.
	clone := r.Clone(r.Context())
	clone.URL.RawQuery = ""
	clone.URL.ForceQuery = false
	clone.RequestURI, _, _ = strings.Cut(clone.RequestURI, "?")
	return clone
}

func requestForSentry(r *http.Request) *http.Request {
	path := r.URL.Path
	redactedPath := redactPathCredentials(path)
	redactPath := redactedPath != path
	isMCPCallback := strings.HasSuffix(path, "/mcp-oauth/callback")
	// Sentry records the query separately from the redacted path.
	redactQuery := isPasswordLogin(r) || isMCPCallback || hasIntegrationOAuthQuery(r) || isNodeWebhookCallback(r) ||
		strings.HasPrefix(path, publicBadgePathPrefix) ||
		strings.HasPrefix(path, publicArtifactPathPrefix) ||
		path == "/auth/magic-code/verify" ||
		isSignInCallback(path)
	isIntegrationCallback := isIntegrationEventCallback(path)
	isForge := isForgeCallback(path)
	if !redactPath && !redactQuery && !isIntegrationCallback && !isForge && len(r.Header.Values("Referer")) == 0 {
		return r
	}

	clone := r.Clone(r.Context())
	// Referrer URLs can contain credentials in paths and redirect parameters.
	clone.Header.Del("Referer")
	if redactPath {
		clone.URL.Path = redactedPath
		clone.URL.RawPath = ""
	}
	if redactQuery {
		clone.URL.RawQuery = ""
		clone.URL.ForceQuery = false
	}
	if isMCPCallback {
		clone.Header.Del("Authorization")
		clone.Header.Del("Cookie")
	}
	if isIntegrationCallback {
		query := clone.URL.Query()
		query.Del("token")
		clone.URL.RawQuery = query.Encode()
	}
	if isForge {
		clone.Header.Del("X-Forge-OAuth-System")
	}
	if redactPath || redactQuery || isIntegrationCallback {
		clone.RequestURI = clone.URL.RequestURI()
	}
	return clone
}

func isNodeWebhookCallback(r *http.Request) bool {
	route := mux.CurrentRoute(r)
	return (route != nil && route.GetName() == NodeWebhookRoute) || strings.HasPrefix(r.URL.Path, "/api/v1/webhooks/")
}

func hasIntegrationOAuthQuery(r *http.Request) bool {
	route := mux.CurrentRoute(r)
	if route == nil {
		return false
	}
	switch route.GetName() {
	case GitHubAppCreatedRoute, SentryAppSetupRoute, JiraOAuthCallbackRoute, LinearOAuthCallbackRoute:
		return true
	case IntegrationRequestRoute:
		// Providers dispatch callbacks by the final path segment on this mount.
		return strings.HasSuffix(r.URL.Path, "/setup") ||
			strings.HasSuffix(r.URL.Path, "/redirect") ||
			strings.HasSuffix(r.URL.Path, "/callback")
	default:
		return false
	}
}

// OAuth and SSO providers return one-time codes and state in the query.
func isSignInCallback(path string) bool {
	return strings.HasPrefix(path, "/auth/") && strings.HasSuffix(path, "/callback")
}

func isIntegrationEventCallback(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/integrations/")
	if !ok {
		return false
	}
	// GCP dispatches these callbacks by path suffix under the integration route.
	id, _, _ := strings.Cut(rest, "/")
	return id != "" && (strings.HasSuffix(rest, "/events") ||
		strings.HasSuffix(rest, "/cloud-build-events") ||
		strings.HasSuffix(rest, "/artifact-push-events") ||
		strings.HasSuffix(rest, "/artifact-analysis-events") ||
		strings.HasSuffix(rest, "/pubsub-events"))
}

func isForgeCallback(path string) bool {
	_, action, _ := strings.Cut(path, "/bitbucket/forge/")
	switch action {
	case "lifecycle", "events", "scheduled", "bootstrap", "uninstall":
		return true
	default:
		return false
	}
}

func requestWithoutBody(r *http.Request) *http.Request {
	if r == nil {
		return nil
	}

	clone := r.Clone(r.Context())
	clone.Body = http.NoBody
	clone.GetBody = nil
	clone.ContentLength = 0
	clone.Form = nil
	clone.PostForm = nil
	clone.MultipartForm = nil
	return clone
}

func setHandlerMessage(scope *sentry.Scope, source error) {
	_, message, ok := grpcerrors.HandlerStatus(source)
	if !ok || message == "" {
		return
	}

	scope.SetExtra("handler_message", message)
}

func shouldLogRequest(path string) bool {
	appEnv := os.Getenv("APP_ENV")

	if appEnv != "development" && appEnv != "test" {
		return true
	}

	if strings.HasPrefix(path, "/src/") ||
		strings.HasPrefix(path, "/node_modules/") {
		return false
	}

	return true
}

func ShowFullLogs() bool {
	appEnv := os.Getenv("APP_ENV")
	return appEnv != "development" && appEnv != "test"
}

type loggingResponseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (lrw *loggingResponseWriter) Unwrap() http.ResponseWriter {
	return lrw.ResponseWriter
}

func (lrw *loggingResponseWriter) WriteHeader(code int) {
	lrw.statusCode = code
	lrw.ResponseWriter.WriteHeader(code)
}

// Implement http.Hijacker interface to support WebSocket upgrades
func (lrw *loggingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := lrw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("the ResponseWriter doesn't support hijacking")
	}
	return hijacker.Hijack()
}

// Flush implements [http.Flusher] so streaming handlers (e.g. NDJSON live logs) work
// when this wrapper is the outermost [http.ResponseWriter] seen by the handler.
func (lrw *loggingResponseWriter) Flush() {
	if f, ok := lrw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
