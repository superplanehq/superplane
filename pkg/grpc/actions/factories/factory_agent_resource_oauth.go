package factories

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

type MCPOAuthStart struct {
	Session           authentication.AccountSession
	RedirectURI       string
	ClientMetadataURL string
}

func StartFactoryAgentResourceOAuth(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.StartFactoryAgentResourceOAuthRequest,
	start MCPOAuthStart,
) (*pb.StartFactoryAgentResourceOAuthResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to start MCP OAuth")
	}
	resourceID, err := uuid.Parse(strings.TrimSpace(req.GetResourceId()))
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid resource id"), "failed to start MCP OAuth")
	}
	accountID, sessionID, valid := mcpOAuthSessionIDs(start.Session)
	if !valid {
		return nil, grpcerrors.Unauthenticated(nil, "browser session required")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to start MCP OAuth")
	}
	resource, err := factory.FindAgentResource(db, resourceID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to start MCP OAuth")
	}
	if err := requireAgentResourceKindFeature(orgID, resource.Kind); err != nil {
		return nil, factoryErrorToStatus(err, "failed to start MCP OAuth")
	}
	if resource.Config.Data().MCPAuth() != models.FactoryAgentResourceAuthOAuth {
		return nil, factoryErrorToStatus(invalidArgument("this connection uses a header, not sign-in"), "failed to start MCP OAuth")
	}

	httpClient := mcpHTTPClient(deps)
	oauthCtx, cancel := mcp.TimeoutContext(ctx)
	defer cancel()

	discovery, err := mcp.Discover(oauthCtx, httpClient, resource.Config.Data().URL)
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("could not discover MCP authorization settings"), "failed to start MCP OAuth")
	}

	clientID, useDCR, err := discovery.SelectClientID(start.ClientMetadataURL)
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument(mcp.UserFacingOAuthError(err)), "failed to start MCP OAuth")
	}

	var clientSecret string
	if useDCR {
		registration, err := mcp.RegisterClient(oauthCtx, httpClient, discovery.AuthServer.RegistrationEndpoint, start.RedirectURI, start.ClientMetadataURL)
		if err != nil {
			return nil, factoryErrorToStatus(invalidArgument("the MCP server refused client registration"), "failed to start MCP OAuth")
		}
		clientID = registration.ClientID
		clientSecret = registration.ClientSecret
	}

	pkce, err := mcp.NewPKCE()
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to start MCP OAuth")
	}
	state, err := mcp.RandomState()
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to start MCP OAuth")
	}

	authURL, err := mcp.AuthorizationURL(
		discovery.AuthServer.AuthorizationEndpoint,
		clientID,
		start.RedirectURI,
		state,
		discovery.Resource,
		pkce,
	)
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid MCP authorization URL"), "failed to start MCP OAuth")
	}
	metadata := models.FactoryAgentResourceOAuthMetadata{
		AuthorizationEndpoint:     discovery.AuthServer.AuthorizationEndpoint,
		TokenEndpoint:             discovery.AuthServer.TokenEndpoint,
		PendingRevocationEndpoint: &discovery.AuthServer.RevocationEndpoint,
		RegistrationEndpoint:      discovery.AuthServer.RegistrationEndpoint,
		ClientID:                  clientID,
		Resource:                  discovery.Resource,
	}
	var revocation *oauthRevocation
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := mcp.LockFactoryAgentResourceOAuth(tx, resource.ID); err != nil {
			return err
		}
		config := resource.Config.Data()
		if err := resource.ReloadForUpdate(tx); err != nil {
			return err
		}
		if config.InvalidatesOAuth(resource.Config.Data()) {
			return invalidArgument("the MCP connection changed; start sign-in again")
		}
		previous := resource.OAuthMetadata.Data()
		if resource.VerifiedOAuthGrantExpiry().IsZero() || previous.Resource != metadata.Resource || previous.TokenEndpoint != metadata.TokenEndpoint || previous.ClientID != metadata.ClientID {
			revocation = captureOAuthRevocation(ctx, deps, tx, resource)
			for _, name := range []string{models.FactoryAgentResourceSecretAccessToken, models.FactoryAgentResourceSecretRefreshToken, models.FactoryAgentResourceSecretClientSecret} {
				if err := resource.DeleteSecret(tx, name); err != nil {
					return err
				}
			}
		} else {
			metadata.RevocationEndpoint = previous.RevocationEndpoint
			metadata.AccessTokenExpiresAt = previous.AccessTokenExpiresAt
			metadata.GrantVerified = previous.GrantVerified
		}
		if err := persistOAuthStart(ctx, tx, deps.Encryptor, resource, metadata, clientSecret, pkce.Verifier); err != nil {
			return err
		}
		return resource.SetOAuthPending(tx, state, time.Now().Add(10*time.Minute), accountID, sessionID)
	}); err != nil {
		return nil, factoryErrorToStatus(err, "failed to start MCP OAuth")
	}
	if revocation != nil {
		go revocation.run(context.WithoutCancel(ctx), httpClient)
	}

	return &pb.StartFactoryAgentResourceOAuthResponse{
		AuthorizationUrl: authURL,
		Resource:         serializeFactoryAgentResource(resource),
	}, nil
}

func DisconnectFactoryAgentResourceOAuth(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.DisconnectFactoryAgentResourceOAuthRequest,
) (*pb.DisconnectFactoryAgentResourceOAuthResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to disconnect MCP OAuth")
	}
	resourceID, err := uuid.Parse(strings.TrimSpace(req.GetResourceId()))
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid resource id"), "failed to disconnect MCP OAuth")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to disconnect MCP OAuth")
	}
	resource, err := factory.FindAgentResource(db, resourceID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to disconnect MCP OAuth")
	}
	if err := requireAgentResourceKindFeature(orgID, resource.Kind); err != nil {
		return nil, factoryErrorToStatus(err, "failed to disconnect MCP OAuth")
	}

	var revocation *oauthRevocation
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := mcp.LockFactoryAgentResourceOAuth(tx, resource.ID); err != nil {
			return err
		}
		if err := resource.ReloadForUpdate(tx); err != nil {
			return err
		}
		revocation = captureOAuthRevocation(ctx, deps, tx, resource)
		if err := resource.ClearOAuthPending(tx); err != nil {
			return err
		}
		if err := resource.DeleteSecrets(tx); err != nil {
			return err
		}
		if err := resource.SetOAuthMetadata(tx, models.FactoryAgentResourceOAuthMetadata{}); err != nil {
			return err
		}
		return resource.SetOAuthStatus(tx, models.FactoryAgentResourceOAuthNotConnected, "", nil)
	}); err != nil {
		return nil, factoryErrorToStatus(err, "failed to disconnect MCP OAuth")
	}
	revocation.run(ctx, mcpHTTPClient(deps))
	return &pb.DisconnectFactoryAgentResourceOAuthResponse{Resource: serializeFactoryAgentResource(resource)}, nil
}

func persistOAuthStart(
	ctx context.Context,
	db *gorm.DB,
	encryptor crypto.Encryptor,
	resource *models.FactoryAgentResource,
	metadata models.FactoryAgentResourceOAuthMetadata,
	clientSecret, verifier string,
) error {
	if err := resource.SetOAuthMetadata(db, metadata); err != nil {
		return err
	}
	encryptedVerifier, err := mcp.EncryptResourceSecret(ctx, encryption.ForDB(db, encryptor), resource.ID, verifier)
	if err != nil {
		return err
	}
	if err := resource.UpsertSecret(db, models.FactoryAgentResourceSecretCodeVerifier, encryptedVerifier); err != nil {
		return err
	}
	if clientSecret != "" {
		encryptedSecret, err := mcp.EncryptResourceSecret(ctx, encryption.ForDB(db, encryptor), resource.ID, clientSecret)
		if err != nil {
			return err
		}
		if err := resource.UpsertSecret(db, models.FactoryAgentResourceSecretPendingClientSecret, encryptedSecret); err != nil {
			return err
		}
	} else if err := resource.DeleteSecret(db, models.FactoryAgentResourceSecretPendingClientSecret); err != nil {
		return err
	}
	return resource.SetOAuthStatus(db, models.FactoryAgentResourceOAuthNotConnected, "", nil)
}

func factoryAgentPagePath(orgSlug, factoryKey string) string {
	return "/" + strings.Trim(orgSlug, "/") + "/workspaces/" + factoryKey + "/agent"
}

func CompleteFactoryAgentResourceOAuth(
	ctx context.Context,
	deps IntakeDependencies,
	session authentication.AccountSession,
	redirectURI, code, state, oauthError string,
) string {
	accountID, sessionID, valid := mcpOAuthSessionIDs(session)
	if deps.AuthService == nil || !valid || state == "" || (strings.TrimSpace(code) == "" && oauthError == "") {
		return ""
	}
	claimID, err := uuid.NewRandom()
	if err != nil {
		return ""
	}
	claim := claimID.String()
	db := database.DB(ctx)
	var resource *models.FactoryAgentResource
	var path, verifier, clientSecret string
	var connectedBy uuid.UUID
	if err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		resource, err = models.LockPendingFactoryAgentResourceOAuth(tx, state, accountID, sessionID)
		if err != nil {
			return err
		}
		if resource.HasLegacyOAuthAttempt() {
			return errors.New("MCP OAuth sign-in must be restarted")
		}
		member, err := models.FindActiveHumanUserByAccountAndOrganization(tx, resource.OrganizationID, accountID)
		if err != nil {
			return err
		}
		allowed, err := deps.AuthService.CheckOrganizationPermission(ctx, member.ID.String(), resource.OrganizationID.String(), "factories", "update")
		if err != nil {
			return err
		}
		if !allowed {
			return errors.New("MCP OAuth requires workspace update permission")
		}
		connectedBy = member.ID
		factory, err := models.FindFactory(tx, resource.OrganizationID, resource.FactoryID)
		if err != nil {
			return err
		}
		org, err := models.FindOrganizationByIDInTransaction(tx, resource.OrganizationID.String())
		if err != nil {
			return err
		}
		path = factoryAgentPagePath(org.Slug, factory.RouteSegment())
		if oauthError == "" {
			verifier, clientSecret = loadOAuthExchangeSecrets(ctx, tx, deps.Encryptor, resource)
		}
		return resource.ClaimOAuthAttempt(tx, claim)
	}); err != nil {
		return ""
	}

	status := models.FactoryAgentResourceOAuthNeedsReconnect
	metadata := resource.OAuthMetadata.Data()
	var message string
	var tokens *mcp.TokenResponse
	switch {
	case !mcp.ResourceMatchesEndpoint(metadata.Resource, resource.Config.Data().URL):
		message = "The OAuth resource does not match this MCP URL. Sign in again."
	case oauthError != "":
		status = models.FactoryAgentResourceOAuthVendorRejected
		message = "the authorization server did not approve the connection"
	case verifier == "":
		message = "the sign-in session expired"
	default:
		oauthCtx, cancel := mcp.TimeoutContext(ctx)
		defer cancel()
		tokens, err = mcp.ExchangeCode(oauthCtx, mcpHTTPClient(deps), metadata.TokenEndpoint, metadata.ClientID,
			clientSecret, redirectURI, code, verifier, metadata.Resource)
		if err != nil {
			message = "the authorization server refused the code exchange"
		}
	}
	if err := finishFactoryAgentResourceOAuth(ctx, deps, db, resource, claim, tokens, connectedBy, status, message); err != nil {
		return ""
	}
	return path
}

func mcpOAuthSessionIDs(session authentication.AccountSession) (accountID, sessionID uuid.UUID, valid bool) {
	accountID, accountErr := uuid.Parse(session.AccountID)
	sessionID, sessionErr := uuid.Parse(session.ID)
	return accountID, sessionID, accountErr == nil && sessionErr == nil && accountID != uuid.Nil && sessionID != uuid.Nil
}

func loadOAuthExchangeSecrets(ctx context.Context, tx *gorm.DB, encryptor crypto.Encryptor, resource *models.FactoryAgentResource) (string, string) {
	verifier, err := mcp.DecryptedResourceSecret(ctx, encryptor, tx, resource, models.FactoryAgentResourceSecretCodeVerifier)
	if err != nil || verifier == "" {
		return "", ""
	}
	clientSecret, err := mcp.DecryptedResourceSecret(ctx, encryptor, tx, resource, models.FactoryAgentResourceSecretPendingClientSecret)
	if err != nil {
		return "", ""
	}
	return verifier, clientSecret
}

func finishFactoryAgentResourceOAuth(ctx context.Context, deps IntakeDependencies, db *gorm.DB, resource *models.FactoryAgentResource,
	claim string, tokens *mcp.TokenResponse, connectedBy uuid.UUID, status, message string,
) error {
	connected := false
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := mcp.LockFactoryAgentResourceOAuth(tx, resource.ID); err != nil {
			return err
		}
		if err := resource.LockClaimedOAuthAttempt(tx, claim); err != nil {
			return err
		}
		if tokens != nil {
			grant := *resource
			err := tx.Transaction(func(grantTx *gorm.DB) error {
				if err := grant.SetOAuthStatus(grantTx, models.FactoryAgentResourceOAuthConnected, "", &connectedBy); err != nil {
					return err
				}
				if err := promotePendingOAuthSettings(grantTx, &grant); err != nil {
					return err
				}
				if strings.TrimSpace(tokens.RefreshToken) == "" {
					if err := grant.DeleteSecret(grantTx, models.FactoryAgentResourceSecretRefreshToken); err != nil {
						return err
					}
				}
				return mcp.StoreOAuthTokens(ctx, deps.Encryptor, grantTx, &grant, tokens)
			})
			connected = err == nil
			if connected {
				*resource = grant
			} else {
				message = "SuperPlane could not store the access token"
				if errors.Is(err, models.ErrFactoryAgentResourceURLTaken) {
					message = "This MCP server is already connected."
				}
			}
		}
		if !connected {
			if err := resource.SetOAuthStatus(tx, status, message, nil); err != nil {
				return err
			}
		}
		for _, name := range []string{models.FactoryAgentResourceSecretCodeVerifier, models.FactoryAgentResourceSecretPendingClientSecret} {
			if err := resource.DeleteSecret(tx, name); err != nil {
				return err
			}
		}
		return resource.ClearOAuthPending(tx)
	})
	if err == nil && connected {
		applyDefaultMCPWriteTools(ctx, deps, db, resource)
	}
	return err
}

func promotePendingOAuthSettings(tx *gorm.DB, resource *models.FactoryAgentResource) error {
	metadata := resource.OAuthMetadata.Data()
	if metadata.PendingRevocationEndpoint == nil {
		return nil
	}
	secret, err := resource.FindSecret(tx, models.FactoryAgentResourceSecretPendingClientSecret)
	switch {
	case errors.Is(err, models.ErrFactoryAgentResourceSecretNotFound):
		if err := resource.DeleteSecret(tx, models.FactoryAgentResourceSecretClientSecret); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if err := resource.UpsertSecret(tx, models.FactoryAgentResourceSecretClientSecret, secret.Value); err != nil {
			return err
		}
	}
	metadata.RevocationEndpoint = *metadata.PendingRevocationEndpoint
	metadata.PendingRevocationEndpoint = nil
	metadata.GrantVerified = true
	return resource.SetOAuthMetadata(tx, metadata)
}

type oauthRevocation struct {
	endpoint     string
	clientID     string
	clientSecret string
	refresh      string
}

func captureOAuthRevocation(
	ctx context.Context,
	deps IntakeDependencies,
	db *gorm.DB,
	resource *models.FactoryAgentResource,
) *oauthRevocation {
	if resource == nil || deps.Encryptor == nil || resource.VerifiedOAuthGrantExpiry().IsZero() {
		return nil
	}
	metadata := resource.OAuthMetadata.Data()
	if metadata.RevocationEndpoint == "" {
		return nil
	}
	refresh, _ := mcp.DecryptedResourceSecret(ctx, deps.Encryptor, db, resource, models.FactoryAgentResourceSecretRefreshToken)
	if refresh == "" {
		return nil
	}
	clientSecret, err := mcp.DecryptedResourceSecret(ctx, deps.Encryptor, db, resource, models.FactoryAgentResourceSecretClientSecret)
	if err != nil {
		return nil
	}
	return &oauthRevocation{
		endpoint:     metadata.RevocationEndpoint,
		clientID:     metadata.ClientID,
		clientSecret: clientSecret,
		refresh:      refresh,
	}
}

func (r *oauthRevocation) run(ctx context.Context, httpClient mcp.HTTPDoer) {
	if r == nil {
		return
	}
	oauthCtx, cancel := mcp.TimeoutContext(ctx)
	defer cancel()
	mcp.RevokeToken(oauthCtx, httpClient, r.endpoint, r.clientID, r.clientSecret, r.refresh)
}
