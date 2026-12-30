package public

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

func isGitHubManifestCallback(r *http.Request, integration *models.Integration) bool {
	return integration.AppName == "github" && github.IsManifestCallbackPath(r.URL.Path)
}

func githubCallbackWithoutApp(integration *models.Integration) bool {
	if integration.AppName != "github" {
		return false
	}
	metadata := integration.Metadata.Data()
	if hosted, _ := metadata["hostedApp"].(bool); hosted {
		return false
	}
	legacyApp, _ := metadata["githubApp"].(map[string]any)
	if id, _ := legacyApp["id"].(float64); id > 0 {
		return false
	}
	appID, _ := contexts.NewIntegrationPropertyStorage(integration).GetString(common.PropertyAppID)
	return appID == ""
}

func withoutSavedGitHubApp(db *gorm.DB) *gorm.DB {
	return models.WithoutGitHubAppIdentity(db, common.PropertyAppID)
}

func (s *Server) authorizeGitHubManifestCallback(w http.ResponseWriter, r *http.Request, integration *models.Integration) (*http.Request, bool) {
	// Hosted integrations do not handle private callbacks.
	if hosted, _ := integration.Metadata.Data()["hostedApp"].(bool); hosted {
		http.NotFound(w, r)
		return r, false
	}
	session, valid := middleware.RealAccountSessionFromRequest(r, s.jwt)
	accountID, err := uuid.Parse(session.AccountID)
	if !valid || err != nil || r.Header.Get("Authorization") != "" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return r, false
	}
	if !middleware.AdmitAccount(w, r, accountID) {
		return r, false
	}
	if !s.canCompleteGitHubManifest(r, integration, accountID, session.SSO) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return r, false
	}
	ctx := github.WithManifestCallbackAccess(r.Context(), accountID, integration.ID, func(tx *gorm.DB, fresh *models.Integration) core.IntegrationContext {
		return contexts.NewIntegrationContext(tx, nil, fresh, s.encryptor, s.registry, nil)
	})
	return r.WithContext(ctx), true
}

func (s *Server) canCompleteGitHubManifest(r *http.Request, integration *models.Integration, accountID uuid.UUID, ssoClaim string) bool {
	ctx := r.Context()
	db := database.DB(ctx)
	orgID := integration.OrganizationID
	if _, err := models.FindOrganizationByIDInTransaction(db, orgID.String()); err != nil {
		return false
	}
	member, err := models.FindActiveHumanUserByAccountAndOrganization(db, orgID, accountID)
	if err != nil || s.authService == nil {
		return false
	}
	if s.sso != nil {
		required, err := s.sso.CheckOrganizationAccess(ctx, member, enterprise.SSOAccessSession{AccountID: accountID, SSO: ssoClaim})
		if err != nil || required != nil {
			return false
		}
	}
	allowed, err := s.authService.CheckOrganizationPermission(ctx, member.ID.String(), orgID.String(), "integrations", "update")
	return err == nil && allowed
}
