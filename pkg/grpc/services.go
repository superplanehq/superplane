package grpc

import (
	"errors"

	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/enterprise"
	adminRunnerActions "github.com/superplanehq/superplane/pkg/grpc/actions/admin/runners"
	organizationActions "github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	runnerActions "github.com/superplanehq/superplane/pkg/grpc/actions/runners"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/oidc"
	pbActions "github.com/superplanehq/superplane/pkg/protos/actions"
	pbAdminEnterprise "github.com/superplanehq/superplane/pkg/protos/admin/enterprise_features"
	pbAdminKeys "github.com/superplanehq/superplane/pkg/protos/admin/keys"
	pbAdminOrganizations "github.com/superplanehq/superplane/pkg/protos/admin/organizations"
	pbAdminRunners "github.com/superplanehq/superplane/pkg/protos/admin/runners"
	pbAdminSpending "github.com/superplanehq/superplane/pkg/protos/admin/spending"
	pbAdminSSO "github.com/superplanehq/superplane/pkg/protos/admin/sso"
	pbAdminTemplates "github.com/superplanehq/superplane/pkg/protos/admin/workspace_templates"
	pbAPIKeys "github.com/superplanehq/superplane/pkg/protos/api_keys"
	pbCanvases "github.com/superplanehq/superplane/pkg/protos/canvases"
	pbFactories "github.com/superplanehq/superplane/pkg/protos/factories"
	pbFiles "github.com/superplanehq/superplane/pkg/protos/files"
	pbGroups "github.com/superplanehq/superplane/pkg/protos/groups"
	pbIntegrations "github.com/superplanehq/superplane/pkg/protos/integrations"
	pbMe "github.com/superplanehq/superplane/pkg/protos/me"
	pbOrganizations "github.com/superplanehq/superplane/pkg/protos/organizations"
	pbRoles "github.com/superplanehq/superplane/pkg/protos/roles"
	pbSecrets "github.com/superplanehq/superplane/pkg/protos/secrets"
	pbSSO "github.com/superplanehq/superplane/pkg/protos/sso"
	pbTriggers "github.com/superplanehq/superplane/pkg/protos/triggers"
	pbUsers "github.com/superplanehq/superplane/pkg/protos/users"
	pbWidgets "github.com/superplanehq/superplane/pkg/protos/widgets"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/services"
)

type Services struct {
	Users                   pbUsers.UsersServer
	Groups                  pbGroups.GroupsServer
	Roles                   pbRoles.RolesServer
	Organizations           pbOrganizations.OrganizationsServer
	Integrations            pbIntegrations.IntegrationsServer
	Secrets                 pbSecrets.SecretsServer
	Me                      pbMe.MeServer
	Actions                 pbActions.ActionsServer
	Triggers                pbTriggers.TriggersServer
	Widgets                 pbWidgets.WidgetsServer
	Canvases                pbCanvases.CanvasesServer
	Factories               pbFactories.FactoriesServer
	Files                   pbFiles.FilesServer
	APIKeys                 pbAPIKeys.ApiKeysServer
	AdminRunners            pbAdminRunners.RunnersServer
	AdminSpending           pbAdminSpending.SpendingServer
	AdminKeys               pbAdminKeys.KeysServer
	AdminWorkspaceTemplates pbAdminTemplates.WorkspaceTemplatesServer
	AdminOrganizations      pbAdminOrganizations.AdminOrganizationsServer
	AdminEnterpriseFeatures pbAdminEnterprise.EnterpriseFeaturesServer
	SSO                     enterprise.SSO
	SSOAPI                  pbSSO.SSOServer
	AdminSSO                pbAdminSSO.AdminSSOServer
}

type ServicesConfig struct {
	EmailService     services.EmailService
	BaseURL          string
	WebhooksBaseURL  string
	RunnerAPIBaseURL string
	Encryptor        crypto.Encryptor
	EncryptionStore  *encryption.Store
	AuthService      authorization.Authorization
	Registry         *registry.Registry
	OIDCProvider     oidc.Provider
	JWTSigner        *jwt.Signer

	// Entitlements defaults to Community mode. Enterprise defaults to a
	// registry whose Community implementations refuse every operation.
	Entitlements licensing.Entitlements
	Enterprise   *enterprise.Registry
	// License reports installation license status for grant administration.
	// A nil license means no Enterprise license is active.
	License licensing.StatusProvider
}

func NewServices(cfg ServicesConfig) (*Services, error) {
	if cfg.JWTSigner == nil {
		return nil, errors.New("JWT signer is required")
	}

	entitlements := cfg.Entitlements
	if entitlements == nil {
		entitlements = licensing.Community
	}

	featureRegistry := cfg.Enterprise
	if featureRegistry == nil {
		featureRegistry = enterprise.NewRegistry()
	}

	billingImplementation, err := enterprise.Get[enterprise.BillingOperations](featureRegistry, enterprise.Billing)
	if err != nil {
		return nil, err
	}
	ssoImplementation, err := enterprise.Get[enterprise.SSO](featureRegistry, enterprise.SSOCapability)
	if err != nil {
		return nil, err
	}

	groups, err := NewGroupsService(cfg.AuthService, featureRegistry)
	if err != nil {
		return nil, err
	}
	roles, err := NewRoleService(cfg.AuthService, entitlements, featureRegistry)
	if err != nil {
		return nil, err
	}

	organizationService := NewOrganizationService(cfg.AuthService, cfg.Registry, cfg.OIDCProvider, cfg.BaseURL, cfg.WebhooksBaseURL, billingImplementation)
	organizationFeatures := enterprise.NewOrganizationFeatures(cfg.License)
	organizationService.enterpriseFeatures = organizationFeatures
	organizationService.invitations.Entitlements = entitlements
	organizationService.runners = organizationActions.NewRunnerService(runnerActions.NewRunnerManager(cfg.JWTSigner, cfg.RunnerAPIBaseURL))
	if cfg.EmailService != nil {
		organizationService.invitations.EmailService = cfg.EmailService
	}
	return &Services{
		Users:         NewUsersService(cfg.AuthService),
		Groups:        groups,
		Roles:         roles,
		Organizations: organizationService,
		Integrations:  NewIntegrationService(cfg.Encryptor, cfg.Registry),
		Secrets:       NewSecretService(cfg.Encryptor, cfg.AuthService),
		Me:            NewMeService(cfg.AuthService, cfg.Encryptor),
		Actions:       NewActionService(cfg.Registry),
		Triggers:      NewTriggerService(cfg.Registry),
		Widgets:       NewWidgetService(cfg.Registry),
		Canvases: NewCanvasService(
			cfg.AuthService,
			cfg.Registry,
			cfg.Encryptor,
			cfg.WebhooksBaseURL,
		),
		Factories: NewFactoryService(
			cfg.Registry,
			cfg.Encryptor,
			cfg.AuthService,
			cfg.WebhooksBaseURL,
		),
		Files:   NewFilesService(cfg.AuthService),
		APIKeys: NewAPIKeysService(cfg.AuthService),
		AdminRunners: NewAdminRunnersService(
			adminRunnerActions.NewService(
				cfg.JWTSigner,
				cfg.RunnerAPIBaseURL,
			),
		),
		AdminWorkspaceTemplates: newAdminWorkspaceTemplatesService(),
		AdminSpending:           &AdminSpendingService{},
		AdminKeys:               NewAdminKeysService(cfg.EncryptionStore),
		AdminOrganizations:      NewAdminOrganizationsService(cfg.AuthService),
		AdminEnterpriseFeatures: NewAdminEnterpriseFeaturesService(organizationFeatures),
		SSO:                     ssoImplementation,
		SSOAPI:                  NewSSOService(ssoImplementation),
		AdminSSO:                NewAdminSSOService(ssoImplementation),
	}, nil
}
