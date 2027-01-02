package public

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/grpc"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/integrations/sentry"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/mcpserver"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/oidc"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	pbActions "github.com/superplanehq/superplane/pkg/protos/actions"
	pbAdminEnterprise "github.com/superplanehq/superplane/pkg/protos/admin/enterprise_features"
	pbAdminKeys "github.com/superplanehq/superplane/pkg/protos/admin/keys"
	pbAdminOrganizations "github.com/superplanehq/superplane/pkg/protos/admin/organizations"
	pbAdminRunners "github.com/superplanehq/superplane/pkg/protos/admin/runners"
	pbAdminSSO "github.com/superplanehq/superplane/pkg/protos/admin/sso"
	pbAdminTemplates "github.com/superplanehq/superplane/pkg/protos/admin/workspace_templates"
	pbAPIKeys "github.com/superplanehq/superplane/pkg/protos/api_keys"
	pbCanvases "github.com/superplanehq/superplane/pkg/protos/canvases"
	pbFactories "github.com/superplanehq/superplane/pkg/protos/factories"
	pbFiles "github.com/superplanehq/superplane/pkg/protos/files"
	pbGroups "github.com/superplanehq/superplane/pkg/protos/groups"
	pbIntegrations "github.com/superplanehq/superplane/pkg/protos/integrations"
	pbMe "github.com/superplanehq/superplane/pkg/protos/me"
	pbOrg "github.com/superplanehq/superplane/pkg/protos/organizations"
	pbRoles "github.com/superplanehq/superplane/pkg/protos/roles"
	pbSecret "github.com/superplanehq/superplane/pkg/protos/secrets"
	pbSSO "github.com/superplanehq/superplane/pkg/protos/sso"
	pbTriggers "github.com/superplanehq/superplane/pkg/protos/triggers"
	pbUsers "github.com/superplanehq/superplane/pkg/protos/users"
	pbWidgets "github.com/superplanehq/superplane/pkg/protos/widgets"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/public/ws"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"github.com/superplanehq/superplane/pkg/web"
	"github.com/superplanehq/superplane/pkg/web/assets"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gorilla/mux/otelmux"
	"go.opentelemetry.io/otel/attribute"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// Event payload can be up to 512k in size
	MaxEventSize = config.MaxWebhookPayloadSize

	// The size of the stage execution outputs can be up to 4k
	MaxExecutionOutputsSize = 4 * 1024
)

type Server struct {
	abuseRules            *models.AccountAbuseRules
	httpServer            *http.Server
	encryptor             crypto.Encryptor
	registry              *registry.Registry
	githubAppManifestHTTP core.HTTPContext
	jwt                   *jwt.Signer
	oidcProvider          oidc.Provider
	authService           authorization.Authorization
	timeoutHandlerTimeout time.Duration
	upgrader              *websocket.Upgrader
	Router                *mux.Router
	adminRouter           *mux.Router
	publicRouter          *mux.Router
	billingHTTPRegistrar  billing.HTTPRegistrar
	BasePath              string
	BaseURL               string
	WebhooksBaseURL       string
	wsHub                 *ws.Hub
	authHandler           *authentication.Handler
	sso                   enterprise.SSO
	isDev                 bool
	licenseService        *licensing.Service
	codexTokenRefresh     func(context.Context, string) (runner.CodexTokenSet, error)
	pullRequestPublisher  factoryactions.TaskPullRequestPublisher
	mcpRegistrationLimit  int
	planningBodyLimits    planningBodyLimits
}

// SetLicenseService connects the installation license. Without it, the server
// runs in Community mode and grants no Enterprise features.
func (s *Server) SetLicenseService(service *licensing.Service) {
	s.licenseService = service
}

func (s *Server) entitlements() licensing.Entitlements {
	if s.licenseService == nil {
		return licensing.Community
	}

	return s.licenseService
}

// WebsocketHub returns the websocket hub for this server
func (s *Server) WebsocketHub() *ws.Hub {
	return s.wsHub
}

type otelMetricRouteContextKey struct{}

type otelMetricRoute struct {
	pattern string
}

/*
 * withOtelMetricRoute creates a request-scoped holder for the final metric route.
 * This is needed for grpc-gateway endpoints, where the outer Gorilla route only sees
 * a broad PathPrefix such as /api/v1/canvases, while grpc-gateway knows the exact
 * proto-backed template such as /api/v1/canvases/{canvas_id}/versions/{version_id}.
 */
func withOtelMetricRoute(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(
		r.Context(),
		otelMetricRouteContextKey{},
		&otelMetricRoute{},
	))
}

func setOtelMetricRoute(ctx context.Context, pattern string) {
	if pattern == "" {
		return
	}

	route, ok := ctx.Value(otelMetricRouteContextKey{}).(*otelMetricRoute)
	if !ok || route == nil {
		return
	}

	route.pattern = pattern
}

func getOtelMetricRoute(ctx context.Context) string {
	route, ok := ctx.Value(otelMetricRouteContextKey{}).(*otelMetricRoute)
	if !ok || route == nil {
		return ""
	}

	return route.pattern
}

func resolveCriticalHTTPRoute(r *http.Request) string {
	route := getOtelMetricRoute(r.Context())
	if route != "" {
		return route
	}

	if r.Pattern != "" {
		return r.Pattern
	}

	currentRoute := mux.CurrentRoute(r)
	if currentRoute != nil {
		routeTemplate, err := currentRoute.GetPathTemplate()
		if err == nil {
			return routeTemplate
		}
	}

	return ""
}

func NewServer(
	encryptor crypto.Encryptor,
	registry *registry.Registry,
	jwtSigner *jwt.Signer,
	oidcProvider oidc.Provider,
	basePath string,
	baseURL string,
	webhooksBaseURL string,
	appEnv string,
	templateDir string,
	authorizationService authorization.Authorization,
	blockSignup bool,
	sso enterprise.SSO,
	middlewares ...mux.MiddlewareFunc,
) (*Server, error) {

	// Initialize OAuth providers from environment variables
	passwordLoginEnabled := os.Getenv("ENABLE_PASSWORD_LOGIN") == "yes"
	magicCodeEnabled := os.Getenv("ENABLE_MAGIC_CODE_LOGIN") == "yes"
	authHandler := authentication.NewHandler(jwtSigner, authorizationService, appEnv, templateDir, blockSignup, passwordLoginEnabled, magicCodeEnabled)
	if sso != nil {
		authHandler.SetSSO(authenticationSSOHooks{sso: sso})
	}
	providers := getOAuthProviders()
	authHandler.InitializeProviders(providers)

	rules, err := models.ParseAccountAbuseRules(os.Getenv("ACCOUNT_ABUSE_RULES"))
	if err != nil {
		return nil, err
	}
	server := &Server{
		abuseRules:            rules,
		BaseURL:               baseURL,
		WebhooksBaseURL:       webhooksBaseURL,
		BasePath:              basePath,
		wsHub:                 ws.NewHub(),
		authHandler:           authHandler,
		sso:                   sso,
		isDev:                 appEnv == "development",
		timeoutHandlerTimeout: 15 * time.Second,
		encryptor:             encryptor,
		jwt:                   jwtSigner,
		oidcProvider:          oidcProvider,
		registry:              registry,
		pullRequestPublisher:  factoryactions.NewTaskPullRequestPublisher(),
		authService:           authorizationService,
		planningBodyLimits:    defaultPlanningBodyLimits(),
		upgrader: &websocket.Upgrader{
			CheckOrigin:     makeOriginChecker(getAllowedOrigins()),
			ReadBufferSize:  1024,
			WriteBufferSize: 1024,
		},
	}
	if registry != nil {
		server.githubAppManifestHTTP = registry.HTTPContext()
	}

	server.timeoutHandlerTimeout = 15 * time.Second
	sentry.EnableHostedInstallBind(encryptor)
	eventdistributer.SetPublicBoardBroadcaster(server.wsHub, broadcastPublicFactoryBoard)
	server.InitRouter(middlewares...)
	return server, nil
}

func (s *Server) organizationAuth() mux.MiddlewareFunc {
	if s.sso == nil {
		return middleware.OrganizationAuthMiddleware(s.jwt)
	}
	return middleware.OrganizationAuthMiddleware(s.jwt, s.sso)
}

type authenticationSSOHooks struct {
	sso enterprise.SSO
}

func (h authenticationSSOHooks) ActiveConnectionExists(ctx context.Context) (bool, error) {
	return h.sso.ActiveConnectionExists(ctx)
}

func (h authenticationSSOHooks) EndSession(ctx context.Context, accountID string, ssoClaim string) (string, bool) {
	id, err := uuid.Parse(accountID)
	if err != nil {
		return "", false
	}
	return h.sso.LogoutRedirect(ctx, id, enterprise.SSOAccessSession{AccountID: id, SSO: ssoClaim})
}

func getOAuthProviders() map[string]authentication.ProviderConfig {
	baseURL := getBaseURL()
	providers := make(map[string]authentication.ProviderConfig)

	// GitHub
	if githubKey := os.Getenv("GITHUB_CLIENT_ID"); githubKey != "" {
		if githubSecret := os.Getenv("GITHUB_CLIENT_SECRET"); githubSecret != "" {
			providers["github"] = authentication.ProviderConfig{
				Key:         githubKey,
				Secret:      githubSecret,
				CallbackURL: fmt.Sprintf("%s/auth/github/callback", baseURL),
			}
		}
	}

	// Google
	if googleKey := os.Getenv("GOOGLE_CLIENT_ID"); googleKey != "" {
		if googleSecret := os.Getenv("GOOGLE_CLIENT_SECRET"); googleSecret != "" {
			providers["google"] = authentication.ProviderConfig{
				Key:         googleKey,
				Secret:      googleSecret,
				CallbackURL: fmt.Sprintf("%s/auth/google/callback", baseURL),
			}
		}
	}

	if bitbucketKey := os.Getenv("BITBUCKET_CLIENT_ID"); bitbucketKey != "" {
		if bitbucketSecret := os.Getenv("BITBUCKET_CLIENT_SECRET"); bitbucketSecret != "" {
			providers["bitbucket"] = authentication.ProviderConfig{
				Key:         bitbucketKey,
				Secret:      bitbucketSecret,
				CallbackURL: fmt.Sprintf("%s/auth/bitbucket/callback", baseURL),
			}
		}
	}
	return providers
}

func newGRPCGatewayMarshaler() runtime.Marshaler {
	// Keep parity with grpc-gateway's default marshaler configuration
	// (HTTPBodyMarshaler + JSONPb + EmitUnpopulated=true), but reject unknown
	// request fields by setting DiscardUnknown=false.
	//
	// Note: because this is an explicit override, grpc-gateway default option
	// changes in future upgrades are not picked up automatically.
	return &runtime.HTTPBodyMarshaler{
		Marshaler: &runtime.JSONPb{
			MarshalOptions: protojson.MarshalOptions{
				EmitUnpopulated: true,
			},
			UnmarshalOptions: protojson.UnmarshalOptions{
				DiscardUnknown: false,
			},
		},
	}
}

func (s *Server) RegisterGRPCGateway(services *grpc.Services) error {
	if services == nil {
		return fmt.Errorf("grpc services are required")
	}

	ctx := context.Background()

	authorizer := authorization.NewGatewayAuthorizer(s.authService).WithEntitlements(s.entitlements())

	var grpcGatewayMux *runtime.ServeMux
	grpcGatewayMux = runtime.NewServeMux(
		runtime.WithMarshalerOption(runtime.MIMEWildcard, newGRPCGatewayMarshaler()),
		runtime.WithForwardResponseOption(middleware.GatewayForwardResponseTraceOption()),
		runtime.WithForwardResponseOption(grpc.AuditGatewayResponse),
		runtime.WithIncomingHeaderMatcher(headersMatcher),
		runtime.WithMiddlewares(
			middleware.GatewayRouteProbe,
			grpc.GatewayRecoveryMiddleware(),
			restrictCLICredentialIssuance,
			grpc.GatewayAuthorizationMiddleware(authorizer),
		),
		runtime.WithErrorHandler(grpc.SanitizedGatewayErrorHandler),
		runtime.WithRoutingErrorHandler(middleware.GatewayRoutingError),
		runtime.WithMetadata(func(ctx context.Context, _ *http.Request) metadata.MD {
			/*
			 * grpc-gateway annotates the matched HTTP path template in the request context.
			 * We copy it into the request-scoped holder so otelmux can use it later when
			 * recording metrics for the outer HTTP request.
			 */
			grpc.RecordGatewayRequest(ctx)
			pattern, ok := runtime.HTTPPathPattern(ctx)
			if ok {
				setOtelMetricRoute(ctx, pattern)
			}

			return nil
		}),
		runtime.SetQueryParameterParser(&grpc.QueryParser{}),
	)

	err := pbUsers.RegisterUsersHandlerServer(ctx, grpcGatewayMux, services.Users)
	if err != nil {
		return err
	}

	err = pbGroups.RegisterGroupsHandlerServer(ctx, grpcGatewayMux, services.Groups)
	if err != nil {
		return err
	}

	err = pbRoles.RegisterRolesHandlerServer(ctx, grpcGatewayMux, services.Roles)
	if err != nil {
		return err
	}

	err = pbOrg.RegisterOrganizationsHandlerServer(ctx, grpcGatewayMux, services.Organizations)
	if err != nil {
		return err
	}

	err = pbIntegrations.RegisterIntegrationsHandlerServer(ctx, grpcGatewayMux, services.Integrations)
	if err != nil {
		return err
	}

	err = pbSecret.RegisterSecretsHandlerServer(ctx, grpcGatewayMux, services.Secrets)
	if err != nil {
		return err
	}

	err = pbMe.RegisterMeHandlerServer(ctx, grpcGatewayMux, services.Me)
	if err != nil {
		return err
	}

	err = pbSSO.RegisterSSOHandlerServer(ctx, grpcGatewayMux, services.SSOAPI)
	if err != nil {
		return err
	}

	err = pbActions.RegisterActionsHandlerServer(ctx, grpcGatewayMux, services.Actions)
	if err != nil {
		return err
	}

	err = pbTriggers.RegisterTriggersHandlerServer(ctx, grpcGatewayMux, services.Triggers)
	if err != nil {
		return err
	}

	err = pbWidgets.RegisterWidgetsHandlerServer(ctx, grpcGatewayMux, services.Widgets)
	if err != nil {
		return err
	}

	err = pbCanvases.RegisterCanvasesHandlerServer(ctx, grpcGatewayMux, services.Canvases)
	if err != nil {
		return err
	}

	err = pbFactories.RegisterFactoriesHandlerServer(ctx, grpcGatewayMux, services.Factories)
	if err != nil {
		return err
	}

	err = pbFiles.RegisterFilesHandlerServer(ctx, grpcGatewayMux, services.Files)
	if err != nil {
		return err
	}

	err = pbAPIKeys.RegisterApiKeysHandlerServer(ctx, grpcGatewayMux, services.APIKeys)
	if err != nil {
		return err
	}

	adminGatewayMux := runtime.NewServeMux(
		runtime.WithMarshalerOption(runtime.MIMEWildcard, newGRPCGatewayMarshaler()),
		runtime.WithForwardResponseOption(middleware.GatewayForwardResponseTraceOption()),
		runtime.WithForwardResponseOption(grpc.AuditGatewayResponse),
		runtime.WithIncomingHeaderMatcher(headersMatcher),
		runtime.WithMiddlewares(grpc.GatewayRecoveryMiddleware()),
		runtime.WithErrorHandler(grpc.SanitizedGatewayErrorHandler),
		runtime.WithRoutingErrorHandler(middleware.GatewayRoutingError),
		runtime.WithMetadata(func(ctx context.Context, _ *http.Request) metadata.MD {
			grpc.RecordGatewayRequest(ctx)
			pattern, ok := runtime.HTTPPathPattern(ctx)
			if ok {
				setOtelMetricRoute(ctx, pattern)
			}
			return nil
		}),
		runtime.SetQueryParameterParser(&grpc.QueryParser{}),
	)
	if err := pbAdminRunners.RegisterRunnersHandlerServer(ctx, adminGatewayMux, services.AdminRunners); err != nil {
		return err
	}
	if err := pbAdminTemplates.RegisterWorkspaceTemplatesHandlerServer(ctx, adminGatewayMux, services.AdminWorkspaceTemplates); err != nil {
		return err
	}
	if err := pbAdminKeys.RegisterKeysHandlerServer(ctx, adminGatewayMux, services.AdminKeys); err != nil {
		return err
	}
	if err := pbAdminOrganizations.RegisterAdminOrganizationsHandlerServer(ctx, adminGatewayMux, services.AdminOrganizations); err != nil {
		return err
	}
	if err := pbAdminEnterprise.RegisterEnterpriseFeaturesHandlerServer(ctx, adminGatewayMux, services.AdminEnterpriseFeatures); err != nil {
		return err
	}
	if err := pbAdminSSO.RegisterAdminSSOHandlerServer(ctx, adminGatewayMux, services.AdminSSO); err != nil {
		return err
	}
	adminGatewayHandler := s.grpcGatewayAccountHandler(adminGatewayMux)
	s.adminRouter.PathPrefix("/installation/fleets").Handler(adminGatewayHandler)
	s.adminRouter.PathPrefix("/installation/workspace-templates").Handler(adminGatewayHandler)
	s.adminRouter.PathPrefix("/installation/keys").Handler(adminGatewayHandler)
	// Define all new admin organization endpoints in protos/admin/organizations.proto.
	// Keep existing HTTP handlers until they migrate to the admin gRPC gateway.
	s.adminRouter.Handle("/organizations/{id}", adminGatewayHandler).Methods("DELETE")
	s.adminRouter.Handle("/organizations/{organization_id}/enterprise-features", adminGatewayHandler).Methods(http.MethodGet, http.MethodPut)
	s.adminRouter.PathPrefix("/installation/enterprise-features").Handler(adminGatewayHandler)
	s.adminRouter.Handle("/installation/license/activations", adminGatewayHandler).Methods(http.MethodGet)
	s.adminRouter.Handle("/organizations/{organization_id}/sso", adminGatewayHandler).Methods(http.MethodGet)
	s.adminRouter.Handle("/organizations/{organization_id}/sso/disable", adminGatewayHandler).Methods(http.MethodPost)
	s.adminRouter.Handle("/organizations/{organization_id}/sso/domains/{domain_id}/verify", adminGatewayHandler).Methods(http.MethodPost)

	// Public health check
	s.Router.HandleFunc("/api/v1/canvases/is-alive", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}).Methods("GET")

	s.Router.HandleFunc("/api/v1/runner/codex-subscription/credentials", s.handleRunnerCodexSubscriptionCredentials).Methods("GET")
	s.Router.HandleFunc("/api/v1/runner/codex-subscription/checkpoint", s.handleRunnerCodexSubscriptionCheckpoint).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/codex-subscription/progress", s.handleRunnerCodexSubscriptionProgress).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/codex-subscription/refresh", s.handleRunnerCodexSubscriptionRefresh).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/claude-subscription/catalog", s.handleRunnerClaudeSubscriptionCatalog).Methods(http.MethodGet, http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/claude-subscription/progress", s.handleRunnerClaudeSubscriptionProgress).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/claude-subscription/code", s.handleRunnerClaudeSubscriptionCode).Methods(http.MethodGet, http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/claude-subscription/checkpoint", s.handleRunnerClaudeSubscriptionCheckpoint).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/wait", s.handleRunnerPlanningWait).Methods("GET")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/specs", s.handleRunnerPlanningSpec).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/updates", s.handleRunnerPlanningUpdate).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/clarity", s.handleRunnerPlanningClarity).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/confidence", s.handleRunnerPlanningConfidence).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/surveys", s.handleRunnerPlanningSurvey).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/agent-messages", s.handleRunnerPlanningAgentMessage).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/suggest-owners", s.handleRunnerPlanningSuggestOwners).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/owner", s.handleRunnerPlanningAssignOwner).Methods("POST")
	s.Router.HandleFunc("/api/v1/runner/planning-sessions/activities/{activity_id}", s.handleRunnerPlanningActivity).Methods("PUT")
	s.Router.HandleFunc("/api/v1/runner/tasks/suggest-owners", s.handleRunnerTaskSuggestOwners).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/tasks/owner", s.handleRunnerTaskAssignOwner).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/integrations/{provider}/actions/{method}", s.handleRunnerIntegrationAction).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/tools", s.handleRunnerTools).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/tasks", s.handleRunnerListTasks).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/tasks", s.handleRunnerCreateTask).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/tasks/import-pull-request", s.handleRunnerImportPullRequest).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/get", s.handleRunnerGetTask).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/task/labels", s.handleRunnerListTaskLabels).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/task/labels", s.handleRunnerUpdateTaskLabels).Methods(http.MethodPatch)
	s.Router.HandleFunc("/api/v1/runner/task/close", s.handleRunnerCloseTask).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/move", s.handleRunnerMoveTask).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/attach", s.handleRunnerAttachTask).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/members", s.handleRunnerListMembers).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/checks", s.handleRunnerListChecks).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/task/checks", s.handleRunnerAddChecks).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/checks", s.handleRunnerRemoveChecks).Methods(http.MethodDelete)
	s.Router.HandleFunc("/api/v1/runner/task/artifacts", s.handleRunnerListArtifacts).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/task/artifact", s.handleRunnerGetArtifact).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/task/artifacts", s.handleRunnerRemoveArtifact).Methods(http.MethodDelete)
	s.Router.HandleFunc("/api/v1/runner/task/suggest-owners", s.handleRunnerGlobalSuggestOwners).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/owner", s.handleRunnerGlobalAssignOwner).Methods(http.MethodPut)
	s.Router.HandleFunc("/api/v1/runner/task/plan", s.handleRunnerGlobalPlanUpdate).Methods(http.MethodPut)
	s.Router.HandleFunc("/api/v1/runner/task/merge-checks", s.handleRunnerGlobalMergeCheck).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/artifacts", s.handleRunnerGlobalArtifactUpload).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/links", s.handleRunnerGlobalArtifactLink).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/markdown", s.handleRunnerGlobalArtifactMarkdown).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/pull-requests", s.handleRunnerListPullRequests).Methods(http.MethodGet)
	s.Router.HandleFunc("/api/v1/runner/task/pull-requests", s.handleRunnerOpenPullRequest).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/pull-requests/review-candidates", runnerGitHubPullRequestHandler(s, runner.ScopeReviewCandidates, listRunnerReviewCandidates)).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/pull-requests/reviewers", runnerGitHubPullRequestHandler(s, runner.ScopeEnsureReviewers, ensureRunnerReviewers)).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/pull-requests/comments", runnerGitHubPullRequestHandler(s, runner.ScopeCommentPullRequest, addRunnerPullRequestComment)).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/pull-requests/close", runnerGitHubPullRequestHandler(s, runner.ScopeClosePullRequest, closeRunnerPullRequest)).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/task/pull-requests/merge", runnerGitHubPullRequestHandler(s, runner.ScopeMergePullRequest, mergeRunnerPullRequest)).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/artifacts", s.handleRunnerArtifactUpload).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/artifacts/links", s.handleRunnerArtifactLink).Methods(http.MethodPost)
	s.Router.HandleFunc("/api/v1/runner/artifacts/markdown", s.handleRunnerArtifactMarkdown).Methods(http.MethodPost)

	s.Router.Handle(
		"/api/v1/canvases/{canvas_id}/node-executions/{execution_id}/runner-live-logs/session",
		s.organizationAuth()(http.HandlerFunc(s.handleRunnerLiveLogSession)),
	).Methods("GET")
	s.Router.Handle(
		"/api/v1/canvases/{canvas_id}/node-executions/{execution_id}/runner-logs",
		s.organizationAuth()(http.HandlerFunc(s.handleRunnerTaskLogs)),
	).Methods(http.MethodGet)

	// These handlers accept browser sessions as well as API credentials.
	protectOrigin := http.NewCrossOriginProtection().Handler
	authenticateOrganization := s.organizationAuth()
	orgAuthMiddleware := func(next http.Handler) http.Handler {
		return protectOrigin(authenticateOrganization(next))
	}

	//
	// This is not part of the proto APIs and gRPC gateway route,
	// because of how we need to handle the file streaming.
	// There is no good way to handle that through the gRPC gateway,
	// so we need to lift that endpoint here instead.
	//
	s.Router.Handle(
		"/api/v1/canvases/{canvas_id}/file",
		orgAuthMiddleware(http.HandlerFunc(s.handleRepositoryFileDownload)),
	).Methods(http.MethodGet)

	s.Router.Handle(
		"/api/v1/files/{file_id}/content",
		orgAuthMiddleware(http.HandlerFunc(s.handleFileContentUpload)),
	).Methods(http.MethodPut)

	s.Router.Handle(
		"/api/v1/me/feedback",
		orgAuthMiddleware(http.HandlerFunc(s.handleSubmitFeedback)),
	).Methods(http.MethodPost)

	protectedGRPCHandler := middleware.TrackGatewayRoutes(grpcGatewayMux, orgAuthMiddleware(s.organizationGatewayHandler(grpcGatewayMux)))
	s.registerAutomationRoutes(orgAuthMiddleware, authorizer)

	accountAuthMiddleware := middleware.AccountAuthMiddleware(s.jwt)
	protectedAccountGRPCHandler := protectOrigin(accountAuthMiddleware(s.grpcGatewayAccountHandler(grpcGatewayMux)))

	s.Router.PathPrefix("/api/v1/sso").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/users").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/groups").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/roles").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/canvases").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/organizations").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/invite-links").Handler(protectedAccountGRPCHandler)
	s.Router.PathPrefix("/api/v1/invitations").Handler(protectedAccountGRPCHandler)
	s.Router.PathPrefix("/api/v1/integrations").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/secrets").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/me").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/actions").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/triggers").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/widgets").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/api-keys").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/workflows").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/workspace-templates").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/workspace-setups").Handler(protectedGRPCHandler)
	s.Router.Handle("/api/v1/model-sources", protectedGRPCHandler).Methods(http.MethodGet)
	s.Router.Handle("/api/v1/factories/{factory_id}/agent-resources/{resource_id}/oauth:start",
		orgAuthMiddleware(s.requireMCPOAuthSession(s.organizationGatewayHandler(grpcGatewayMux))),
	).Methods(http.MethodPost)
	s.Router.PathPrefix("/api/v1/factories").Handler(protectedGRPCHandler)
	s.Router.PathPrefix("/api/v1/runs/").Handler(protectedGRPCHandler)

	return nil
}

func headersMatcher(key string) (string, bool) {
	switch key {
	case "Grpc-Metadata-X-User-Id", "Grpc-Metadata-X-Organization-Id", "Grpc-Metadata-X-Account-Id", "Grpc-Metadata-X-Token-Scopes", "Grpc-Metadata-X-Support-Session":
		return "", false
	case "X-User-Id", "X-Organization-Id", "X-Account-Id", "X-Support-Session":
		return key, true
	case "X-Token-Scopes":
		return key, true
	default:
		return runtime.DefaultHeaderMatcher(key)
	}
}

func (s *Server) organizationGatewayHandler(gateway http.Handler) http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := middleware.GetUserFromContext(r.Context())
		if !ok {
			http.Error(w, "User not found in context", http.StatusUnauthorized)
			return
		}

		r2 := middleware.CloneGatewayRequest(r)
		r2.Header = r.Header.Clone()
		r2.Header.Set("x-User-id", user.ID.String())
		r2.Header.Set("x-Organization-id", user.OrganizationID.String())
		r2.Header.Del("x-account-id")
		if user.AccountID != nil {
			r2.Header.Set("x-account-id", user.AccountID.String())
		}

		//
		// Remove the scoped token scopes from the request header,
		// to not allow them to be spoofed by the client.
		//
		r2.Header.Del("x-Token-Scopes")

		r2.Header.Del("x-Support-Session")
		if middleware.IsSupportSessionActive(r) {
			r2.Header.Set("x-Support-Session", "true")
		}

		scopedClaims, ok := middleware.GetScopedTokenClaimsFromContext(r.Context())
		if ok {
			scopes, err := json.Marshal(scopedClaims.Scopes)
			if err != nil {
				http.Error(w, "Failed to encode scoped token scopes", http.StatusInternalServerError)
				return
			}
			r2.Header.Set("x-Token-Scopes", string(scopes))
		}
		if user.HasAPIKeyCanvasScope() {
			scopes, err := json.Marshal(apiKeyCanvasScopes(user.APIKeyCanvasIDs))
			if err != nil {
				http.Error(w, "Failed to encode API key scopes", http.StatusInternalServerError)
				return
			}
			r2.Header.Add("x-Token-Scopes", string(scopes))
		}

		middleware.TraceGatewayServe(r.Context(), w, gateway, r2.WithContext(r.Context()))
	})
}

func apiKeyCanvasScopes(canvasIDs []string) []string {
	return jwt.ScopesFromPermissions([]jwt.Permission{
		{ResourceType: "canvases", Action: "read", Resources: canvasIDs},
		{ResourceType: "canvases", Action: "update", Resources: canvasIDs},
		{ResourceType: "canvases", Action: "update_version", Resources: canvasIDs},
		{ResourceType: "canvases", Action: "delete", Resources: canvasIDs},
	})
}

func (s *Server) grpcGatewayAccountHandler(grpcGatewayMux *runtime.ServeMux) http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := middleware.CloneGatewayRequest(r)
		if middleware.IsFleetManagerRequest(r.Context()) {
			middleware.TraceGatewayServe(r.Context(), w, grpcGatewayMux, r2.WithContext(r.Context()))
			return
		}
		account, ok := middleware.GetAccountFromContext(r.Context())
		if !ok {
			http.Error(w, "Account not found in context", http.StatusUnauthorized)
			return
		}

		r2.Header = r.Header.Clone()
		r2.Header.Del("x-user-id")
		r2.Header.Del("x-organization-id")
		r2.Header.Set("x-account-id", account.ID.String())
		middleware.TraceGatewayServe(r.Context(), w, grpcGatewayMux, r2.WithContext(r.Context()))
	})
}

// RegisterOpenAPIHandler adds handlers to serve the OpenAPI specification and Swagger UI
func (s *Server) RegisterOpenAPIHandler() {
	swaggerFilesPath := os.Getenv("SWAGGER_BASE_PATH")
	if swaggerFilesPath == "" {
		log.Errorf("SWAGGER_BASE_PATH is not set")
		return
	}

	if _, err := os.Stat(swaggerFilesPath); os.IsNotExist(err) { // #nosec G703 -- the path comes from trusted server configuration.
		log.Errorf("API documentation directory %s does not exist", swaggerFilesPath)
		return
	}

	s.Router.HandleFunc(s.BasePath+"/docs", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, swaggerFilesPath+"/swagger-ui.html") // #nosec G703 -- the configured directory is combined with a fixed filename.
	})

	s.Router.HandleFunc(s.BasePath+"/docs/superplane.swagger.json", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, swaggerFilesPath+"/superplane.swagger.json") // #nosec G703 -- the configured directory is combined with a fixed filename.
	})

	log.Infof("OpenAPI specification available at %s", swaggerFilesPath)
	log.Infof("Swagger UI available at %s", swaggerFilesPath)
	log.Infof("Raw API JSON available at %s", swaggerFilesPath+"/superplane.swagger.json")
}

// RegisterWebSocketRoutes registers the live update endpoints.
func (s *Server) RegisterWebSocketRoutes() {
	log.Info("Registering websocket routes")

	authenticate := s.organizationAuth()
	protected := func(handler http.HandlerFunc) http.Handler {
		return authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A device credential is valid only on requests that recheck its session.
			if middleware.IsCLISession(r.Context()) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			handler(w, r)
		}))
	}

	// WebSocket endpoint - protected by organization scoped authentication
	s.Router.Handle(
		"/ws/{workflowId}",
		protected(s.handleWebSocket),
	)

	// Factory WebSocket: org-scoped work-order updates for a single factory.
	s.Router.Handle(
		"/ws/factories/{factoryId}",
		protected(s.handleFactoryWebSocket),
	)

	// Public line board. The message is only board_changed.
	s.Router.HandleFunc(
		"/ws/public/organizations/{org}/workspaces/{key}/lines/{lineId}",
		s.handlePublicFactoryBoardWebSocket,
	).Methods(http.MethodGet)

	// User notifications WebSocket: live alerts for the authenticated user.
	s.Router.Handle(
		"/ws/users/notifications",
		protected(s.handleUserNotificationsWebSocket),
	)
	s.Router.Handle(
		"/ws/integrations/webhook-setup",
		protected(s.handleWebhookSetupWebSocket),
	)
}

func (s *Server) RegisterWebRoutes(webBasePath string) {
	log.Infof("Registering web routes with base path: %s", webBasePath)

	registerUnknownAPINotFound(s.Router)

	//
	// In development mode, we proxy to the Vite dev server.
	//
	if s.isDev {
		log.Info("Running in development mode - proxying to Vite dev server for web app")
		s.setupDevProxy(webBasePath)
		return
	}

	log.Info("Running in production mode - serving static web assets")

	handler := web.NewAssetHandler(http.FS(assets.EmbeddedAssets), webBasePath)

	s.Router.PathPrefix(webBasePath).Handler(handler)

	s.Router.HandleFunc(webBasePath, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == webBasePath {
			http.Redirect(w, r, webBasePath+"/", http.StatusMovedPermanently)
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func (s *Server) InitRouter(additionalMiddlewares ...mux.MiddlewareFunc) {
	r := mux.NewRouter().StrictSlash(true)
	protectOrigin := http.NewCrossOriginProtection().Handler
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			/*
			 * Seed a per-request holder before otelmux runs so deeper handlers can
			 * populate the final route template without sharing state across requests.
			 */
			next.ServeHTTP(w, withOtelMetricRoute(r))
		})
	})
	r.Use(middleware.CriticalHTTPTraceMiddleware(resolveCriticalHTTPRoute))
	r.Use(otelmux.Middleware(
		"superplane-public-api",
		otelmux.WithMetricAttributesFn(func(r *http.Request) []attribute.KeyValue {
			/*
			 * Prefer the route resolved by grpc-gateway. Fall back to Gorilla mux for
			 * non-gateway routes that are matched directly by the outer router.
			 */
			route := getOtelMetricRoute(r.Context())

			if route == "" {
				route = r.Pattern
			}

			if route == "" {
				currentRoute := mux.CurrentRoute(r)
				if currentRoute != nil {
					routeTemplate, err := currentRoute.GetPathTemplate()
					if err == nil {
						route = routeTemplate
					}
				}
			}

			if route == "" {
				return nil
			}

			return []attribute.KeyValue{
				attribute.String("http.route", route),
			}
		}),
		otelmux.WithTracerProvider(nooptrace.NewTracerProvider()),
	))
	r.Use(middleware.LoggingMiddleware(log.StandardLogger()))
	if s.abuseRules != nil {
		r.Use(middleware.AccountAbuse(s.jwt, s.abuseRules))
	}

	if s.sso != nil {
		r.PathPrefix("/auth/sso").Handler(s.sso.AuthHandler())
		r.PathPrefix("/scim/v2").Handler(s.sso.SCIMHandler())
	}

	// Register authentication routes (no auth required)
	s.authHandler.RegisterRoutes(r)

	//
	// Public routes (no authentication required)
	//
	publicRoute := r.Methods(http.MethodGet, http.MethodPost, http.MethodHead).Subrouter()

	// Health check
	publicRoute.HandleFunc("/health", s.HealthCheck).Methods("GET")
	publicRoute.Handle(cliauth.DevicePath, protectOrigin(http.HandlerFunc(s.startCLIDevice))).Methods(http.MethodPost)
	publicRoute.Handle(cliauth.TokenPath, protectOrigin(http.HandlerFunc(s.pollCLIDevice))).Methods(http.MethodPost)
	publicRoute.Handle(cliauth.CancelPath, protectOrigin(http.HandlerFunc(s.cancelCLIDevice))).Methods(http.MethodPost)
	r.Handle(cliauth.OrganizationsPath, protectOrigin(http.HandlerFunc(s.handleCLIWorkspaceSetup))).Methods(http.MethodGet)
	r.Handle(cliauth.OnboardingPath, protectOrigin(http.HandlerFunc(s.handleCLIWorkspaceSetup))).Methods(http.MethodPost)
	r.Handle(cliauth.OnboardingPath+"/{id}", protectOrigin(http.HandlerFunc(s.handleCLIWorkspaceSetup))).Methods(http.MethodGet, http.MethodDelete)
	r.Handle(cliauth.SessionPath, protectOrigin(http.HandlerFunc(s.handleCLISession))).Methods(http.MethodGet, http.MethodDelete)
	publicRoute.Handle(cliauth.RefreshPath, protectOrigin(http.HandlerFunc(s.refreshCLISession))).Methods(http.MethodPost)
	publicRoute.Handle(cliauth.RevokePath, protectOrigin(http.HandlerFunc(s.revokeCLIRefresh))).Methods(http.MethodPost)

	publicRoute.Handle("/api/v1/setup-owner", protectOrigin(http.HandlerFunc(s.setupOwner))).Methods("POST")
	publicRoute.HandleFunc("/api/v1/setup-owner/status", s.setupOwnerStatus).Methods("GET")
	publicRoute.HandleFunc("/api/v1/public/files/{file_id}", s.handlePublicFileDownload).Methods("GET")
	publicRoute.HandleFunc("/api/v1/public/organizations/{org}/workspaces/{key}/lines/{lineId}/board", s.handlePublicFactoryBoard).Methods("GET")
	publicRoute.HandleFunc("/api/v1/public/artifacts/{public_id}/{filename}", s.handlePublicArtifactDownload).Methods(http.MethodGet, http.MethodHead)
	publicRoute.HandleFunc("/api/v1/public/badges/{token}.svg", s.handlePublicBadge).Methods(http.MethodGet)

	// OIDC discovery endpoints
	publicRoute.HandleFunc("/.well-known/openid-configuration", s.handleOIDCConfiguration).Methods("GET")
	publicRoute.HandleFunc("/.well-known/jwks.json", s.handleOIDCJWKS).Methods("GET")
	publicRoute.HandleFunc("/.well-known/oauth-client", s.HandleMCPOAuthClientMetadata).Methods("GET")
	s.registerMCPBrowserRoutes(r)

	//
	// Webhook endpoints for triggers
	//
	publicRoute.
		HandleFunc(s.BasePath+"/webhooks/{webhookID}", s.HandleWebhook).
		Methods("POST")

	//
	// HTTP endpoints for app installations
	// Match all paths under /integrations/{integrationID}/ including subpaths
	//
	r.PathPrefix(s.BasePath+"/integrations/{integrationID}").HandlerFunc(s.HandleIntegrationRequest).
		Methods("GET", "POST").Name(middleware.IntegrationRequestRoute)
	publicRoute.HandleFunc(s.BasePath+"/github/app/setup", s.HandleGitHubAppSetup).Methods("GET")
	publicRoute.HandleFunc(s.BasePath+"/github/app/created", s.HandleGitHubAppCreated).Methods("GET").Name(middleware.GitHubAppCreatedRoute)
	publicRoute.HandleFunc(s.BasePath+"/github/app/webhook", s.HandleGitHubAppWebhook).Methods("POST")
	githubAppUserRoute := r.NewRoute().Subrouter()
	githubAppUserRoute.Use(middleware.AccountAuthMiddleware(s.jwt))
	githubAppUserRoute.HandleFunc(s.BasePath+"/github/app/manifest", s.HandleGitHubAppManifest).Methods("GET")
	// Forge calls these routes. The Forge Invocation Token authenticates them.
	// They stay off the gateway authorizer, the same way the GitHub App webhook does.
	publicRoute.HandleFunc(s.BasePath+"/bitbucket/forge/lifecycle", s.HandleBitbucketForgeDelivery).Methods("POST")
	publicRoute.HandleFunc(s.BasePath+"/bitbucket/forge/events", s.HandleBitbucketForgeEvent).Methods("POST")
	publicRoute.HandleFunc(s.BasePath+"/bitbucket/forge/scheduled", s.HandleBitbucketForgeDelivery).Methods("POST")
	publicRoute.HandleFunc(s.BasePath+"/bitbucket/forge/bootstrap", s.HandleBitbucketForgeDelivery).Methods("POST")
	publicRoute.HandleFunc(s.BasePath+"/bitbucket/forge/uninstall", s.HandleBitbucketForgeUninstall).Methods("POST")
	sentryAppUserRoute := r.NewRoute().Subrouter()
	sentryAppUserRoute.Use(middleware.AccountAuthMiddleware(s.jwt))
	sentryAppUserRoute.HandleFunc(s.BasePath+"/sentry/app/install", s.HandleSentryAppInstall).Methods("GET")
	sentryAppUserRoute.HandleFunc(s.BasePath+"/sentry/app/setup", s.HandleSentryAppSetup).Methods("GET").Name(middleware.SentryAppSetupRoute)
	publicRoute.HandleFunc(s.BasePath+"/sentry/app/webhook", s.HandleSentryAppWebhook).Methods("POST")
	publicRoute.HandleFunc(s.BasePath+"/jira/oauth/callback", s.HandleJiraOAuthCallback).Methods("GET").Name(middleware.JiraOAuthCallbackRoute)
	publicRoute.HandleFunc(s.BasePath+"/linear/oauth/callback", s.HandleLinearOAuthCallback).Methods("GET").Name(middleware.LinearOAuthCallbackRoute)
	publicRoute.HandleFunc(s.BasePath+"/linear/webhook", s.HandleLinearAppWebhook).Methods("POST")
	publicRoute.HandleFunc(s.BasePath+"/mcp-oauth/callback", s.HandleMCPOAuthCallback).Methods("GET")

	// Account-based endpoints (use account session, not organization context)
	accountRoute := r.NewRoute().Subrouter()
	accountRoute.Use(protectOrigin)
	accountRoute.Use(middleware.AccountAuthMiddleware(s.jwt))
	accountRoute.HandleFunc("/account", s.getAccount).Methods("GET")
	accountRoute.HandleFunc(cliauth.OnboardingAPIPath+"{id}", s.browserWorkspaceSetup).Methods(http.MethodGet, http.MethodPost)
	accountRoute.HandleFunc(cliauth.ApprovalAPIPath+"{id}", s.handleCLIDeviceApproval).Methods(http.MethodGet, http.MethodPost)
	accountRoute.HandleFunc("/account", s.updateAccount).Methods("PATCH")
	accountRoute.HandleFunc("/account", s.deleteAccount).Methods("DELETE")
	accountRoute.HandleFunc("/account/providers/{provider}", s.disconnectAccountProvider).Methods("DELETE")
	accountRoute.HandleFunc("/account/linked-accounts/{provider}/{providerID}", s.disconnectLinkedAccount).Methods("DELETE")
	accountRoute.HandleFunc("/account/limits", s.getOrganizationCreationStatus).Methods("GET")
	accountRoute.HandleFunc("/account/onboarding", s.createInitialWorkspace).Methods("POST")
	accountRoute.HandleFunc("/organizations", s.listAccountOrganizations).Methods("GET")
	accountRoute.HandleFunc("/organizations", s.createOrganization).Methods("POST")
	accountRoute.HandleFunc("/account/experimental-features", s.listExperimentalFeatures).Methods("GET")
	accountRoute.HandleFunc("/api/v1/setup-owner/progress", s.updateSetupOwnerProgress).Methods("PATCH")
	accountRoute.HandleFunc(mcpserver.PathAuthorize, s.handleMCPAuthorize).Methods("GET", "POST")

	passwordRoute := r.NewRoute().Subrouter()
	passwordRoute.Use(protectOrigin, middleware.AccountAuthWithoutRefreshMiddleware(s.jwt))
	passwordRoute.HandleFunc("/account/password", s.changePassword).Methods(http.MethodPost)

	// Admin API routes — requires account auth + installation admin
	adminRoute := r.PathPrefix("/admin/api").Subrouter()
	adminRoute.Use(middleware.AdminAuthMiddleware(s.jwt, singleHostFleetManagerToken()))
	adminRoute.Use(middleware.RequireInstallationAdmin())
	adminRoute.Use(protectOrigin)
	adminRoute.HandleFunc("/accounts", s.adminListAccounts).Methods("GET")
	adminRoute.HandleFunc("/organizations", s.adminListOrganizations).Methods("GET")
	adminRoute.HandleFunc("/organizations/{orgId}", s.adminGetOrganization).Methods("GET")
	adminRoute.HandleFunc("/organizations/{orgId}/pin", s.adminPinOrganization).Methods("PUT")
	adminRoute.HandleFunc("/organizations/{orgId}/pin", s.adminUnpinOrganization).Methods("DELETE")
	adminRoute.HandleFunc("/organizations/{orgId}/canvases", s.adminListCanvases).Methods("GET")
	adminRoute.HandleFunc("/organizations/{orgId}/built-in-automations/reset", s.adminResetBuiltInAutomations).Methods("POST")
	adminRoute.HandleFunc("/built-in-automations", s.adminListBuiltInAutomations).Methods("GET")
	adminRoute.HandleFunc("/built-in-automations/reset", s.adminResetBuiltInAutomation).Methods("POST")
	adminRoute.HandleFunc("/organizations/{orgId}/users", s.adminListOrgUsers).Methods("GET")
	adminRoute.HandleFunc("/organizations/{orgId}/integrations", s.adminListOrgIntegrations).Methods("GET")
	adminRoute.HandleFunc("/organizations/{orgId}/experimental-features", s.adminListOrgExperimentalFeatures).Methods("GET")
	adminRoute.HandleFunc("/organizations/{orgId}/experimental-features/{featureId}", s.adminEnableOrgExperimentalFeature).Methods("POST")
	adminRoute.HandleFunc("/organizations/{orgId}/experimental-features/{featureId}", s.adminDisableOrgExperimentalFeature).Methods("DELETE")
	adminRoute.HandleFunc("/installation/network-settings", s.adminGetInstallationNetworkSettings).Methods("GET")
	adminRoute.HandleFunc("/installation/network-settings", s.adminUpdateInstallationNetworkSettings).Methods("PATCH")
	adminRoute.HandleFunc("/installation/fleet-manager/setup", s.adminGetFleetManagerSetup).Methods("GET")
	adminRoute.HandleFunc("/installation/license", s.adminGetInstallationLicense).Methods("GET")
	adminRoute.HandleFunc("/installation/license", s.adminInstallInstallationLicense).Methods("PUT")
	adminRoute.HandleFunc("/installation/license", s.adminRemoveInstallationLicense).Methods("DELETE")
	adminRoute.HandleFunc("/installation/license/keys", s.adminInstallLicenseKeyList).Methods("PUT")
	adminRoute.HandleFunc("/installation/llm-settings", s.adminGetInstallationLLMSettings).Methods("GET")
	adminRoute.HandleFunc("/installation/llm-settings", s.adminUpdateInstallationLLMSettings).Methods("PATCH")
	adminRoute.HandleFunc("/installation/llm-providers/{provider}", s.adminUpdateHostedLLMProvider).Methods("PATCH")
	adminRoute.HandleFunc("/installation/llm-providers/{provider}/models", s.adminListHostedLLMProviderModels).Methods("POST")
	adminRoute.HandleFunc("/organizations/{orgId}/velocity", s.adminGetOrganizationVelocity).Methods("GET")
	adminRoute.HandleFunc("/sentry/webhooks", s.adminListSentryWebhooks).Methods("GET")
	adminRoute.HandleFunc("/datadog/webhooks", s.adminListDatadogWebhooks).Methods("GET")
	adminRoute.HandleFunc("/linear/webhooks", s.adminListLinearWebhooks).Methods("GET")
	adminRoute.HandleFunc("/support-session/start", s.startSupportSession).Methods("POST")
	adminRoute.HandleFunc("/support-session/end", s.endSupportSession).Methods("POST")
	adminRoute.HandleFunc("/support-session/status", s.supportSessionStatus).Methods("GET")
	adminRoute.HandleFunc("/accounts/{accountId}/promote", s.promoteAdmin).Methods("POST")
	adminRoute.HandleFunc("/accounts/{accountId}/demote", s.demoteAdmin).Methods("POST")
	adminRoute.HandleFunc("/accounts/{accountId}/block", s.blockAccount).Methods("POST")
	adminRoute.HandleFunc("/accounts/{accountId}/unblock", s.unblockAccount).Methods("POST")
	adminRoute.HandleFunc("/accounts/{accountId}", s.adminDeleteAccount).Methods("DELETE")
	s.adminRouter = adminRoute
	s.publicRouter = publicRoute
	if s.billingHTTPRegistrar != nil {
		s.billingHTTPRegistrar.RegisterPublic(publicRoute)
		s.billingHTTPRegistrar.RegisterAdmin(adminRoute)
	}

	// Apply additional middlewares
	for _, middleware := range additionalMiddlewares {
		publicRoute.Use(middleware)
	}

	s.Router = r
}

func singleHostFleetManagerToken() string {
	if os.Getenv("SUPERPLANE_INSTALLATION_TYPE") != "single-host" {
		return ""
	}
	return strings.TrimSpace(os.Getenv("FLEET_MANAGER_API_TOKEN"))
}

type oidcDiscoveryResponse struct {
	Issuer                           string   `json:"issuer"`
	JWKSURI                          string   `json:"jwks_uri"`
	IDTokenSigningAlgValuesSupported []string `json:"id_token_signing_alg_values_supported"`
	SubjectTypesSupported            []string `json:"subject_types_supported"`
	ResponseTypesSupported           []string `json:"response_types_supported"`
}

type jwksResponse struct {
	Keys []oidc.PublicJWK `json:"keys"`
}

func (s *Server) handleOIDCConfiguration(w http.ResponseWriter, _ *http.Request) {
	baseURL := strings.TrimRight(s.WebhooksBaseURL, "/")
	response := oidcDiscoveryResponse{
		Issuer:                           baseURL,
		JWKSURI:                          baseURL + "/.well-known/jwks.json",
		IDTokenSigningAlgValuesSupported: []string{"RS256"},
		SubjectTypesSupported:            []string{"public"},
		ResponseTypesSupported:           []string{"id_token"},
	}
	respondJSON(w, response)
}

func (s *Server) handleOIDCJWKS(w http.ResponseWriter, _ *http.Request) {
	response := jwksResponse{
		Keys: s.oidcProvider.PublicJWKs(),
	}
	respondJSON(w, response)
}

func respondJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		http.Error(w, "failed to encode response", http.StatusInternalServerError)
	}
}

func (s *Server) HandleIntegrationRequest(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)

	integrationIDFromRequest := vars["integrationID"]
	integrationID, err := uuid.Parse(integrationIDFromRequest)
	if err != nil {
		http.Error(w, "integration not found", http.StatusNotFound)
		return
	}

	integrationInstance, err := models.FindUnscopedIntegration(integrationID)
	if err != nil {
		http.Error(w, "integration not found", http.StatusNotFound)
		return
	}

	if status := hostedSentryAppBrowserCallbackStatus(r.Context(), r, integrationInstance); status != 0 {
		writeHostedGitHubAppAuthError(w, status)
		return
	}

	if isSentryWebhookRequest(r, integrationInstance) {
		s.acceptSentryIntegrationWebhook(w, r, integrationInstance)
		return
	}

	if isGitHubManifestCallback(r, integrationInstance) {
		var allowed bool
		r, allowed = s.authorizeGitHubManifestCallback(w, r, integrationInstance)
		if !allowed {
			return
		}
	}
	s.dispatchIntegrationRequest(w, r, integrationInstance)
}

func (s *Server) dispatchIntegrationRequest(w http.ResponseWriter, r *http.Request, integrationInstance *models.Integration) {
	integration, err := s.registry.GetIntegration(integrationInstance.AppName)
	if err != nil {
		http.Error(w, "integration not found", http.StatusNotFound)
		return
	}

	newEvents := []models.CanvasEvent{}
	onNewEvents := func(events []models.CanvasEvent) {
		newEvents = append(newEvents, events...)
	}

	capabilityCtx := contexts.NewCapabilityContext(
		s.registry.AllCapabilities(integrationInstance.AppName),
		integrationInstance.Capabilities,
	)

	logging.ForIntegration(*integrationInstance).WithField("source", "oauth_callback").Info("Integration operation may write secrets")
	request, response, finishReceipt, deliver := s.trackDatadogWebhook(r, w, integrationInstance)
	defer finishReceipt()
	if !deliver {
		return
	}
	var httpCtx core.HTTPContext = s.registry.HTTPContext()
	manifestCallback := isGitHubManifestCallback(r, integrationInstance)
	if manifestCallback && s.githubAppManifestHTTP != nil {
		httpCtx = s.githubAppManifestHTTP
	}
	withoutGitHubApp := githubCallbackWithoutApp(integrationInstance)
	integration.HandleRequest(core.HTTPRequestContext{
		Logger:           logging.ForIntegration(*integrationInstance),
		Request:          request,
		Response:         response,
		BaseURL:          s.BaseURL,
		WebhooksBaseURL:  s.WebhooksBaseURL,
		OrganizationID:   integrationInstance.OrganizationID.String(),
		HTTP:             httpCtx,
		Capabilities:     capabilityCtx,
		IntegrationSetup: contexts.NewIntegrationSetupContext(integrationInstance),
		Integration: contexts.NewIntegrationContext(
			database.Conn(),
			nil,
			integrationInstance,
			s.encryptor,
			s.registry,
			onNewEvents,
		),
	})

	if manifestCallback {
		return // Manifest completion commits its own fresh snapshot and secrets.
	}
	integrationInstance.Capabilities = capabilityCtx.States()
	db := database.DB(r.Context())
	if withoutGitHubApp {
		// A callback loaded before conversion must not restore its old setup snapshot.
		db = withoutSavedGitHubApp(db)
	}
	updated, err := integrationInstance.UpdateCallbackState(db)
	if err != nil {
		logging.ForIntegration(*integrationInstance).WithError(err).Error("failed to save integration after request")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if !updated {
		return
	}

	for _, event := range newEvents {
		messages.PublishCanvasEventCreatedMessage(&event)
	}
}

type OrganizationCreationRequest struct {
	Name string `json:"name"`
}

type initialWorkspaceRequest struct {
	Owner     string `json:"owner"`
	AttemptID string `json:"attemptID"`
}

type initialWorkspaceResponse struct {
	OrganizationSlug string `json:"organizationSlug"`
	WorkspaceKey     string `json:"workspaceKey"`
}

type organizationCreationStatusResponse struct {
	Allowed              bool   `json:"allowed"`
	CurrentOrganizations int32  `json:"currentOrganizations"`
	Message              string `json:"message,omitempty"`
}

func (s *Server) getOrganizationCreationStatus(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}

	response, err := s.describeOrganizationCreationStatus(database.DB(r.Context()), account.ID.String())
	if err != nil {
		// describeOrganizationCreationStatus already logs the underlying
		// error with stage-specific structured fields, so we don't repeat
		// the full error chain here.
		log.WithField("account_id", account.ID.String()).
			Error("failed to load organization creation status")
		writeOrganizationCreationStatusError(w, "Failed to load organization creation status", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func (s *Server) describeOrganizationCreationStatus(
	tx *gorm.DB,
	accountID string,
) (*organizationCreationStatusResponse, error) {
	organizationCount, err := models.CountOrganizationsByBillingAccount(tx, accountID)
	if err != nil {
		log.WithError(err).
			WithField("account_id", accountID).
			WithField("stage", "count_organizations").
			Error("failed to count organizations for billing account")
		return nil, fmt.Errorf("count organizations for account %s: %w", accountID, err)
	}

	return &organizationCreationStatusResponse{
		Allowed:              true,
		CurrentOrganizations: int32(organizationCount),
	}, nil
}

func writeOrganizationCreationStatusError(w http.ResponseWriter, fallbackMessage string, err error) {
	http.Error(w, fallbackMessage, http.StatusInternalServerError)
}

func (s *Server) createOrganization(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}

	body, err := readAccountJSONBody(w, r)
	if err != nil {
		return
	}

	var req OrganizationCreationRequest
	err = json.Unmarshal(body, &req)
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.Name == "" {
		http.Error(w, "Name is required", http.StatusBadRequest)
		return
	}

	tx, err := acquireOrganizationCreationLock(r.Context(), account.ID)
	if errors.Is(err, models.ErrAccountBlocked) {
		http.Error(w, models.AccountBlockedMessage, http.StatusForbidden)
		return
	}
	if err != nil {
		log.WithError(err).WithField("account_id", account.ID).Error("failed to lock organization creation")
		http.Error(w, "Failed to create organization", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()

	creationStatus, err := s.describeOrganizationCreationStatus(tx, account.ID.String())
	if err != nil {
		// describeOrganizationCreationStatus already logs the underlying
		// error with stage-specific structured fields.
		log.WithField("account_id", account.ID.String()).
			Error("failed to check organization creation status before creating organization")
		writeOrganizationCreationStatusError(w, "Failed to create organization", err)
		return
	}

	if !creationStatus.Allowed {
		http.Error(w, creationStatus.Message, http.StatusTooManyRequests)
		return
	}

	//
	// Create the organization
	//
	log.Infof("Creating organization %s for account %s", req.Name, account.Email)
	organization, err := models.CreateOrganizationInTransaction(tx, req.Name, "")

	if err != nil {
		tx.Rollback()

		if errors.Is(err, models.ErrNameAlreadyUsed) {
			http.Error(w, "Organization name already in use", http.StatusConflict)
			return
		}

		log.Errorf("Error creating organization %s: %v", req.Name, err)
		http.Error(w, "Failed to create organization", http.StatusInternalServerError)
		return
	}

	//
	// Create the owner user for it
	//
	log.Infof("Creating user for new organization %s (%s)", organization.Name, organization.ID)
	user, err := models.CreateUserInTransaction(tx, organization.ID, account.ID, account.Email, account.Name)
	if err != nil {
		tx.Rollback()
		log.Errorf("Error creating user for new organization %s (%s): %v", organization.Name, organization.ID, err)
		http.Error(w, "Failed to create user account", http.StatusInternalServerError)
		return
	}

	//
	// Finally, set up RBAC for the new organization.
	//
	log.Infof("Setting up RBAC policies for new organization %s (%s)", organization.Name, organization.ID)
	err = s.authService.SetupOrganization(tx, organization.ID.String(), user.ID.String())
	if err != nil {
		tx.Rollback()
		log.Errorf("Error setting up RBAC policies for %s (%s): %v", organization.Name, organization.ID, err)
		http.Error(w, "Failed to set up organization roles", http.StatusInternalServerError)
		return
	}

	err = models.SetOrganizationCreatedByAccount(tx, organization.ID, account.ID)
	if err != nil {
		tx.Rollback()
		log.Errorf("Error setting creator for organization %s (%s): %v", organization.Name, organization.ID, err)
		http.Error(w, "Failed to create organization", http.StatusInternalServerError)
		return
	}

	err = tx.Commit().Error
	if err != nil {
		log.Errorf("Error committing transaction for organization %s (%s) creation: %v", organization.Name, organization.ID, err)
		http.Error(w, "Failed to create organization", http.StatusInternalServerError)
		return
	}

	log.Infof("Organization %s (%s) created successfully", organization.Name, organization.ID)
	recordOrganizationCreated(organization, account, "workspace_switcher")

	response := map[string]any{}
	response["id"] = organization.ID.String()
	response["slug"] = organization.Slug
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// createInitialWorkspace provisions the first organization and workspace for
// an account. GitHub is optional: the account name is enough to start setup.
func (s *Server) createInitialWorkspace(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}

	// Check the full body because Decode can stop at the first JSON value.
	body, err := readAccountJSONBody(w, r)
	if err != nil {
		return
	}

	var req initialWorkspaceRequest
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	owner := initialOrganizationName(account, req.Owner)
	if owner == "" {
		http.Error(w, "Organization name is required", http.StatusBadRequest)
		return
	}
	attemptID, err := uuid.Parse(req.AttemptID)
	if err != nil {
		http.Error(w, "Invalid onboarding attempt", http.StatusBadRequest)
		return
	}

	if !accountMayNameOrganization(database.DB(r.Context()), account, owner) {
		http.Error(w, "Organization name does not match this account", http.StatusForbidden)
		return
	}

	creationLock, err := acquireOrganizationCreationLock(r.Context(), account.ID)
	if errors.Is(err, models.ErrAccountBlocked) {
		http.Error(w, models.AccountBlockedMessage, http.StatusForbidden)
		return
	}
	if err != nil {
		log.WithError(err).WithField("account_id", account.ID).Error("failed to lock initial workspace creation")
		http.Error(w, "Failed to create workspace", http.StatusInternalServerError)
		return
	}
	defer creationLock.Rollback()

	organization, workspace, err := findInitialWorkspace(creationLock, account.ID, attemptID)
	if err != nil {
		log.WithError(err).WithField("account_id", account.ID).Error("failed to find initial workspace")
		http.Error(w, "Failed to create workspace", http.StatusInternalServerError)
		return
	}

	needsOrganization := organization == nil
	if needsOrganization {
		creationStatus, err := s.describeOrganizationCreationStatus(creationLock, account.ID.String())
		if err != nil {
			writeOrganizationCreationStatusError(w, "Failed to create workspace", err)
			return
		}
		if !creationStatus.Allowed {
			http.Error(w, creationStatus.Message, http.StatusTooManyRequests)
			return
		}
		organization, err = s.createInitialOrganization(creationLock, account, owner)
		if err != nil {
			log.WithError(err).WithField("account_id", account.ID).Error("failed to create initial organization")
			http.Error(w, "Failed to create workspace", http.StatusInternalServerError)
			return
		}
	} else if workspace == nil && !s.authorizeInitialWorkspaceDraft(w, r, creationLock, organization, account) {
		return
	}

	if workspace == nil {
		workspace, err = createInitialWorkspaceDraft(creationLock, organization, attemptID)
		if err != nil {
			log.WithError(err).WithField("account_id", account.ID).Error("failed to create initial workspace")
			http.Error(w, "Failed to create workspace", http.StatusInternalServerError)
			return
		}
	}

	if err := creationLock.Commit().Error; err != nil {
		log.WithError(err).WithField("account_id", account.ID).Error("failed to finish initial workspace creation")
		http.Error(w, "Failed to create workspace", http.StatusInternalServerError)
		return
	}
	if needsOrganization {
		recordOrganizationCreated(organization, account, "initial_onboarding")
	}

	writeInitialWorkspaceResponse(w, organization, workspace)
}

// acquireOrganizationCreationLock serializes organization creation for one account.
// Waiting requests release their database connections between attempts.
func acquireOrganizationCreationLock(ctx context.Context, accountID uuid.UUID) (*gorm.DB, error) {
	lockKey := int64(binary.BigEndian.Uint64(accountID[:8]))

	for {
		tx := database.DB(ctx).Begin()
		if tx.Error != nil {
			return nil, tx.Error
		}

		var locked bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", lockKey).Scan(&locked).Error; err != nil {
			tx.Rollback()
			return nil, err
		}
		if locked {
			account, err := models.LockAccount(tx, accountID)
			if err != nil {
				tx.Rollback()
				return nil, err
			}
			if account.IsBlocked() {
				tx.Rollback()
				return nil, models.ErrAccountBlocked
			}
			return tx, nil
		}
		if err := tx.Rollback().Error; err != nil {
			return nil, err
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func findInitialWorkspace(tx *gorm.DB, accountID, attemptID uuid.UUID) (*models.Organization, *models.Factory, error) {
	organizations, err := models.ListOrganizationsCreatedByAccount(tx, accountID)
	if err != nil {
		return nil, nil, err
	}

	var pendingOrganization *models.Organization
	var pendingWorkspace *models.Factory
	var pendingCLIOrganization *models.Organization

	for i := range organizations {
		organization := &organizations[i]
		var cliAttempt *models.CLIOrganizationOnboarding
		if organization.IsPendingCLIWorkspaceOnboarding(accountID) {
			// CLI confirmation takes a shared lock on this row before it
			// looks for a draft. Refresh the organization and workspace
			// state with that confirmation excluded.
			cliAttempt = organization.CLIWorkspaceOnboarding
			organization, err = models.LockOrganization(tx, organization.ID)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err != nil {
				return nil, nil, err
			}
		}
		factories, err := models.ListFactories(tx, organization.ID)
		if err != nil {
			return nil, nil, err
		}
		for j := range factories {
			factory := &factories[j]
			if factory.HasInitialOnboardingAttempt(attemptID) {
				return organization, factory, nil
			}
			if pendingWorkspace == nil && (factory.IsPendingInitialOnboarding() ||
				(cliAttempt != nil && factory.HasInitialOnboardingAttempt(cliAttempt.AttemptID))) {
				pendingOrganization = organization
				pendingWorkspace = factory
			}
		}
		if pendingCLIOrganization == nil && len(factories) == 0 && organization.IsPendingCLIWorkspaceOnboarding(accountID) {
			pendingCLIOrganization = organization
		}
	}

	if pendingWorkspace != nil {
		return pendingOrganization, pendingWorkspace, nil
	}

	return pendingCLIOrganization, nil, nil
}

func writeInitialWorkspaceResponse(w http.ResponseWriter, organization *models.Organization, workspace *models.Factory) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(initialWorkspaceResponse{
		OrganizationSlug: organization.Slug,
		WorkspaceKey:     workspace.Key,
	})
}

func recordOrganizationCreated(organization *models.Organization, account *models.Account, creationPath string) {
	organizationID := organization.ID.String()
	properties := productanalytics.Properties{"creation_path": creationPath}
	identity := productanalytics.Properties{}
	for key, value := range map[string]string{"email": account.Email, "name": account.Name} {
		if strings.TrimSpace(value) == "" {
			continue
		}
		properties[key] = value
		identity[key] = value
	}
	if len(identity) > 0 {
		properties["$set"] = identity
	}
	productanalytics.Capture(productanalytics.Event{
		Name:           productanalytics.EventOrganizationCreated,
		EventID:        productanalytics.StableEventID(productanalytics.EventOrganizationCreated, organizationID),
		DistinctID:     account.ID.String(),
		OrganizationID: organizationID,
		ActorType:      productanalytics.ActorUser,
		Source:         productanalytics.SourceUI,
		Properties:     properties,
	})
	productanalytics.IdentifyOrganizationGroup(productanalytics.OrganizationGroupIdentity{
		ID:        organizationID,
		Name:      organization.Name,
		Slug:      organization.Slug,
		CreatedAt: organization.CreatedAt,
		AccountID: account.ID.String(),
	})
}

func initialOrganizationName(account *models.Account, requested string) string {
	name := strings.TrimSpace(requested)
	if name != "" {
		return name
	}
	if accountName := strings.TrimSpace(account.Name); accountName != "" {
		return accountName
	}
	return accountEmailLocalPart(account.Email)
}

func accountMayNameOrganization(tx *gorm.DB, account *models.Account, name string) bool {
	if name == "" {
		return false
	}
	if name == strings.TrimSpace(account.Name) {
		return true
	}
	if name == accountEmailLocalPart(account.Email) {
		return true
	}
	return accountOwnsGitHubName(tx, account, name)
}

func accountEmailLocalPart(email string) string {
	email = strings.TrimSpace(email)
	local, _, found := strings.Cut(email, "@")
	if !found {
		return ""
	}
	return strings.TrimSpace(local)
}

func accountOwnsGitHubName(tx *gorm.DB, account *models.Account, owner string) bool {
	linkedAccount, err := models.FindAccountLinkedAccount(tx, account.ID, models.ProviderGitHub)
	if err == nil && (owner == linkedAccount.Name || owner == linkedAccount.Username) {
		return true
	}

	providers, err := account.GetAccountProviders(tx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(providers, func(provider models.AccountProvider) bool {
		return provider.Provider == models.ProviderGitHub && owner == provider.Username
	})
}

func (s *Server) authorizeInitialWorkspaceDraft(w http.ResponseWriter, r *http.Request, tx *gorm.DB, organization *models.Organization, account *models.Account) bool {
	if organization.IsSuspended() {
		http.Error(w, "This organization is suspended", http.StatusForbidden)
		return false
	}
	locked := tx.Clauses(clause.Locking{Strength: "SHARE"})
	user, err := models.FindActiveHumanUserByAccountAndOrganization(locked, organization.ID, account.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		http.Error(w, "Workspace creation permission is required", http.StatusForbidden)
		return false
	}
	if err != nil {
		log.WithError(err).WithField("account_id", account.ID).Error("failed to find organization membership")
		http.Error(w, "Failed to create workspace", http.StatusInternalServerError)
		return false
	}
	allowed, err := s.authService.CheckOrganizationPermission(r.Context(), user.ID.String(), organization.ID.String(), "factories", "create")
	if err != nil {
		log.WithError(err).WithField("account_id", account.ID).Error("failed to check workspace creation permission")
		http.Error(w, "Failed to create workspace", http.StatusInternalServerError)
		return false
	}
	if !allowed {
		http.Error(w, "Workspace creation permission is required", http.StatusForbidden)
		return false
	}
	return s.sso == nil || s.checkAccountOrganizationSSO(w, r, account, user)
}

func createInitialWorkspaceDraft(tx *gorm.DB, organization *models.Organization, attemptID uuid.UUID) (*models.Factory, error) {
	workspace, err := models.CreateFactory(tx, organization.ID, "New workspace", "", "")
	if err != nil {
		return nil, fmt.Errorf("create initial workspace: %w", err)
	}
	if err := workspace.SetInitialOnboardingAttempt(tx, attemptID); err != nil {
		return nil, fmt.Errorf("set initial workspace onboarding attempt: %w", err)
	}
	if organization.CLIWorkspaceOnboarding != nil {
		if err := organization.ClearCLIWorkspaceOnboarding(tx); err != nil {
			return nil, fmt.Errorf("clear CLI workspace onboarding: %w", err)
		}
	}
	return workspace, nil
}

func (s *Server) createInitialOrganization(tx *gorm.DB, account *models.Account, owner string) (*models.Organization, error) {
	for attempt := 1; attempt <= 100; attempt++ {
		organizationName := owner
		if attempt > 1 {
			suffix, err := randomOrganizationSuffix()
			if err != nil {
				return nil, err
			}
			organizationName = fmt.Sprintf("%s-%s", owner, suffix)
		}

		savepoint := fmt.Sprintf("initial_organization_name_%d", attempt)
		if err := tx.SavePoint(savepoint).Error; err != nil {
			return nil, fmt.Errorf("create organization savepoint: %w", err)
		}

		organization, err := s.createInitialOrganizationAttempt(tx, account, organizationName)
		if errors.Is(err, models.ErrNameAlreadyUsed) || errors.Is(err, models.ErrSlugAlreadyUsed) {
			if rollbackErr := tx.RollbackTo(savepoint).Error; rollbackErr != nil {
				return nil, fmt.Errorf("rollback organization name: %w", rollbackErr)
			}
			continue
		}
		return organization, err
	}

	return nil, fmt.Errorf("could not find an available organization name for %q", owner)
}

const organizationSuffixAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func randomOrganizationSuffix() (string, error) {
	bytes := make([]byte, 6)
	if _, err := cryptorand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate organization suffix: %w", err)
	}

	suffix := make([]byte, len(bytes))
	for index, value := range bytes {
		suffix[index] = organizationSuffixAlphabet[int(value)%len(organizationSuffixAlphabet)]
	}
	return string(suffix), nil
}

func (s *Server) createInitialOrganizationAttempt(tx *gorm.DB, account *models.Account, organizationName string) (*models.Organization, error) {
	organization, err := models.CreateOrganizationInTransaction(tx, organizationName, "")
	if err != nil {
		return nil, err
	}

	user, err := models.CreateUserInTransaction(tx, organization.ID, account.ID, account.Email, account.Name)
	if err != nil {
		return nil, fmt.Errorf("create organization owner: %w", err)
	}
	if err := s.authService.SetupOrganization(tx, organization.ID.String(), user.ID.String()); err != nil {
		return nil, fmt.Errorf("set up organization roles: %w", err)
	}
	if err := models.SetOrganizationCreatedByAccount(tx, organization.ID, account.ID); err != nil {
		return nil, fmt.Errorf("set organization creator: %w", err)
	}

	return organization, nil
}

type AccountSupportSession struct {
	Active   bool   `json:"active"`
	UserName string `json:"user_name,omitempty"`
}

type AccountProviderResponse struct {
	Provider string `json:"provider"`
	Email    string `json:"email,omitempty"`
	Username string `json:"username,omitempty"`
}

// AccountLinkedAccountResponse describes an identity the member owns on another
// service. It is not a sign-in method, so it carries no email or token.
type AccountLinkedAccountResponse struct {
	Provider   string `json:"provider"`
	ProviderID string `json:"provider_id"`
	Username   string `json:"username"`
	Name       string `json:"name,omitempty"`
	AvatarURL  string `json:"avatar_url,omitempty"`
	Active     bool   `json:"active"`
}

type AccountOrganizationPendingDeletion struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type AccountResponse struct {
	AvailableSignupCreditCents   int64                                `json:"available_signup_credit_cents"`
	ID                           string                               `json:"id"`
	Name                         string                               `json:"name"`
	Email                        string                               `json:"email"`
	AvatarURL                    string                               `json:"avatar_url"`
	InstallationAdmin            bool                                 `json:"installation_admin"`
	HasPassword                  bool                                 `json:"has_password"`
	Providers                    []AccountProviderResponse            `json:"providers"`
	LinkedAccounts               []AccountLinkedAccountResponse       `json:"linked_accounts"`
	LinkableProviders            []string                             `json:"linkable_providers"`
	OrganizationsPendingDeletion []AccountOrganizationPendingDeletion `json:"organizations_pending_deletion"`
	SupportSession               *AccountSupportSession               `json:"support_session,omitempty"`
	License                      AccountLicense                       `json:"license"`
	BillingEnabled               bool                                 `json:"billing_enabled"`
}

// HideLicenseExpiryBannerEnv hides the license expiry banner when it is "yes"
// or "true". The default is "no", so the banner stays visible.
const HideLicenseExpiryBannerEnv = "SUPERPLANE_LICENSE_HIDE_EXPIRY_BANNER"

// AccountLicense tells the UI which Enterprise features are available. Only
// installation administrators receive the license state, expiry, and the
// number of organizations.
type AccountLicense struct {
	Edition           string     `json:"edition"`
	Features          []string   `json:"features"`
	State             string     `json:"state,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	HideExpiryBanner  bool       `json:"hide_expiry_banner,omitempty"`
	OrganizationCount int64      `json:"organization_count,omitempty"`
}

func hideLicenseExpiryBanner() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(HideLicenseExpiryBannerEnv))) {
	case "yes", "true":
		return true
	default:
		return false
	}
}

func accountLicense(status licensing.Status, installationAdmin bool, organizationCount int64) AccountLicense {
	license := AccountLicense{
		Edition:          string(status.Edition),
		Features:         []string{},
		HideExpiryBanner: hideLicenseExpiryBanner(),
	}

	if status.Edition == licensing.EditionEnterprise && status.License != nil {
		license.Features = featureKeys(status.License.Features)
	}

	if !installationAdmin {
		return license
	}

	license.State = string(status.State)
	license.OrganizationCount = organizationCount
	if status.License != nil {
		expiresAt := status.License.ExpiresAt.UTC()
		license.ExpiresAt = &expiresAt
	}

	return license
}

func organizationCountForLicenseBanner(ctx context.Context, installationAdmin bool) int64 {
	if !installationAdmin {
		return 0
	}

	count, err := models.CountOrganizations(database.DB(ctx))
	if err != nil {
		log.WithError(err).Warn("failed to count organizations for the license banner")
		return 0
	}

	return count
}

func accountOrganizationsPendingDeletion(organizations []models.Organization) []AccountOrganizationPendingDeletion {
	pending := make([]AccountOrganizationPendingDeletion, 0, len(organizations))
	for _, organization := range organizations {
		pending = append(pending, AccountOrganizationPendingDeletion{
			ID:   organization.ID.String(),
			Name: organization.Name,
		})
	}
	return pending
}

func (s *Server) getAccount(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetEffectiveAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}

	fresh, err := models.FindAccountByID(account.ID.String())
	if err != nil {
		log.Errorf("Error reloading account %s: %v", account.ID, err)
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	account = fresh

	providers, err := account.GetAccountProviders(database.DB(r.Context()))
	if err != nil {
		log.Errorf("Error getting account providers for %s: %v", account.Email, err)
		http.Error(w, "", http.StatusInternalServerError)
		return
	}

	hasPassword, err := accountHasPassword(account.ID)
	if err != nil {
		log.Errorf("Error checking password auth for account %s: %v", account.ID, err)
		http.Error(w, "", http.StatusInternalServerError)
		return
	}

	linkedAccounts, err := models.ListAccountLinkedAccounts(database.DB(r.Context()), account.ID)
	if err != nil {
		log.Errorf("Error getting linked accounts for %s: %v", account.ID, err)
		http.Error(w, "", http.StatusInternalServerError)
		return
	}

	pendingOrgs, err := models.ListOrganizationsPendingAccountDeletion(database.DB(r.Context()), account.ID)
	if err != nil {
		log.Errorf("Error listing organizations pending deletion for %s: %v", account.ID, err)
		http.Error(w, "", http.StatusInternalServerError)
		return
	}

	accountResponse := AccountResponse{
		ID:                           account.ID.String(),
		Name:                         account.Name,
		Email:                        account.Email,
		AvatarURL:                    getAvatarURL(providers),
		InstallationAdmin:            account.IsInstallationAdmin(),
		HasPassword:                  hasPassword,
		Providers:                    accountProviderResponses(providers),
		LinkedAccounts:               accountLinkedAccountResponses(linkedAccounts),
		LinkableProviders:            accountLinkableProviders(),
		OrganizationsPendingDeletion: accountOrganizationsPendingDeletion(pendingOrgs),
		License: accountLicense(
			s.licenseStatus(),
			account.IsInstallationAdmin(),
			organizationCountForLicenseBanner(r.Context(), account.IsInstallationAdmin()),
		),
		BillingEnabled: billing.Enabled(),
	}

	if accountResponse.BillingEnabled && !account.HasReceivedWelcomeCredit() {
		accountResponse.AvailableSignupCreditCents = billing.SignupCreditCents
	}

	if info, ok := middleware.GetSupportSessionFromContext(r.Context()); ok && info.Active {
		accountResponse.SupportSession = &AccountSupportSession{
			Active:   true,
			UserName: info.UserName,
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(accountResponse)
}

func (s *Server) listAccountOrganizations(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetEffectiveAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}

	type Organization struct {
		ID                       string `json:"id"`
		Slug                     string `json:"slug"`
		Name                     string `json:"name"`
		Description              string `json:"description"`
		CanvasCount              int64  `json:"canvasCount"`
		MemberCount              int64  `json:"memberCount"`
		LastLocationPath         string `json:"lastLocationPath,omitempty"`
		LastLocationUpdatedAt    string `json:"lastLocationUpdatedAt,omitempty"`
		InitialOnboardingPending bool   `json:"initialOnboardingPending,omitempty"`
	}

	organizations, err := models.FindOrganizationsForAccount(account.Email)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	orgIDs := make([]string, 0, len(organizations))
	for _, organization := range organizations {
		orgIDs = append(orgIDs, organization.ID.String())
	}

	canvasCounts, err := models.CountCanvasesByOrganizationIDs(orgIDs)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	memberCounts, err := models.CountActiveUsersByOrganizationIDs(orgIDs)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	lastLocations, err := models.ListUserLastLocationsForAccount(database.DB(r.Context()), account.ID)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	lastLocationByOrg := make(map[string]models.UserLastLocation, len(lastLocations))
	for _, location := range lastLocations {
		lastLocationByOrg[location.OrganizationID.String()] = location
	}

	orgUUIDs := make([]uuid.UUID, 0, len(organizations))
	for _, organization := range organizations {
		orgUUIDs = append(orgUUIDs, organization.ID)
	}
	pendingInitialOnly, err := models.OrganizationIDsPendingInitialOnboardingOnly(database.DB(r.Context()), orgUUIDs)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	response := []Organization{}
	for _, organization := range organizations {
		orgID := organization.ID.String()
		item := Organization{
			ID:          organization.ID.String(),
			Slug:        organization.Slug,
			Name:        organization.Name,
			Description: organization.Description,
			CanvasCount: canvasCounts[orgID],
			MemberCount: memberCounts[orgID],
		}
		if _, pending := pendingInitialOnly[organization.ID]; pending {
			item.InitialOnboardingPending = true
		}
		if location, ok := lastLocationByOrg[orgID]; ok {
			item.LastLocationPath = location.Path
			item.LastLocationUpdatedAt = location.UpdatedAt.UTC().Format(time.RFC3339Nano)
		}
		response = append(response, item)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func (s *Server) HealthCheck(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func (s *Server) Serve(host string, port int) error {
	log.Infof("Starting server at %s:%d", host, port)

	// Start the WebSocket hub
	log.Info("Starting WebSocket hub")
	s.wsHub.Run()

	s.httpServer = &http.Server{
		Addr:              fmt.Sprintf("%s:%d", host, port),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Minute,
		WriteTimeout:      15 * time.Minute,
		IdleTimeout:       60 * time.Second,
		Handler:           s.httpHandler(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sendAccountAlerts(ctx, os.Getenv("DISCORD_ACCOUNT_ABUSE_WEBHOOK_URL"), s.BaseURL, s.abuseRules)
	return s.httpServer.ListenAndServe()
}

func (s *Server) httpHandler() http.Handler {
	handler := http.Handler(s.Router)
	if os.Getenv("REDIRECT_HTTP_REQUESTS") == "yes" {
		handler = middleware.RedirectInsecureForwardedHTTP(handler, s.BaseURL)
	}
	return middleware.DenyFraming(handler)
}

func (s *Server) Close() {
	if err := s.httpServer.Close(); err != nil {
		log.Errorf("Error closing server: %v", err)
	}
}

func webhookNodeLogger(node models.CanvasNode, integration *models.Integration) *log.Entry {
	logger := logging.ForNode(node)
	organizationID := ""
	if integration != nil {
		logger = logging.WithIntegration(logger, *integration)
		if integration.OrganizationID != uuid.Nil {
			organizationID = integration.OrganizationID.String()
		}
	}
	webhookID := ""
	if node.WebhookID != nil {
		webhookID = node.WebhookID.String()
	}
	return logging.WithWebhookNode(logger, logging.WebhookNodeFields{
		OrganizationID: organizationID,
		CanvasID:       node.WorkflowID.String(),
		WebhookID:      webhookID,
	})
}

func storeWebhookServerError(r *http.Request, webhook *models.Webhook, node models.CanvasNode, code int, err error, organizationID string) {
	if r == nil || webhook == nil || err == nil || code < http.StatusInternalServerError {
		return
	}

	middleware.SetServerError(r.Context(), err, webhookServerErrorTags(r, webhook, node, organizationID))
}

func webhookServerErrorTags(r *http.Request, webhook *models.Webhook, node models.CanvasNode, organizationID string) map[string]string {
	tags := map[string]string{
		"webhook_id": uuidTag(webhook.ID),
		"node_id":    node.NodeID,
		"canvas_id":  uuidTag(node.WorkflowID),
	}
	if organizationID != "" {
		tags["organization_id"] = organizationID
	}
	if deliveryID := strings.TrimSpace(r.Header.Get("X-GitHub-Delivery")); len(deliveryID) == 36 && uuid.Validate(deliveryID) == nil {
		tags["github_delivery_id"] = deliveryID
	}
	return tags
}

func uuidTag(id uuid.UUID) string {
	if id == uuid.Nil {
		return ""
	}
	return id.String()
}

func (s *Server) replyWebhookError(w http.ResponseWriter, r *http.Request, webhook *models.Webhook, node models.CanvasNode, code int, err error, organizationID string) {
	message := fmt.Sprintf("error handling webhook: %v", err)
	log.WithFields(log.Fields{
		"webhook_id": webhook.ID.String(),
		"path":       r.URL.Path,
		"status":     code,
	}).Errorf("error handling webhook: %v", err)
	http.Error(w, message, code)
	if code < http.StatusInternalServerError {
		return
	}

	flushHTTPResponse(w)
	organizationID = organizationIDForWebhookError(r, node, organizationID)
	storeWebhookServerError(r, webhook, node, code, err, organizationID)
}

func organizationIDForWebhookError(r *http.Request, node models.CanvasNode, organizationID string) string {
	if organizationID != "" || r == nil {
		return organizationID
	}
	return organizationIDForWebhookNode(database.DB(r.Context()), node)
}

func flushHTTPResponse(w http.ResponseWriter) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return
	}
	flusher.Flush()
}

func integrationOrganizationID(integration *models.Integration) string {
	if integration == nil || integration.OrganizationID == uuid.Nil {
		return ""
	}
	return integration.OrganizationID.String()
}

func organizationIDForWebhookNode(tx *gorm.DB, node models.CanvasNode) string {
	if node.AppInstallationID != nil {
		integration, err := models.FindUnscopedIntegrationInTransaction(tx, *node.AppInstallationID)
		if err == nil && integration.OrganizationID != uuid.Nil {
			return integration.OrganizationID.String()
		}
	}

	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(tx, node.WorkflowID)
	if err != nil || canvas == nil || canvas.OrganizationID == uuid.Nil {
		return ""
	}
	return canvas.OrganizationID.String()
}

func (s *Server) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	webhookIDFromRequest := vars["webhookID"]
	webhookID, err := uuid.Parse(webhookIDFromRequest)
	if err != nil {
		http.Error(w, "webhook not found", http.StatusNotFound)
		return
	}

	webhook, err := models.FindWebhook(webhookID)
	if err != nil || linear.IsAppLevelWebhook(webhook.Metadata.Data()) {
		http.Error(w, "webhook not found", http.StatusNotFound)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxEventSize)
	defer r.Body.Close()

	body, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			http.Error(
				w,
				fmt.Sprintf("Request body is too large - must be up to %d bytes", MaxEventSize),
				http.StatusRequestEntityTooLarge,
			)

			return
		}

		http.Error(w, "Error reading request body", http.StatusBadRequest)
		return
	}

	if webhook.IsConfigurationSync() {
		s.handleConfigurationSyncWebhook(w, r, webhook, body)
		return
	}

	if webhook.IsManaged() {
		if code, err := s.authenticateFactoryWebhook(r.Context(), webhook, r.Header, body); err != nil {
			http.Error(w, err.Error(), code)
			return
		}
	}

	integration, err := linearReceiptIntegration(r.Context(), webhook)
	if err != nil {
		log.WithError(err).WithField("webhook_id", webhook.ID.String()).Error("failed to find webhook integration")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if integration != nil {
		s.handleDirectLinearWebhook(w, r, integration, webhook, body)
		return
	}

	nodes, err := models.FindActiveWebhookNodes(webhookID)
	if err != nil {
		http.Error(w, "webhook not found", http.StatusNotFound)
		return
	}
	if webhook.IsManaged() && len(nodes) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	eventType := r.Header.Get("X-GitHub-Event")
	mergeabilityWebhook := factoryactions.IsFactoryMergeabilityWebhook(webhook)
	if len(nodes) == 0 {
		if !mergeabilityWebhook || !factoryactions.IsGitHubFactoryMergeabilityEvent(eventType) {
			http.Error(w, "webhook not found", http.StatusNotFound)
			return
		}
		if code, err := factoryactions.VerifyGitHubFactoryMergeabilitySignature(
			r.Context(),
			s.encryptor,
			webhook,
			r.Header,
			body,
		); err != nil {
			http.Error(w, "invalid signature", code)
			return
		}
	}

	newEvents := []models.CanvasEvent{}
	onNewEvents := func(events []models.CanvasEvent) {
		newEvents = append(newEvents, events...)
	}

	touchedExecutions := map[uuid.UUID]uuid.UUID{}
	recordExecution := func(workflowID, executionID uuid.UUID) {
		touchedExecutions[executionID] = workflowID
	}

	var firstResponse *core.WebhookResponseBody

	for _, node := range nodes {
		code, response, organizationID, err := s.executeWebhookNode(r, body, node, onNewEvents, recordExecution)
		if err != nil {
			s.replyWebhookError(w, r, webhook, node, code, err, organizationID)
			return
		}

		if firstResponse == nil && response != nil && len(response.Body) > 0 {
			firstResponse = response
		}
	}

	for _, event := range newEvents {
		messages.PublishCanvasEventCreatedMessage(&event)
	}

	for executionID, workflowID := range touchedExecutions {
		if err := messages.PublishCanvasExecutionByID(workflowID, executionID); err != nil {
			log.Errorf("error publishing execution state for %s: %v", executionID, err)
		}
	}

	if mergeabilityWebhook && factoryactions.IsGitHubFactoryMergeabilityEvent(eventType) {
		payload := append([]byte(nil), body...)
		go factoryactions.RefreshFactoryPullRequestMergeabilityFromGitHubEvent(
			context.WithoutCancel(r.Context()),
			factoryactions.IntakeDependencies{Registry: s.registry, Encryptor: s.encryptor},
			webhook,
			eventType,
			payload,
		)
	}

	if firstResponse != nil {
		if firstResponse.ContentType != "" {
			w.Header().Set("Content-Type", firstResponse.ContentType)
		}
		w.WriteHeader(http.StatusOK)
		w.Write(firstResponse.Body)
	} else {
		w.WriteHeader(http.StatusOK)
	}
}

func (s *Server) executeWebhookNode(r *http.Request, body []byte, node models.CanvasNode, onNewEvents func([]models.CanvasEvent), recordExecution func(workflowID, executionID uuid.UUID)) (int, *core.WebhookResponseBody, string, error) {
	if node.Type == models.NodeTypeTrigger {
		return s.executeTriggerNode(database.DB(r.Context()), r, body, node, uuid.Nil, onNewEvents)
	}

	return s.executeActionNode(r.Context(), body, r.Header, r.URL.Query(), node, onNewEvents, recordExecution)
}

// lazyWebhookFactory reads the canvas only when a trigger calls it.
// A webhook must send its response before that lookup.
type lazyWebhookFactory struct {
	tx          *gorm.DB
	node        *models.CanvasNode
	once        sync.Once
	inner       *contexts.FactoryContext
	err         error
	onNewEvents func([]models.CanvasEvent)
	accessCheck contexts.PullRequestAccessCheck
}

func newLazyWebhookFactory(tx *gorm.DB, node *models.CanvasNode, onNewEvents func([]models.CanvasEvent)) *lazyWebhookFactory {
	return &lazyWebhookFactory{tx: tx, node: node, onNewEvents: onNewEvents}
}

func (l *lazyWebhookFactory) load() (*contexts.FactoryContext, error) {
	l.once.Do(func() {
		canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(l.tx, l.node.WorkflowID)
		if err != nil || canvas == nil || canvas.FactoryID == nil {
			l.err = errors.New("app is not owned by a factory")
			return
		}
		l.inner = contexts.NewFactoryContext(l.tx, canvas, nil)
	})
	return l.inner, l.err
}

func (l *lazyWebhookFactory) CreateWorkOrder(params core.WorkOrderParams) (*core.WorkOrder, bool, error) {
	inner, err := l.load()
	if err != nil {
		return nil, false, err
	}
	return inner.CreateWorkOrder(params)
}

func (l *lazyWebhookFactory) FindWorkOrder(params core.FindWorkOrderParams) (*core.WorkOrder, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.FindWorkOrder(params)
}

func (l *lazyWebhookFactory) UpdateWorkOrderStatus(params core.UpdateWorkOrderStatusParams) (*core.WorkOrder, bool, error) {
	inner, err := l.load()
	if err != nil {
		return nil, false, err
	}
	return inner.UpdateWorkOrderStatus(params)
}

func (l *lazyWebhookFactory) AddWorkOrderComment(params core.AddWorkOrderCommentParams) error {
	inner, err := l.load()
	if err != nil {
		return err
	}
	return inner.AddWorkOrderComment(params)
}

func (l *lazyWebhookFactory) AddWorkOrderArtifact(params core.AddWorkOrderArtifactParams) (*core.WorkOrderArtifact, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.AddWorkOrderArtifact(params)
}

func (l *lazyWebhookFactory) ReportWorkOrderCheck(params core.ReportWorkOrderCheckParams) (*core.WorkOrderCheck, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.ReportWorkOrderCheck(params)
}

func (l *lazyWebhookFactory) SetWorkOrderStatusNote(params core.SetWorkOrderStatusNoteParams) (*core.WorkOrderStatusNote, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.SetWorkOrderStatusNote(params)
}

func (l *lazyWebhookFactory) AddPullRequest(params core.AddPullRequestParams) (*core.PullRequest, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.AddPullRequest(params)
}

func (l *lazyWebhookFactory) UpdatePullRequest(params core.UpdatePullRequestParams) (*core.PullRequest, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.UpdatePullRequest(params)
}

func (l *lazyWebhookFactory) FindPullRequest(params core.FindPullRequestParams) (*core.PullRequestMatch, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.FindPullRequest(params)
}

func (l *lazyWebhookFactory) AddPullRequestActivity(params core.AddPullRequestActivityParams) (*core.PullRequestActivityResult, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.AddPullRequestActivity(params)
}

func (l *lazyWebhookFactory) UpdatePullRequestActivity(params core.UpdatePullRequestActivityParams) (*core.PullRequestActivityResult, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.UpdatePullRequestActivity(params)
}

func (l *lazyWebhookFactory) VCSProvider() (string, error) {
	inner, err := l.load()
	if err != nil {
		return "", err
	}
	return inner.VCSProvider()
}

func (l *lazyWebhookFactory) GitHubHost() (string, error) {
	inner, err := l.load()
	if err != nil {
		return "", err
	}
	return inner.GitHubHost()
}

func (l *lazyWebhookFactory) ListRepositories() ([]string, error) {
	inner, err := l.load()
	if err != nil {
		return nil, err
	}
	return inner.ListRepositories()
}

func (s *Server) executeTriggerNode(tx *gorm.DB, r *http.Request, body []byte, node models.CanvasNode, receiptID uuid.UUID, onNewEvents func([]models.CanvasEvent)) (int, *core.WebhookResponseBody, string, error) {
	if err := configuration.RejectKeepMarkers(node.NodeID, node.Configuration.Data()); err != nil {
		return http.StatusUnprocessableEntity, nil, "", err
	}
	ctx := r.Context()
	if delivery := r.Header.Get("X-GitHub-Delivery"); delivery != "" {
		tx = tx.WithContext(logging.WithRequestLogFields(ctx, log.Fields{"gh-id": delivery}))
	}
	skip, err := contexts.SkipPausedIntakeFeed(tx, node.WorkflowID)
	if err != nil {
		return http.StatusInternalServerError, nil, "", err
	}
	if skip {
		return http.StatusOK, nil, "", nil
	}

	ref := node.Ref.Data()
	trigger, err := s.registry.GetTrigger(ref.Trigger.Name)
	if err != nil {
		return http.StatusInternalServerError, nil, "", fmt.Errorf("trigger not found: %w", err)
	}

	var integrationCtx core.IntegrationContext
	var integration *models.Integration
	if node.AppInstallationID != nil {
		loaded, integrationErr := models.FindUnscopedIntegrationInTransaction(tx, *node.AppInstallationID)
		if integrationErr != nil {
			template, _ := node.Metadata.Data()[models.FactoryAppTemplateMetadataKey].(map[string]any)
			if template["id"] != models.FactoryAppTemplateCustomAutomationID || template["startMode"] != models.FactoryCustomAutomationPROpenedMode || template["onlyOrgMembers"] != true || !errors.Is(integrationErr, gorm.ErrRecordNotFound) {
				return http.StatusInternalServerError, nil, "", integrationErr
			}
		} else {
			integration = loaded
			integrationCtx = contexts.NewIntegrationContext(tx, &node, integration, s.encryptor, s.registry, onNewEvents)
		}
	}

	httpContext := s.registry.HTTPContextInTransaction(tx)
	var accessCheck contexts.PullRequestAccessCheck
	if integration != nil && integration.AppName == models.ProviderGitHub && integration.State == models.IntegrationStateReady {
		accessCheck = contexts.NewPullRequestAccessCheck(ctx, integrationCtx, httpContext)
	}
	factory := newLazyWebhookFactory(tx, &node, onNewEvents)
	factory.accessCheck = accessCheck
	events := core.EventContext(contexts.NewEventContext(tx, &node, nil, onNewEvents).WithPullRequestAccessCheck(accessCheck))
	if receiptID != uuid.Nil {
		events = &linearReceiptEvents{inner: events, receiptID: receiptID}
	}

	code, response, err := trigger.HandleWebhook(core.WebhookRequestContext{
		Context:       ctx,
		Body:          body,
		Headers:       r.Header,
		Query:         r.URL.Query(),
		WorkflowID:    node.WorkflowID.String(),
		NodeID:        node.NodeID,
		Configuration: node.Configuration.Data(),
		Metadata:      contexts.NewNodeMetadataContext(tx, &node),
		Logger:        webhookNodeLogger(node, integration),
		HTTP:          s.registry.HTTPContext(),
		Webhook:       contexts.NewNodeWebhookContext(ctx, tx, s.encryptor, &node, s.BaseURL+s.BasePath),
		Events:        events,
		Integration:   integrationCtx,
		Factory:       factory,
	})
	return code, response, integrationOrganizationID(integration), err
}

func (s *Server) executeActionNode(ctx context.Context, body []byte, headers http.Header, query url.Values, node models.CanvasNode, onNewEvents func([]models.CanvasEvent), recordExecution func(workflowID, executionID uuid.UUID)) (int, *core.WebhookResponseBody, string, error) {
	if err := configuration.RejectKeepMarkers(node.NodeID, node.Configuration.Data()); err != nil {
		return http.StatusUnprocessableEntity, nil, "", err
	}
	ref := node.Ref.Data()
	action, err := s.registry.GetAction(ref.Component.Name)
	if err != nil {
		return http.StatusInternalServerError, nil, "", fmt.Errorf("action not found: %w", err)
	}

	tx := database.Conn()
	var integrationCtx core.IntegrationContext
	var integration *models.Integration
	if node.AppInstallationID != nil {
		loaded, integrationErr := models.FindUnscopedIntegrationInTransaction(tx, *node.AppInstallationID)
		if integrationErr != nil {
			return http.StatusInternalServerError, nil, "", integrationErr
		}

		integration = loaded
		integrationCtx = contexts.NewIntegrationContext(tx, &node, integration, s.encryptor, s.registry, onNewEvents)
	}

	code, response, err := action.HandleWebhook(core.WebhookRequestContext{
		Body:          body,
		Headers:       headers,
		Query:         query,
		WorkflowID:    node.WorkflowID.String(),
		NodeID:        node.NodeID,
		Configuration: node.Configuration.Data(),
		Metadata:      contexts.NewNodeMetadataContext(tx, &node),
		Logger:        webhookNodeLogger(node, integration),
		HTTP:          s.registry.HTTPContext(),
		Webhook:       contexts.NewNodeWebhookContext(ctx, tx, s.encryptor, &node, s.BaseURL+s.BasePath),
		Events:        contexts.NewEventContext(tx, &node, nil, onNewEvents),
		Integration:   integrationCtx,
		FindExecutionByKV: func(key string, value string) (*core.ExecutionContext, error) {
			execution, err := models.FirstNodeExecutionByKVInTransaction(tx, node.WorkflowID, node.NodeID, key, value)
			if err != nil {
				return nil, err
			}
			if err := configuration.RejectKeepMarkers(execution.NodeID, execution.Configuration.Data()); err != nil {
				return nil, err
			}

			if recordExecution != nil {
				recordExecution(execution.WorkflowID, execution.ID)
			}

			organizationID := ""
			var organizationUUID uuid.UUID
			var factoryID *uuid.UUID
			if workflow, err := models.FindCanvasWithoutOrgScopeInTransaction(tx, execution.WorkflowID); err == nil && workflow != nil {
				organizationID = workflow.OrganizationID.String()
				organizationUUID = workflow.OrganizationID
				factoryID = workflow.FactoryID
			}

			return &core.ExecutionContext{
				ID:             execution.ID,
				WorkflowID:     execution.WorkflowID.String(),
				OrganizationID: organizationID,
				NodeID:         execution.NodeID,
				BaseURL:        s.BaseURL,
				Configuration:  execution.Configuration.Data(),
				HTTP:           s.registry.HTTPContext(),
				Integration:    integrationCtx,
				Metadata:       contexts.NewExecutionMetadataContext(tx, execution),
				NodeMetadata:   contexts.NewNodeMetadataContext(tx, &node),
				ExecutionState: contexts.NewExecutionStateContext(tx, execution, onNewEvents),
				Requests:       contexts.NewExecutionRequestContext(tx, execution),
				Logger:         logging.ForExecution(execution),
				CanvasMemory:   contexts.NewCanvasMemoryContext(tx, execution.WorkflowID),
				Usage:          contexts.NewUsageContext(organizationUUID, execution),
				HostedLLM:      contexts.NewHostedLLMContext(tx, s.encryptor, organizationUUID, factoryID),
			}, nil
		},
		FindActiveExecutionByKV: func(key string, value string) (*core.ExecutionContext, error) {
			execution, err := models.FirstActiveNodeExecutionByKV(tx, node.WorkflowID, node.NodeID, key, value)
			if err != nil {
				return nil, err
			}
			if err := configuration.RejectKeepMarkers(execution.NodeID, execution.Configuration.Data()); err != nil {
				return nil, err
			}

			if recordExecution != nil {
				recordExecution(execution.WorkflowID, execution.ID)
			}

			organizationID := ""
			var organizationUUID uuid.UUID
			var factoryID *uuid.UUID
			if workflow, err := models.FindCanvasWithoutOrgScopeInTransaction(tx, execution.WorkflowID); err == nil && workflow != nil {
				organizationID = workflow.OrganizationID.String()
				organizationUUID = workflow.OrganizationID
				factoryID = workflow.FactoryID
			}

			return &core.ExecutionContext{
				ID:             execution.ID,
				WorkflowID:     execution.WorkflowID.String(),
				OrganizationID: organizationID,
				NodeID:         execution.NodeID,
				BaseURL:        s.BaseURL,
				Configuration:  execution.Configuration.Data(),
				HTTP:           s.registry.HTTPContext(),
				Integration:    integrationCtx,
				Metadata:       contexts.NewExecutionMetadataContext(tx, execution),
				NodeMetadata:   contexts.NewNodeMetadataContext(tx, &node),
				ExecutionState: contexts.NewExecutionStateContext(tx, execution, onNewEvents),
				Requests:       contexts.NewExecutionRequestContext(tx, execution),
				Logger:         logging.ForExecution(execution),
				CanvasMemory:   contexts.NewCanvasMemoryContext(tx, execution.WorkflowID),
				Usage:          contexts.NewUsageContext(organizationUUID, execution),
				HostedLLM:      contexts.NewHostedLLMContext(tx, s.encryptor, organizationUUID, factoryID),
			}, nil
		},
	})
	return code, response, integrationOrganizationID(integration), err
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	log.Infof("New WebSocket connection from %s", r.RemoteAddr)

	user, ok := middleware.GetUserFromContext(r.Context())
	if !ok {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindCanvas,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	canvasID, err := uuid.Parse(mux.Vars(r)["workflowId"])
	if err != nil {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindCanvas,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		http.Error(w, "workflow not found", http.StatusNotFound)
		return
	}

	allowed, err := s.canReadCanvas(r.Context(), user, canvasID)
	if err != nil || !allowed {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindCanvas,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		if err != nil {
			middleware.SetServerError(r.Context(), err, nil)
			http.Error(w, "Authorization check failed", http.StatusInternalServerError)
			return
		}
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	_, err = models.FindCanvas(user.OrganizationID, canvasID)
	if err != nil {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindCanvas,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		http.Error(w, "canvas not found", http.StatusNotFound)
		return
	}

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindCanvas,
			telemetry.WebSocketConnectionOutcomeUpgradeError,
		)
		if _, ok := err.(websocket.HandshakeError); !ok {
			log.Println(err)
		}
		log.Errorf("Failed to upgrade to WebSocket: %v", err)
		return
	}

	client := s.wsHub.NewClient(conn, canvasID.String())

	s.waitForSession(r, conn, client)
}

func (s *Server) waitForSession(r *http.Request, conn *websocket.Conn, client *ws.Client) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-client.Done:
			return
		case <-ticker.C:
			if !middleware.WebSocketSessionActive(r, s.jwt) {
				_ = conn.Close()
				return
			}
		}
	}
}

func isAPIPath(path string) bool {
	return strings.HasPrefix(path, "/admin/api") || strings.HasPrefix(path, "/api")
}

func shouldProxyToVite(path string) bool {
	return !isAPIPath(path)
}

func registerUnknownAPINotFound(router *mux.Router) {
	router.PathPrefix("/api").HandlerFunc(http.NotFound).Name("unknown-api")
	router.PathPrefix("/admin/api").HandlerFunc(http.NotFound).Name("unknown-admin-api")
}

// setupDevProxy configures a simple reverse proxy to the Vite development server
func (s *Server) setupDevProxy(webBasePath string) {
	viteHost := os.Getenv("VITE_DEV_HOST")
	if viteHost == "" {
		viteHost = "localhost"
	}

	vitePort := os.Getenv("VITE_DEV_PORT")
	if vitePort == "" {
		vitePort = "5173"
	}

	target, err := url.Parse(fmt.Sprintf("http://%s:%s", viteHost, vitePort))
	if err != nil {
		log.Fatalf("Error parsing Vite dev server URL: %v", err)
	}

	proxy := httputil.NewSingleHostReverseProxy(target) // #nosec G704 -- the proxy target comes only from trusted development configuration.

	proxy.ModifyResponse = func(res *http.Response) error {
		// The public listener sets the only X-Frame-Options value.
		res.Header.Del("X-Frame-Options")

		contentType := res.Header.Get("Content-Type")
		if !strings.HasPrefix(contentType, "text/html") {
			return nil
		}

		originalBody, err := io.ReadAll(res.Body)
		if err != nil {
			return err
		}
		_ = res.Body.Close()

		rendered, err := web.RenderIndexTemplate(originalBody)
		if err != nil {
			return err
		}

		res.Body = io.NopCloser(bytes.NewReader(rendered))
		res.ContentLength = int64(len(rendered))
		res.Header.Set("Content-Length", strconv.Itoa(len(rendered)))

		return nil
	}

	origDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = target.Host
	}

	proxyHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !shouldProxyToVite(r.URL.Path) {
			http.NotFound(w, r)
			return
		}

		proxy.ServeHTTP(w, r)
	})

	s.Router.PathPrefix(webBasePath).Handler(proxyHandler)
}

func getAvatarURL(providers []models.AccountProvider) string {
	for _, provider := range providers {
		if provider.AvatarURL != "" {
			return provider.AvatarURL
		}
	}
	return ""
}

func getBaseURL() string {
	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		port := os.Getenv("PORT")
		if port == "" {
			port = "8000"
		}
		baseURL = fmt.Sprintf("http://localhost:%s", port)
	}
	return baseURL
}

// getAllowedOrigins returns the list of origins permitted to establish
// WebSocket connections. It reads a comma-separated list from
// ALLOWED_WS_ORIGINS and falls back to BASE_URL for single-tenant
// deployments.
func getAllowedOrigins() []string {
	if raw := os.Getenv("ALLOWED_WS_ORIGINS"); raw != "" {
		parts := strings.Split(raw, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	}
	return []string{getBaseURL()}
}

// makeOriginChecker returns a CheckOrigin function that validates the
// WebSocket handshake Origin header against the allowed list per RFC 6454.
// Requests without an Origin header (non-browser clients such as CLI or
// server-to-server) are permitted, since those rely on Authorization-header
// auth which is not susceptible to cross-site WebSocket hijacking.
func makeOriginChecker(allowed []string) func(*http.Request) bool {
	set := make(map[string]struct{}, len(allowed))
	for _, o := range allowed {
		if u, err := url.Parse(strings.TrimRight(o, "/")); err == nil && u.Host != "" {
			set[strings.ToLower(u.Scheme+"://"+u.Host)] = struct{}{}
		}
	}
	return func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return false
		}
		_, ok := set[strings.ToLower(u.Scheme+"://"+u.Host)]
		return ok
	}
}

func (l *lazyWebhookFactory) EmitPullRequestEvent(nodeID, payloadType string, payload any) error {
	if nodeID == l.node.NodeID {
		return contexts.EmitFactoryPullRequestEvent(l.tx, l.node, payloadType, payload, l.onNewEvents, l.accessCheck)
	}
	inner, err := l.load()
	if err != nil {
		return err
	}
	return inner.WithNewEvents(l.onNewEvents).EmitPullRequestEvent(nodeID, payloadType, payload)
}
