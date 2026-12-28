package public

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func (s *Server) gitHubAppCreationCallbacks(r *http.Request, w http.ResponseWriter, integration *models.Integration) *core.IntegrationCreationCallbacks {
	db := database.DB(r.Context())
	var claim string
	var claimedCtx core.HTTPRequestContext
	return &core.IntegrationCreationCallbacks{
		Claim: func(ctx core.HTTPRequestContext, state string) (core.HTTPRequestContext, error) {
			fresh, identifier, err := integration.ClaimGitHubAppCreation(db, state)
			if err != nil {
				return ctx, err
			}
			claim = identifier
			ctx.Integration = contexts.NewIntegrationContext(db, nil, fresh, s.encryptor, s.registry, nil)
			ctx.IntegrationSetup = contexts.NewIntegrationSetupContext(fresh)
			claimedCtx = ctx
			return ctx, nil
		},
		Finalize: func(write func(core.HTTPRequestContext)) error {
			// GitHub can finish conversion after the browser disconnects.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			defer cancel()
			buffer := httptest.NewRecorder()
			err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
				fresh, err := integration.LockClaimedGitHubAppCreation(tx, claim)
				if err != nil {
					return err
				}
				ctx := claimedCtx
				ctx.Response = buffer
				ctx.Integration = contexts.NewIntegrationContext(tx, nil, fresh, s.encryptor, s.registry, nil)
				ctx.IntegrationSetup = contexts.NewIntegrationSetupContext(fresh)
				write(ctx)
				if buffer.Code != http.StatusSeeOther {
					return fmt.Errorf("GitHub App creation failed with status %d", buffer.Code)
				}
				if !fresh.IsLegacy() {
					// The App now exists in GitHub, so earlier setup steps are no longer valid.
					updated := datatypes.NewJSONType(models.SetupState{CurrentStep: github.AppInstallStep(buffer.Header().Get("Location"))})
					fresh.SetupState = &updated
				}
				fresh.ClearGitHubAppCreationClaim()
				return tx.Save(fresh).Error
			})
			if err != nil {
				return err
			}
			if err := writeIntegrationResponse(w, buffer); err != nil {
				claimedCtx.Logger.WithError(err).Debug("could not deliver GitHub App installation redirect")
			}
			return nil
		},
		Restart: func() error {
			state, err := crypto.Base64String(32)
			if err != nil {
				return err
			}
			// Renew the prompt even if the browser closed while GitHub responded.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			defer cancel()
			return integration.RestartClaimedGitHubAppCreation(database.DB(ctx), claim, state)
		},
	}
}

func writeIntegrationResponse(w http.ResponseWriter, buffer *httptest.ResponseRecorder) error {
	for key, values := range buffer.Header() {
		w.Header()[key] = values
	}
	w.WriteHeader(buffer.Code)
	if buffer.Body.Len() == 0 {
		return nil
	}
	_, err := w.Write(buffer.Body.Bytes())
	return err
}
