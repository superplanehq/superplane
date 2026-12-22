package public

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const maxClaudeSubscriptionBodyBytes = 16 * 1024

type claudeProgressRequest struct {
	AuthorizeURL string `json:"authorizeUrl"`
	Error        string `json:"error"`
	Attempt      int32  `json:"attempt"`
}

type claudeCheckpointRequest struct {
	Models       []models.ClaudeModel `json:"models"`
	Token        string               `json:"token"`
	AccountLabel string               `json:"accountLabel"`
}

// handleRunnerClaudeSubscriptionProgress records the sign-in link (with the
// reason after a rejected code), or ends the sign-in with an error that the
// member can read.
func (s *Server) handleRunnerClaudeSubscriptionProgress(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateClaudeSubscriptionRunner(w, r, runneraction.ClaudeSubscriptionLoginPurpose)
	if !ok {
		return
	}
	var request claudeProgressRequest
	if !readClaudeSubscriptionJSON(w, r, &request) {
		return
	}
	authorizeURL := strings.TrimSpace(request.AuthorizeURL)
	message := strings.TrimSpace(request.Error)
	if (authorizeURL == "" && message == "") || (authorizeURL != "" && (request.Attempt < 1 || !runneraction.ValidClaudeAuthorizeURL(authorizeURL))) {
		http.Error(w, "Invalid sign-in details", http.StatusBadRequest)
		return
	}
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		connection, err := lockActiveClaudeLoginConnection(tx, scope)
		if err != nil {
			return err
		}
		if authorizeURL == "" {
			return connection.RecordLoginError(tx, scope.TaskID, scope.Generation, message, time.Now())
		}
		return connection.RecordAuthorizeURL(tx, scope.TaskID, scope.Generation, request.Attempt, authorizeURL, message, time.Now())
	})
	if err != nil {
		writeClaudeSubscriptionError(w, r, err)
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"accepted": true})
}

// handleRunnerClaudeSubscriptionCode gives the sign-in task the code that its
// member submitted and accepts an acknowledgement once the runner has the code.
func (s *Server) handleRunnerClaudeSubscriptionCode(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateClaudeSubscriptionRunner(w, r, runneraction.ClaudeSubscriptionLoginPurpose)
	if !ok {
		return
	}
	var receipt struct {
		Attempt int32 `json:"attempt"`
	}
	if r.Method == http.MethodPost {
		if !readClaudeSubscriptionJSON(w, r, &receipt) {
			return
		}
		if receipt.Attempt < 1 {
			http.Error(w, "Invalid sign-in attempt", http.StatusBadRequest)
			return
		}
	}
	var code []byte
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		connection, err := lockActiveClaudeLoginConnection(tx, scope)
		if err != nil {
			return err
		}
		if r.Method == http.MethodPost {
			return connection.AcknowledgeCode(tx, scope.TaskID, scope.Generation, receipt.Attempt)
		}
		ciphertext, err := connection.ReadCode(scope.TaskID, scope.Generation)
		if err != nil || len(ciphertext) == 0 {
			return err
		}
		code, err = s.encryptor.Decrypt(r.Context(), ciphertext, []byte(connection.ID.String()))
		return err
	})
	if err != nil {
		writeClaudeSubscriptionError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		_ = writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
		return
	}
	if code == nil {
		_ = writeJSON(w, http.StatusOK, map[string]any{"pending": true})
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"code": string(code)})
}

// handleRunnerClaudeSubscriptionCheckpoint stores the token from `claude setup-token`.
func (s *Server) handleRunnerClaudeSubscriptionCheckpoint(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateClaudeSubscriptionRunner(w, r, runneraction.ClaudeSubscriptionLoginPurpose)
	if !ok {
		return
	}
	var request claudeCheckpointRequest
	if !readClaudeSubscriptionJSON(w, r, &request) {
		return
	}
	token := strings.TrimSpace(request.Token)
	if !runneraction.ValidClaudeOAuthToken(token) {
		http.Error(w, "Claude subscription token is invalid", http.StatusBadRequest)
		return
	}
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		connection, err := lockActiveClaudeLoginConnection(tx, scope)
		if err != nil {
			return err
		}
		ciphertext, err := s.encryptor.Encrypt(r.Context(), []byte(token), []byte(connection.ID.String()))
		if err != nil {
			return err
		}
		now := time.Now()
		if err := connection.StoreToken(tx, scope.TaskID, scope.Generation, ciphertext, request.AccountLabel, now); err != nil {
			return err
		}
		if !validClaudeCatalog(request.Models) {
			request.Models = nil
		}
		return connection.FinishCatalog(tx, request.Models, now)
	})
	if err != nil {
		writeClaudeSubscriptionError(w, r, err)
		return
	}
	_ = messages.PublishOrganizationClaudeConnectionUpdated(database.DB(r.Context()), scope.OrganizationID)
	_ = writeJSON(w, http.StatusOK, map[string]any{"accepted": true})
}

// CLI aliases can change between releases. Accept CLI identifiers, including context window variants.
var claudeCatalogID = regexp.MustCompile(`^[a-z][a-z0-9.-]*(\[1m\])?$`)

func validClaudeCatalog(catalog []models.ClaudeModel) bool {
	if catalog == nil || len(catalog) > 100 {
		return false
	}
	seen := make(map[string]bool, len(catalog))
	for _, m := range catalog {
		if len(m.ID) > 128 || !claudeCatalogID.MatchString(m.ID) || seen[m.ID] ||
			(m.ResolvedModel != "" && !models.IsClaudeNativeModelID(m.ResolvedModel)) ||
			strings.TrimSpace(m.DisplayName) == "" || len(m.DisplayName) > 256 ||
			strings.IndexFunc(m.DisplayName, unicode.IsControl) >= 0 || strings.Contains(m.ID+m.DisplayName, "sk-ant-") ||
			!validClaudeEffortLevels(m.SupportedEffortLevels) {
			return false
		}
		seen[m.ID] = true
	}
	return true
}

func validClaudeEffortLevels(reported *[]string) bool {
	if reported == nil {
		return true
	}
	levels := *reported
	for i, level := range levels {
		normalized, err := runneraction.NormalizeClaudeThinkingLevel(level)
		if err != nil || level == "" || level != normalized || slices.Contains(levels[:i], level) {
			return false
		}
	}
	return true
}

// The refresh task can read this version of the current member's token and replace its catalog once.
func (s *Server) handleRunnerClaudeSubscriptionCatalog(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateClaudeSubscriptionRunner(w, r, runneraction.ClaudeSubscriptionCatalogPurpose)
	if !ok {
		return
	}
	var request struct {
		Models []models.ClaudeModel `json:"models"`
	}
	if r.Method == http.MethodPost {
		if !readClaudeSubscriptionJSON(w, r, &request) {
			return
		}
		if !validClaudeCatalog(request.Models) {
			http.Error(w, "Invalid Claude model catalog", http.StatusBadRequest)
			return
		}
	}
	var token []byte
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		snapshot, err := models.FindScopedClaudeConnection(tx.Select("owner_user_id"), scope.OrganizationID, scope.ConnectionID)
		if err != nil {
			return err
		}
		// Member removal locks the member before it revokes the connection.
		if _, err := models.ActiveClaudeMember(tx, scope.OrganizationID, snapshot.OwnerUserID); err != nil {
			return err
		}
		connection, err := models.LockScopedClaudeConnection(tx, scope.OrganizationID, scope.ConnectionID)
		if err != nil {
			return err
		}
		if err := requireActiveClaudeSubscriptionTask(tx, scope); err != nil {
			return err
		}
		now := time.Now()
		if connection.CatalogTaskID == nil || *connection.CatalogTaskID != scope.TaskID ||
			connection.CredentialVersion != scope.Generation || !connection.HasUsableToken(now) {
			return models.ErrClaudeConnectionStale
		}
		if r.Method == http.MethodPost {
			return connection.FinishCatalog(tx, request.Models, now)
		}
		token, err = s.encryptor.Decrypt(r.Context(), connection.TokenCiphertext, []byte(connection.ID.String()))
		return err
	})
	if err != nil {
		writeClaudeSubscriptionError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		_ = writeJSON(w, http.StatusOK, map[string]string{"token": string(token)})
		return
	}
	_ = messages.PublishOrganizationClaudeConnectionUpdated(database.DB(r.Context()), scope.OrganizationID)
	_ = writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
}

func lockActiveClaudeLoginConnection(tx *gorm.DB, scope *runneraction.ClaudeSubscriptionScope) (*models.FactoryClaudeConnection, error) {
	// Member removal locks the organization before it revokes the connection.
	_, err := models.FindOrganizationByIDInTransaction(tx.Clauses(clause.Locking{Strength: "SHARE"}), scope.OrganizationID.String())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, models.ErrClaudeConnectionStale
	}
	if err != nil {
		return nil, err
	}
	connection, err := models.LockScopedClaudeConnection(tx, scope.OrganizationID, scope.ConnectionID)
	if err != nil {
		return nil, err
	}
	if err := requireActiveClaudeSubscriptionTask(tx, scope); err != nil {
		return nil, err
	}
	return connection, nil
}

// Keep task cancellation and completion from racing with the callback transaction.
func requireActiveClaudeSubscriptionTask(tx *gorm.DB, scope *runneraction.ClaudeSubscriptionScope) error {
	task, err := models.FindRunnerTask(tx.Clauses(clause.Locking{Strength: "SHARE"}), scope.TaskID)
	if errors.Is(err, models.ErrRunnerTaskNotFound) {
		return models.ErrClaudeConnectionStale
	}
	if err != nil {
		return err
	}
	if task.OrganizationID != scope.OrganizationID || task.State != models.RunnerTaskStateRunning || task.CancelRequestedAt != nil {
		return models.ErrClaudeConnectionStale
	}
	return nil
}

func (s *Server) authenticateClaudeSubscriptionRunner(w http.ResponseWriter, r *http.Request, purpose string) (*runneraction.ClaudeSubscriptionScope, bool) {
	token := bearerToken(r.Header.Get("Authorization"))
	if token == "" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	scope, err := runneraction.ParseClaudeSubscriptionToken(s.jwt, token, purpose)
	if err != nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	return scope, true
}

func readClaudeSubscriptionJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxClaudeSubscriptionBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil || json.Unmarshal(body, target) != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

func writeClaudeSubscriptionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case models.IsPermanentSubscriptionAdmissionError(err):
		// The sign-in was canceled or replaced. The runner stops.
		http.Error(w, "The Claude subscription task is no longer active", http.StatusConflict)
	default:
		// Error details can contain credentials. Log only the type.
		middleware.SetServerError(r.Context(), errors.New("claude subscription request failed"), map[string]string{"cause": safeCodexCheckpointCause(err)})
		http.Error(w, "Claude subscription request failed", http.StatusInternalServerError)
	}
}
