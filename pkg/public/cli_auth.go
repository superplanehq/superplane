package public

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"gorm.io/gorm"
)

const (
	cliDeviceLifetime   = 10 * time.Minute
	cliPollInterval     = 5
	cliDeviceStartLimit = 60
	cliUserCodeAttempts = 5
)

type cliOrganizationChoice struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Slug string    `json:"slug"`
}

type cliApprovalView struct {
	AccountID     uuid.UUID               `json:"account_id"`
	RequestedAt   time.Time               `json:"requested_at"`
	State         string                  `json:"state"`
	Email         string                  `json:"email"`
	Organizations []cliOrganizationChoice `json:"organizations"`
}

type cliApprovalDecision struct {
	Decision       string     `json:"decision"`
	AccountID      uuid.UUID  `json:"account_id"`
	UserCode       string     `json:"user_code"`
	OrganizationID *uuid.UUID `json:"organization_id"`
}

type cliRequestError struct {
	status int
	body   cliauth.Error
}

func (e *cliRequestError) Error() string { return e.body.Code }

func cliError(status int, code string) *cliRequestError {
	return &cliRequestError{status: status, body: cliauth.Error{Code: code}}
}

func (s *Server) startCLIDevice(w http.ResponseWriter, r *http.Request) {
	if middleware.IsOwnerSetupRequired() {
		writeCLIError(w, cliError(http.StatusConflict, "owner_setup_required"))
		return
	}

	proof := cliRandomSecret()
	session := &models.CLIDeviceSession{
		ID:          uuid.New(),
		DeviceHash:  crypto.HashToken(proof),
		UserCode:    cliUserCode(),
		State:       models.CLIDevicePending,
		StartedFrom: cliClientIP(r),
	}
	err := models.CreateCLIDeviceSession(database.DB(r.Context()), session, cliDeviceLifetime, cliDeviceStartLimit)
	if errors.Is(err, models.ErrCLIDeviceStartLimit) {
		w.Header().Set("Retry-After", "60")
		writeCLIError(w, cliError(http.StatusTooManyRequests, "rate_limited"))
		return
	}
	if err != nil {
		writeCLIError(w, err)
		return
	}
	writeCLIJSON(w, http.StatusOK, cliauth.DeviceGrant{
		RequestID:  session.ID,
		DeviceCode: proof,
		UserCode:   session.UserCode,
		ExpiresIn:  int(cliDeviceLifetime.Seconds()),
		Interval:   cliPollInterval,
	})
}

func (s *Server) pollCLIDevice(w http.ResponseWriter, r *http.Request) {
	hash, ok := readCLIDeviceProof(w, r)
	if !ok {
		return
	}

	// Reject excess polls before any database access.
	now := time.Now()
	if cliPolls.throttle(hash, now) {
		writeCLIError(w, cliError(http.StatusTooManyRequests, cliauth.SlowDown))
		return
	}

	ctx := r.Context()
	// Ordinary pending polls only read the session, so they neither write nor
	// compete with the browser approval for the row lock.
	if session, err := models.FindCLIDeviceSessionByProof(database.DB(ctx), hash); err == nil &&
		session.State == models.CLIDevicePending && now.Before(session.ExpiresAt) {
		cliPolls.pending(hash, now)
		writeCLIError(w, cliError(http.StatusBadRequest, cliauth.Pending))
		return
	}

	var grant cliauth.TokenGrant
	var pending *cliRequestError
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		session, err := models.LockCLIDeviceSessionByProof(tx, hash)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return cliError(http.StatusBadRequest, cliauth.InvalidGrant)
		}
		if err != nil {
			return err
		}
		now := time.Now()
		if err := checkCLIDeviceGrant(session, now); err != nil {
			return err
		}
		if session.State == models.CLIDevicePending {
			// Approval was not visible to the unlocked read above.
			pending = cliError(http.StatusBadRequest, cliauth.Pending)
			return nil
		}

		// Read the active membership without another row lock. Removal takes
		// the member lock first and revokes this session before it commits.
		identity, err := middleware.ResolveCLIIdentity(ctx, tx, session, s.sso)
		if middleware.IsCLISessionRejection(err) {
			return cliError(http.StatusBadRequest, cliauth.AccessDenied)
		}
		if err != nil {
			return err
		}
		now = time.Now()
		if err := checkCLIDeviceGrant(session, now); err != nil {
			return err
		}
		expiresAt := now.Add(authentication.AccountSessionTTL())
		deadline := session.SessionStartedAt.Add(authentication.AccountSessionMaxAge())
		if deadline.Before(expiresAt) {
			expiresAt = deadline
		}

		token := cliauth.CredentialPrefix + cliRandomSecret()
		tokenHash := crypto.HashToken(token)
		session.State = models.CLIDeviceRedeemed
		session.TokenHash = &tokenHash
		session.SessionExpiresAt = &expiresAt
		grant = cliauth.TokenGrant{AccessToken: token, Session: describeCLIIdentity(identity)}
		return session.Save(tx)
	})
	if err != nil {
		writeCLIError(w, err)
		return
	}
	if pending != nil {
		cliPolls.pending(hash, time.Now())
		writeCLIError(w, pending)
		return
	}
	writeCLIJSON(w, http.StatusOK, grant)
}

func checkCLIDeviceGrant(session *models.CLIDeviceSession, now time.Time) error {
	if !now.Before(session.ExpiresAt) {
		return cliError(http.StatusBadRequest, cliauth.Expired)
	}
	switch session.State {
	case models.CLIDeviceDenied, models.CLIDeviceCancelled, models.CLIDeviceRevoked:
		return cliError(http.StatusBadRequest, cliauth.AccessDenied)
	case models.CLIDeviceApproved:
		if session.SessionStartedAt == nil || !now.Before(session.SessionStartedAt.Add(authentication.AccountSessionMaxAge())) {
			return cliError(http.StatusBadRequest, cliauth.Expired)
		}
		return nil
	case models.CLIDevicePending:
		return nil
	default:
		return cliError(http.StatusBadRequest, cliauth.InvalidGrant)
	}
}

func (s *Server) cancelCLIDevice(w http.ResponseWriter, r *http.Request) {
	hash, ok := readCLIDeviceProof(w, r)
	if !ok {
		return
	}

	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		session, err := models.LockCLIDeviceSessionByProof(tx, hash)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !time.Now().Before(session.ExpiresAt) {
			return nil
		}
		switch session.State {
		case models.CLIDevicePending, models.CLIDeviceApproved:
			session.State = models.CLIDeviceCancelled
		case models.CLIDeviceRedeemed:
			// The polling response may have been lost when the CLI cancelled.
			session.State = models.CLIDeviceRevoked
		default:
			return nil
		}
		return session.Save(tx)
	})
	if err != nil {
		writeCLIError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCLIDeviceApproval(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetAccountFromContext(r.Context())
	if !ok {
		writeCLIError(w, cliError(http.StatusUnauthorized, "sign_in_required"))
		return
	}
	if middleware.IsSupportSessionActive(r) {
		writeCLIError(w, cliError(http.StatusForbidden, "support_session"))
		return
	}
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil {
		writeCLIError(w, cliError(http.StatusNotFound, cliauth.Expired))
		return
	}

	db := database.DB(r.Context())
	if r.Method == http.MethodPost {
		var decision cliApprovalDecision
		if !readCLIJSON(w, r, &decision) {
			return
		}
		var rejectedCode *cliRequestError
		err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			rejectedCode, err = s.decideCLIDevice(r, tx, account, id, decision)
			return err
		})
		if err != nil {
			writeCLIError(w, err)
			return
		}
		if rejectedCode != nil {
			writeCLIError(w, rejectedCode)
			return
		}
	}
	view, err := loadCLIApprovalView(db, account, id)
	if err != nil {
		writeCLIError(w, err)
		return
	}
	writeCLIJSON(w, http.StatusOK, view)
}

func loadCLIApprovalView(db *gorm.DB, account *models.Account, id uuid.UUID) (*cliApprovalView, error) {
	session, err := models.FindCLIDeviceSession(db, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, cliError(http.StatusNotFound, cliauth.Expired)
	}
	if err != nil {
		return nil, err
	}
	if !time.Now().Before(session.ExpiresAt) ||
		(session.AccountID != nil && *session.AccountID != account.ID) {
		return nil, cliError(http.StatusNotFound, cliauth.Expired)
	}

	view := &cliApprovalView{
		AccountID:     account.ID,
		RequestedAt:   session.CreatedAt,
		State:         session.State,
		Email:         account.Email,
		Organizations: []cliOrganizationChoice{},
	}
	if session.State != models.CLIDevicePending {
		return view, nil
	}
	organizations, err := models.ListCLIOrganizationsForAccount(db, account.ID)
	if err != nil {
		return nil, err
	}
	if len(organizations) == 0 {
		return view, nil
	}
	if err := requireCLIOrganizationBefore(db, account.ID, session.CreatedAt); err != nil {
		return nil, err
	}
	for _, organization := range organizations {
		view.Organizations = append(view.Organizations, cliOrganizationChoice{ID: organization.ID, Name: organization.Name, Slug: organization.Slug})
	}
	return view, nil
}

// decideCLIDevice returns a separate code rejection so that the request can
// record a failed attempt and still return the correct HTTP error after commit.
func (s *Server) decideCLIDevice(r *http.Request, tx *gorm.DB, account *models.Account, id uuid.UUID, decision cliApprovalDecision) (*cliRequestError, error) {
	if decision.AccountID != account.ID {
		return nil, cliError(http.StatusConflict, "account_changed")
	}
	if decision.Decision != "approve" && decision.Decision != "deny" {
		return nil, cliError(http.StatusBadRequest, "invalid_decision")
	}
	current, err := models.LockAccount(tx, account.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, cliError(http.StatusUnauthorized, "sign_in_required")
	}
	if err != nil {
		return nil, err
	}
	if current.IsBlocked() || current.PasswordVersion() != account.PasswordVersion() {
		return nil, cliError(http.StatusUnauthorized, "sign_in_required")
	}

	// Membership removal can lock the organization, then the member, then
	// the device sessions. Use the same order before approving a request.
	var member *models.User
	if decision.Decision == "approve" && decision.OrganizationID != nil {
		member, err = models.LockCLIApprovalMembership(tx, *decision.OrganizationID, current.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			member = nil
		} else if err != nil {
			return nil, err
		}
	}

	session, err := models.LockCLIDeviceSession(tx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, cliError(http.StatusNotFound, cliauth.Expired)
	}
	if err != nil {
		return nil, err
	}
	if !time.Now().Before(session.ExpiresAt) {
		return nil, cliError(http.StatusNotFound, cliauth.Expired)
	}
	if session.State != models.CLIDevicePending {
		return nil, cliError(http.StatusConflict, "request_closed")
	}

	if decision.Decision == "deny" {
		session.AccountID = &current.ID
		session.State = models.CLIDeviceDenied
		return nil, session.Save(tx)
	}

	code := strings.ToUpper(strings.TrimSpace(decision.UserCode))
	if subtle.ConstantTimeCompare([]byte(session.UserCode), []byte(code)) != 1 {
		session.FailedCodeAttempts++
		if session.FailedCodeAttempts >= cliUserCodeAttempts {
			session.State = models.CLIDeviceCancelled
			return cliError(http.StatusConflict, "request_closed"), session.Save(tx)
		}
		return cliError(http.StatusBadRequest, "invalid_user_code"), session.Save(tx)
	}
	if decision.OrganizationID == nil {
		return nil, cliError(http.StatusBadRequest, "organization_required")
	}
	if member == nil {
		return nil, cliError(http.StatusForbidden, "organization_unavailable")
	}
	if err := requireCLIOrganizationBefore(tx, current.ID, session.CreatedAt); err != nil {
		return nil, err
	}
	if err := s.approveCLIDevice(r, session, current, member); err != nil {
		return nil, err
	}
	return nil, session.Save(tx)
}

func requireCLIOrganizationBefore(db *gorm.DB, accountID uuid.UUID, requestedAt time.Time) error {
	eligible, err := models.HasCLIOrganizationBefore(db, accountID, requestedAt)
	if err != nil {
		return err
	}
	if !eligible {
		return cliError(http.StatusConflict, "new_request_required")
	}
	return nil
}

func (s *Server) approveCLIDevice(r *http.Request, session *models.CLIDeviceSession, account *models.Account, member *models.User) error {
	browser, err := authentication.AccountSessionFromRequest(r, s.jwt)
	if err != nil || browser.AccountID != account.ID.String() {
		return cliError(http.StatusUnauthorized, "sign_in_required")
	}
	if checker := s.sso; checker != nil {
		required, err := checker.CheckOrganizationAccess(r.Context(), member, enterprise.SSOAccessSession{
			AccountID: account.ID,
			SSO:       browser.SSO,
		})
		if err != nil {
			return err
		}
		if required != nil {
			target, err := url.Parse(required.StartURL)
			if err != nil {
				return err
			}
			query := target.Query()
			query.Set("redirect", cliauth.AuthorizePath+session.ID.String())
			target.RawQuery = query.Encode()
			failure := cliError(http.StatusUnauthorized, "sso_required")
			failure.body.StartURL = target.String()
			return failure
		}
	}

	session.AccountID = &account.ID
	session.PasswordVersion = account.PasswordVersion()
	session.UserID = &member.ID
	session.OrganizationID = &member.OrganizationID
	session.SSO = browser.SSO
	session.SessionStartedAt = &browser.SessionStart
	session.State = models.CLIDeviceApproved
	return nil
}

func (s *Server) handleCLISession(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		hash, err := middleware.BearerCLISessionHash(r)
		if err != nil {
			writeCLIError(w, cliError(http.StatusUnauthorized, "sign_in_required"))
			return
		}
		if err := models.RevokeCLIDeviceSession(database.DB(r.Context()), hash); err != nil {
			writeCLIError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	identity, err := middleware.AuthenticateCLISession(r, s.sso)
	if middleware.IsCLISessionRejection(err) {
		writeCLIError(w, cliError(http.StatusUnauthorized, "sign_in_required"))
		return
	}
	if err != nil {
		writeCLIError(w, err)
		return
	}
	writeCLIJSON(w, http.StatusOK, describeCLIIdentity(identity))
}

func describeCLIIdentity(identity *middleware.CLIIdentity) cliauth.Session {
	return cliauth.Session{
		AccountID:        identity.Account.ID,
		Email:            identity.Account.Email,
		UserID:           identity.User.ID,
		OrganizationID:   &identity.Organization.ID,
		Organization:     identity.Organization.Name,
		OrganizationSlug: identity.Organization.Slug,
	}
}

func cliRandomSecret() string {
	var random [32]byte
	rand.Read(random[:])
	return base64.RawURLEncoding.EncodeToString(random[:])
}

func cliUserCode() string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	var random [8]byte
	rand.Read(random[:])
	for i, b := range random {
		random[i] = alphabet[b&31]
	}
	return string(random[:4]) + "-" + string(random[4:])
}

func readCLIDeviceProof(w http.ResponseWriter, r *http.Request) (string, bool) {
	var proof cliauth.DeviceProof
	if !readCLIJSON(w, r, &proof) {
		return "", false
	}
	if len(proof.DeviceCode) != 43 {
		writeCLIError(w, cliError(http.StatusBadRequest, cliauth.InvalidGrant))
		return "", false
	}
	return crypto.HashToken(proof.DeviceCode), true
}

func readCLIJSON(w http.ResponseWriter, r *http.Request, body any) bool {
	if r.Header.Get("Content-Type") != "application/json" {
		writeCLIError(w, cliError(http.StatusUnsupportedMediaType, "invalid_request"))
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := decoder.Decode(body); err != nil || decoder.Decode(new(any)) != io.EOF {
		writeCLIError(w, cliError(http.StatusBadRequest, "invalid_request"))
		return false
	}
	return true
}

func writeCLIError(w http.ResponseWriter, err error) {
	var requestError *cliRequestError
	if !errors.As(err, &requestError) {
		log.WithError(err).Error("CLI authentication request failed")
		requestError = cliError(http.StatusInternalServerError, "server_error")
	}
	if requestError.body.StartURL != "" {
		w.Header().Set("X-SuperPlane-SSO-Start", requestError.body.StartURL)
	}
	writeCLIJSON(w, requestError.status, requestError.body)
}

func writeCLIJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
