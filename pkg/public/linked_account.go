package public

import (
	"errors"
	"net/http"
	"slices"

	"github.com/gorilla/mux"
	"github.com/markbates/goth"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"gorm.io/gorm"
)

func accountLinkedAccountResponses(linked []models.AccountLinkedAccount) []AccountLinkedAccountResponse {
	responses := make([]AccountLinkedAccountResponse, 0, len(linked))
	for _, account := range linked {
		responses = append(responses, AccountLinkedAccountResponse{
			Provider:   account.Provider,
			ProviderID: account.ProviderID,
			Username:   account.Username,
			Name:       account.Name,
			AvatarURL:  account.AvatarURL,
			Active:     account.Active,
		})
	}
	return responses
}

// accountLinkableProviders lists the services that a member can link now.
// A provider without an OAuth client cannot start the connect flow.
func accountLinkableProviders() []string {
	linkable := make([]string, 0, len(models.LinkableProviders))
	for _, provider := range models.LinkableProviders {
		if _, err := goth.GetProvider(provider); err == nil {
			linkable = append(linkable, provider)
		}
	}
	return linkable
}

func (s *Server) disconnectLinkedAccount(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if hasActiveSupportSession(r) {
		http.Error(w, "Linked accounts cannot change in a read-only support session", http.StatusForbidden)
		return
	}

	provider := mux.Vars(r)["provider"]
	if !slices.Contains(models.LinkableProviders, provider) {
		http.Error(w, "Unknown linked account", http.StatusBadRequest)
		return
	}
	providerID := mux.Vars(r)["providerID"]
	if providerID == "" {
		http.Error(w, "Linked account id is required", http.StatusBadRequest)
		return
	}

	err := models.DeleteAccountLinkedAccount(database.DB(r.Context()), account.ID, provider, providerID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		http.Error(w, "Linked account not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Errorf("Error removing linked %s account for %s: %v", provider, account.ID, err)
		http.Error(w, "Failed to remove linked account", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
