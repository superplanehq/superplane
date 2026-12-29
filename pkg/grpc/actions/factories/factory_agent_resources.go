package factories

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/githubapp"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	bitbucketintegration "github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

func ListFactoryAgentResources(
	ctx context.Context,
	organizationID string,
	req *pb.ListFactoryAgentResourcesRequest,
) (*pb.ListFactoryAgentResourcesResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list agent resources")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list agent resources")
	}

	kind := protoKindToModel(req.GetKind())
	if err := requireAgentResourceKindFeature(orgID, kind); err != nil {
		return nil, factoryErrorToStatus(err, "failed to list agent resources")
	}
	resources, err := factory.ListAgentResources(db, kind)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list agent resources")
	}

	out := make([]*pb.FactoryAgentResource, 0, len(resources))
	for i := range resources {
		out = append(out, serializeFactoryAgentResource(&resources[i]))
	}
	return &pb.ListFactoryAgentResourcesResponse{Resources: out}, nil
}

func CreateFactoryAgentResource(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.CreateFactoryAgentResourceRequest,
) (*pb.CreateFactoryAgentResourceResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create agent resource")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create agent resource")
	}
	kind := protoKindToModel(req.GetKind())
	if err := requireAgentResourceKindFeature(orgID, kind); err != nil {
		return nil, factoryErrorToStatus(err, "failed to create agent resource")
	}

	config, err := protoAgentResourceConfig(ctx, req)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create agent resource")
	}
	if err := authorizeContextRepository(ctx, db, deps, organizationID, factory, config); err != nil {
		return nil, factoryErrorToStatus(err, "failed to create agent resource")
	}
	resource, err := factory.CreateAgentResource(
		db,
		protoKindToModel(req.GetKind()),
		req.GetName(),
		req.GetEnabled(),
		config,
	)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create agent resource")
	}
	if resource.Kind == models.FactoryAgentResourceKindContextRepo {
		requestInitialVelocitySync(ctx, factory, "", velocityContextRepository(factory, resource))
		refreshWorkspaceRepositoryAutomations(ctx, deps, factory)
	}
	if resource.Kind == models.FactoryAgentResourceKindMCPServer && resource.Config.Data().MCPAuth() == models.FactoryAgentResourceAuthHeaders {
		applyDefaultMCPWriteTools(ctx, deps, db, resource)
	}
	return &pb.CreateFactoryAgentResourceResponse{Resource: serializeFactoryAgentResource(resource)}, nil
}

func UpdateFactoryAgentResource(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.UpdateFactoryAgentResourceRequest,
) (*pb.UpdateFactoryAgentResourceResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update agent resource")
	}
	resourceID, err := uuid.Parse(strings.TrimSpace(req.GetResourceId()))
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid resource id"), "failed to update agent resource")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update agent resource")
	}
	resource, err := factory.FindAgentResource(db, resourceID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update agent resource")
	}
	if err := requireAgentResourceKindFeature(orgID, resource.Kind); err != nil {
		return nil, factoryErrorToStatus(err, "failed to update agent resource")
	}

	var name *string
	if req.Name != nil {
		value := req.GetName()
		name = &value
	}
	var enabled *bool
	if req.Enabled != nil {
		value := req.GetEnabled()
		enabled = &value
	}
	if resource.Kind == models.FactoryAgentResourceKindMCPServer {
		if err := updateMCPResource(ctx, deps, db, resource, req, name, enabled); err != nil {
			return nil, factoryErrorToStatus(err, "failed to update agent resource")
		}
		return &pb.UpdateFactoryAgentResourceResponse{Resource: serializeFactoryAgentResource(resource)}, nil
	}

	var config *models.FactoryAgentResourceConfig
	if resource.Kind == models.FactoryAgentResourceKindSkill {
		if req.Markdown != nil {
			merged := resource.Config.Data()
			merged.Markdown = req.GetMarkdown()
			merged.Source = models.FactoryAgentResourceSourceInline
			config = &merged
		}
	} else if resource.Kind == models.FactoryAgentResourceKindSetup {
		if req.GetReplaceCommands() || len(req.GetCommands()) > 0 {
			merged := resource.Config.Data()
			merged.Commands = models.NormalizeSetupCommands(req.GetCommands())
			config = &merged
		}
	} else if resource.Kind == models.FactoryAgentResourceKindContextRepo {
		if req.Repository != nil || req.VcsProvider != nil || req.Ref != nil || req.Access != nil {
			merged := resource.Config.Data()
			if req.Repository != nil {
				merged.Repository = req.GetRepository()
			}
			if req.VcsProvider != nil {
				merged.VCSProvider = req.GetVcsProvider()
			}
			if req.Ref != nil {
				merged.Ref = req.GetRef()
			}
			if req.Access != nil {
				merged.Access = req.GetAccess()
			}
			config = &merged
		}
	}

	if resource.Kind == models.FactoryAgentResourceKindContextRepo && (config != nil || (enabled != nil && *enabled)) {
		merged := resource.Config.Data()
		if config != nil {
			merged = *config
		}
		if err := authorizeContextRepository(ctx, db, deps, organizationID, factory, merged); err != nil {
			return nil, factoryErrorToStatus(err, "failed to update agent resource")
		}
	}

	previousRepository := velocityContextRepository(factory, resource)
	if err := resource.Update(db, name, enabled, config); err != nil {
		return nil, factoryErrorToStatus(err, "failed to update agent resource")
	}
	if resource.Kind == models.FactoryAgentResourceKindContextRepo {
		requestInitialVelocitySync(ctx, factory, previousRepository, velocityContextRepository(factory, resource))
		refreshWorkspaceRepositoryAutomations(ctx, deps, factory)
	}
	return &pb.UpdateFactoryAgentResourceResponse{Resource: serializeFactoryAgentResource(resource)}, nil
}

func updateMCPResource(ctx context.Context, deps IntakeDependencies, db *gorm.DB, resource *models.FactoryAgentResource,
	req *pb.UpdateFactoryAgentResourceRequest, name *string, enabled *bool,
) error {
	if req.Url == nil && req.Auth == nil && len(req.GetHeaders()) == 0 && !req.GetReplaceDisabledTools() {
		return resource.Update(db, name, enabled, nil)
	}

	var revocation *oauthRevocation
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := mcp.LockFactoryAgentResourceOAuth(tx, resource.ID); err != nil {
			return err
		}
		if err := resource.ReloadForConfigUpdate(tx); err != nil {
			return err
		}
		current := resource.Config.Data()
		next := current
		if req.Url != nil {
			next.URL = strings.TrimSpace(req.GetUrl())
		}
		if req.Auth != nil {
			next.Auth = protoAuthToModel(req.GetAuth())
		}
		if len(req.GetHeaders()) > 0 || (req.Auth != nil && req.GetAuth() == pb.FactoryAgentResource_AUTH_OAUTH) {
			next.Headers = protoHeadersToModel(req.GetHeaders())
		}
		if req.GetReplaceDisabledTools() {
			next.DisabledTools = models.NormalizeDisabledTools(req.GetDisabledTools())
			next.ToolsDefaultApplied = true
		}
		if err := validateMCPURL(ctx, next.URL); err != nil {
			return err
		}
		if current.InvalidatesOAuth(next) {
			revocation = captureOAuthRevocation(ctx, deps, tx, resource)
		}
		return resource.Update(tx, name, enabled, &next)
	})
	if err == nil {
		revocation.run(ctx, mcpHTTPClient(deps))
	}
	return err
}

// authorizeContextRepository rejects a GitHub context repository the caller
// cannot access. The write token later covers every saved name on the
// installation, so the save must use the same access check as workspace
// repository selection. Workspaces that are not connected yet do not receive
// that token.
func authorizeContextRepository(
	ctx context.Context,
	db *gorm.DB,
	deps IntakeDependencies,
	organizationID string,
	factory *models.Factory,
	config models.FactoryAgentResourceConfig,
) error {
	provider := strings.ToLower(strings.TrimSpace(config.VCSProvider))
	if provider == models.ProviderBitbucket {
		return authorizeBitbucketContextRepository(db, deps, factory, config)
	}
	if provider != "" && provider != models.ProviderGitHub {
		return nil
	}
	if strings.TrimSpace(config.Repository) == "" {
		return nil
	}
	integrationID := strings.TrimSpace(factory.OnboardingConfigValue().VCSIntegrationID)
	if integrationID == "" || !githubapp.AccountConnectionRequired(ctx) {
		return nil
	}
	bindingID, err := uuid.Parse(integrationID)
	if err != nil {
		return err
	}
	binding, err := models.FindVCSProviderIntegrationBinding(db, bindingID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// A personal token or a customer GitHub App has no installation
		// binding. Its token already covers the whole installation.
		return nil
	}
	if err != nil {
		return err
	}
	if binding.Provider != models.ProviderGitHub {
		return nil
	}

	repository, err := findGitHubCatalogRepositoryByName(ctx, db, organizationID, config.Repository)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return grpcerrors.PermissionDenied(err, "repository is not accessible")
	}
	if err != nil {
		return err
	}
	if repository.InstallationID != binding.InstallationID {
		return grpcerrors.PermissionDenied(nil, "repository is not accessible")
	}
	return nil
}

// authorizeBitbucketContextRepository rejects a Read & Write Bitbucket
// repository that the workspace token cannot reach. Bitbucket tokens cannot
// be limited to some repositories, so agents push with the workspace token.
// A repository access token reaches only its own repository.
func authorizeBitbucketContextRepository(
	db *gorm.DB,
	deps IntakeDependencies,
	factory *models.Factory,
	config models.FactoryAgentResourceConfig,
) error {
	if !config.ContextRepoWritable() || strings.TrimSpace(config.Repository) == "" {
		return nil
	}
	if strings.TrimSpace(factory.OnboardingConfigValue().VCSIntegrationID) == "" {
		return nil
	}
	client, err := newFactoryBitbucketAPI(db, deps, factory)
	if err != nil {
		return err
	}
	if client.AuthType == bitbucketintegration.AuthTypeRepositoryAccessToken {
		return grpcerrors.PermissionDenied(nil, "a repository access token cannot change other repositories")
	}
	_, err = client.GetRepository(config.Repository)
	var apiError *bitbucketintegration.APIError
	if errors.As(err, &apiError) && (apiError.StatusCode == http.StatusForbidden || apiError.StatusCode == http.StatusNotFound) {
		return grpcerrors.PermissionDenied(err, "repository is not accessible")
	}
	return err
}

func DeleteFactoryAgentResource(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.DeleteFactoryAgentResourceRequest,
) (*pb.DeleteFactoryAgentResourceResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to delete agent resource")
	}
	resourceID, err := uuid.Parse(strings.TrimSpace(req.GetResourceId()))
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid resource id"), "failed to delete agent resource")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to delete agent resource")
	}
	resource, err := factory.FindAgentResource(db, resourceID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to delete agent resource")
	}
	if err := requireAgentResourceKindFeature(orgID, resource.Kind); err != nil {
		return nil, factoryErrorToStatus(err, "failed to delete agent resource")
	}
	var revocation *oauthRevocation
	if err := db.Transaction(func(tx *gorm.DB) error {
		if resource.Kind == models.FactoryAgentResourceKindMCPServer {
			if err := mcp.LockFactoryAgentResourceOAuth(tx, resource.ID); err != nil {
				return err
			}
			if err := resource.ReloadForUpdate(tx); err != nil {
				return err
			}
			revocation = captureOAuthRevocation(ctx, deps, tx, resource)
		}
		return resource.Delete(tx)
	}); err != nil {
		return nil, factoryErrorToStatus(err, "failed to delete agent resource")
	}
	revocation.run(ctx, mcpHTTPClient(deps))
	if resource.Kind == models.FactoryAgentResourceKindContextRepo {
		refreshWorkspaceRepositoryAutomations(ctx, deps, factory)
	}
	return &pb.DeleteFactoryAgentResourceResponse{}, nil
}

func serializeFactoryAgentResource(resource *models.FactoryAgentResource) *pb.FactoryAgentResource {
	config := resource.Config.Data()
	out := &pb.FactoryAgentResource{
		Id:            resource.ID.String(),
		FactoryId:     resource.FactoryID.String(),
		Kind:          modelKindToProto(resource.Kind),
		Name:          resource.Name,
		Enabled:       resource.Enabled,
		Url:           config.URL,
		Auth:          modelAuthToProto(config.MCPAuth()),
		Headers:       modelHeadersToProto(config.Headers),
		DisabledTools: config.DisabledTools,
		Commands:      config.Commands,
		VcsProvider:   config.VCSProvider,
		OauthError:    resource.OAuthError,
		CreatedAt:     timestamppb.New(resource.CreatedAt),
		UpdatedAt:     timestamppb.New(resource.UpdatedAt),
	}
	if config.MCPAuth() == models.FactoryAgentResourceAuthOAuth {
		out.OauthStatus = modelOAuthStatusToProto(resource.OAuthState())
	}
	if resource.Kind == models.FactoryAgentResourceKindSkill {
		out.Repository = config.Repository
		out.Ref = config.Ref
		out.Path = config.Path
		out.Markdown = config.Markdown
		if resource.IsSystemSkill() {
			out.SystemSkill = serializeSystemSkill(resource)
		}
	}
	if resource.Kind == models.FactoryAgentResourceKindContextRepo {
		out.Repository = config.Repository
		out.Ref = config.Ref
		out.Access = models.NormalizeContextRepoAccess(config.Access)
	}
	if resource.OAuthConnectedBy != nil {
		out.OauthConnectedByUserId = resource.OAuthConnectedBy.String()
	}
	if resource.OAuthConnectedAt != nil {
		out.OauthConnectedAt = timestamppb.New(*resource.OAuthConnectedAt)
	}
	return out
}

func protoAgentResourceConfig(ctx context.Context, req *pb.CreateFactoryAgentResourceRequest) (models.FactoryAgentResourceConfig, error) {
	switch req.GetKind() {
	case pb.FactoryAgentResource_KIND_SKILL:
		return models.FactoryAgentResourceConfig{
			Source:   models.FactoryAgentResourceSourceInline,
			Markdown: req.GetMarkdown(),
		}, nil
	case pb.FactoryAgentResource_KIND_SETUP_COMMAND:
		return models.FactoryAgentResourceConfig{
			Commands: models.NormalizeSetupCommands(req.GetCommands()),
		}, nil
	case pb.FactoryAgentResource_KIND_CONTEXT_REPO:
		return models.FactoryAgentResourceConfig{
			Repository:  req.GetRepository(),
			VCSProvider: req.GetVcsProvider(),
			Ref:         req.GetRef(),
			Access:      req.GetAccess(),
		}, nil
	}
	return protoMCPConfig(ctx, req.GetUrl(), req.GetAuth(), req.GetHeaders())
}

func protoMCPConfig(ctx context.Context, rawURL string, auth pb.FactoryAgentResource_Auth, headers []*pb.FactoryAgentResource_Header) (models.FactoryAgentResourceConfig, error) {
	config := models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       strings.TrimSpace(rawURL),
		Auth:      protoAuthToModel(auth),
		Headers:   protoHeadersToModel(headers),
	}
	if err := validateMCPURL(ctx, config.URL); err != nil {
		return models.FactoryAgentResourceConfig{}, err
	}
	return config, nil
}

func validateMCPURL(ctx context.Context, rawURL string) error {
	if err := mcp.ValidatePublicHTTPSURL(rawURL); err != nil {
		var denial core.NetworkDenial
		if errors.As(err, &denial) {
			core.NoteNetworkDenial(ctx)
		}
		return invalidArgument(err.Error())
	}
	return nil
}

func protoKindToModel(kind pb.FactoryAgentResource_Kind) string {
	switch kind {
	case pb.FactoryAgentResource_KIND_SKILL:
		return models.FactoryAgentResourceKindSkill
	case pb.FactoryAgentResource_KIND_SETUP_COMMAND:
		return models.FactoryAgentResourceKindSetup
	case pb.FactoryAgentResource_KIND_CONTEXT_REPO:
		return models.FactoryAgentResourceKindContextRepo
	case pb.FactoryAgentResource_KIND_MCP_SERVER, pb.FactoryAgentResource_KIND_UNSPECIFIED:
		return models.FactoryAgentResourceKindMCPServer
	default:
		return models.FactoryAgentResourceKindMCPServer
	}
}

func modelKindToProto(kind string) pb.FactoryAgentResource_Kind {
	if kind == models.FactoryAgentResourceKindSkill {
		return pb.FactoryAgentResource_KIND_SKILL
	}
	if kind == models.FactoryAgentResourceKindSetup {
		return pb.FactoryAgentResource_KIND_SETUP_COMMAND
	}
	if kind == models.FactoryAgentResourceKindContextRepo {
		return pb.FactoryAgentResource_KIND_CONTEXT_REPO
	}
	return pb.FactoryAgentResource_KIND_MCP_SERVER
}

func requireAgentResourceKindFeature(orgID uuid.UUID, kind string) error {
	if kind != models.FactoryAgentResourceKindSkill {
		return nil
	}
	return requireEnabledFeature(orgID, features.FeatureWorkspaceSkills, errWorkspaceSkillsDisabled)
}

func requireEnabledFeature(orgID uuid.UUID, featureID string, disabled error) error {
	enabled, err := models.HasExperimentalFeature(orgID, featureID)
	if err != nil {
		return err
	}
	if enabled {
		return nil
	}
	return disabled
}

func protoAuthToModel(auth pb.FactoryAgentResource_Auth) string {
	if auth == pb.FactoryAgentResource_AUTH_OAUTH {
		return models.FactoryAgentResourceAuthOAuth
	}
	return models.FactoryAgentResourceAuthHeaders
}

func modelAuthToProto(auth string) pb.FactoryAgentResource_Auth {
	if auth == models.FactoryAgentResourceAuthOAuth {
		return pb.FactoryAgentResource_AUTH_OAUTH
	}
	return pb.FactoryAgentResource_AUTH_HEADERS
}

func protoHeadersToModel(headers []*pb.FactoryAgentResource_Header) []models.FactoryAgentResourceHeader {
	out := make([]models.FactoryAgentResourceHeader, 0, len(headers))
	for _, header := range headers {
		if header == nil {
			continue
		}
		out = append(out, models.FactoryAgentResourceHeader{
			Name:       strings.TrimSpace(header.GetName()),
			SecretName: strings.TrimSpace(header.GetSecretName()),
			SecretKey:  strings.TrimSpace(header.GetSecretKey()),
		})
	}
	return out
}

func modelHeadersToProto(headers []models.FactoryAgentResourceHeader) []*pb.FactoryAgentResource_Header {
	out := make([]*pb.FactoryAgentResource_Header, 0, len(headers))
	for _, header := range headers {
		out = append(out, &pb.FactoryAgentResource_Header{
			Name:       header.Name,
			SecretName: header.SecretName,
			SecretKey:  header.SecretKey,
		})
	}
	return out
}

func modelOAuthStatusToProto(status string) pb.FactoryAgentResource_OAuthStatus {
	switch status {
	case models.FactoryAgentResourceOAuthConnected:
		return pb.FactoryAgentResource_OAUTH_STATUS_CONNECTED
	case models.FactoryAgentResourceOAuthNeedsReconnect:
		return pb.FactoryAgentResource_OAUTH_STATUS_NEEDS_RECONNECT
	case models.FactoryAgentResourceOAuthVendorRejected:
		return pb.FactoryAgentResource_OAUTH_STATUS_VENDOR_REJECTED
	case models.FactoryAgentResourceOAuthNotConnected:
		return pb.FactoryAgentResource_OAUTH_STATUS_NOT_CONNECTED
	default:
		return pb.FactoryAgentResource_OAUTH_STATUS_UNSPECIFIED
	}
}
