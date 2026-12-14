package public

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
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
)

type cliOrganizationChoice struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type cliApprovalView struct {
	UserCode      string                  `json:"user_code"`
	State         string                  `json:"state"`
	Email         string                  `json:"email"`
	Organizations []cliOrganizationChoice `json:"organizations"`
}

type cliApprovalDecision struct {
	Decision       string     `json:"decision"`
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

	now := time.Now()
	proof := cliRandomSecret()
	session := &models.CLIDeviceSession{
		ID:                  uuid.New(),
		DeviceHash:          crypto.HashToken(proof),
		UserCode:            cliUserCode(),
		State:               models.CLIDevicePending,
		StartedFrom:         middleware.ClientIP(r),
		CreatedAt:           now,
		ExpiresAt:           now.Add(cliDeviceLifetime),
		PollIntervalSeconds: cliPollInterval,
	}
	err := models.CreateCLIDeviceSession(database.DB(r.Context()), session, cliDeviceStartLimit)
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

	ctx := r.Context()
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
		if session.NextPollAt != nil && now.Before(*session.NextPollAt) {
			session.PollIntervalSeconds += cliPollInterval
			// Keep the backoff bounded by the lifetime of the request.
			session.PollIntervalSeconds = min(session.PollIntervalSeconds, int(cliDeviceLifetime.Seconds()))
			pending = cliError(http.StatusTooManyRequests, cliauth.SlowDown)
		} else if session.State == models.CLIDevicePending {
			pending = cliError(http.StatusBadRequest, cliauth.Pending)
		}
		if pending != nil {
			nextPoll := now.Add(time.Duration(session.PollIntervalSeconds) * time.Second)
			session.NextPollAt = &nextPoll
			return session.Save(tx)
		}

		identity, err := middleware.ResolveCLIIdentity(ctx, tx, session, s.sso)
		if middleware.IsCLISessionRejection(err) {
			return cliError(http.StatusBadRequest, cliauth.AccessDenied)
		}
		if err != nil {
			return err
		}
		token := cliauth.CredentialPrefix + cliRandomSecret()
		tokenHash := crypto.HashToken(token)
		expiresAt := now.Add(min(authentication.AccountSessionTTL(), authentication.AccountSessionMaxAge()))
		session.State = models.CLIDeviceRedeemed
		session.TokenHash = &tokenHash
		session.SessionStartedAt = &now
		session.SessionExpiresAt = &expiresAt
		grant = cliauth.TokenGrant{AccessToken: token, Session: describeCLIIdentity(identity)}
		return session.Save(tx)
	})
	if err != nil {
		writeCLIError(w, err)
		return
	}
	if pending != nil {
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
	case models.CLIDeviceDenied, models.CLIDeviceCancelled:
		return cliError(http.StatusBadRequest, cliauth.AccessDenied)
	case models.CLIDevicePending, models.CLIDeviceApproved:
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
		err := db.Transaction(func(tx *gorm.DB) error {
			return s.decideCLIDevice(r, tx, account, id, decision)
		})
		if err != nil {
			writeCLIError(w, err)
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

	view := &cliApprovalView{UserCode: session.UserCode, State: session.State, Email: account.Email}
	if session.State != models.CLIDevicePending {
		return view, nil
	}
	organizations, err := models.ListCLIOrganizationsForAccount(db, account.ID)
	if err != nil {
		return nil, err
	}
	for _, organization := range organizations {
		view.Organizations = append(view.Organizations, cliOrganizationChoice{ID: organization.ID, Name: organization.Name})
	}
	return view, nil
}

func (s *Server) decideCLIDevice(r *http.Request, tx *gorm.DB, account *models.Account, id uuid.UUID, decision cliApprovalDecision) error {
	current, err := models.LockAccount(tx, account.ID)
	if err != nil {
		return err
	}
	if current.IsBlocked() || current.PasswordVersion() != account.PasswordVersion() {
		return cliError(http.StatusUnauthorized, "sign_in_required")
	}
	session, err := models.LockCLIDeviceSession(tx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return cliError(http.StatusNotFound, cliauth.Expired)
	}
	if err != nil {
		return err
	}
	if !time.Now().Before(session.ExpiresAt) || session.State != models.CLIDevicePending {
		return cliError(http.StatusConflict, "request_closed")
	}

	session.AccountID = &account.ID
	switch decision.Decision {
	case "deny":
		session.State = models.CLIDeviceDenied
	case "approve":
		if err := s.approveCLIDevice(r, tx, session, current, decision.OrganizationID); err != nil {
			return err
		}
	default:
		return cliError(http.StatusBadRequest, "invalid_decision")
	}
	return session.Save(tx)
}

func (s *Server) approveCLIDevice(r *http.Request, tx *gorm.DB, session *models.CLIDeviceSession, account *models.Account, orgID *uuid.UUID) error {
	browser, err := authentication.AccountSessionFromRequest(r, s.jwt)
	if err != nil || browser.AccountID != account.ID.String() {
		return cliError(http.StatusUnauthorized, "sign_in_required")
	}

	organizations, err := models.ListCLIOrganizationsForAccount(tx, account.ID)
	if err != nil {
		return err
	}
	session.PasswordVersion = account.PasswordVersion()
	session.State = models.CLIDeviceApproved
	if orgID == nil && len(organizations) == 0 {
		return nil
	}
	if orgID == nil {
		return cliError(http.StatusBadRequest, "organization_required")
	}
	user, err := models.FindActiveHumanUserByAccountAndOrganization(tx, *orgID, account.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return cliError(http.StatusForbidden, "organization_unavailable")
	}
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(organizations, func(organization models.Organization) bool {
		return organization.ID == *orgID
	}) {
		return cliError(http.StatusForbidden, "organization_unavailable")
	}
	if checker := s.sso; checker != nil {
		required, err := checker.CheckOrganizationAccess(r.Context(), user, enterprise.SSOAccessSession{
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

	session.SSO = browser.SSO
	session.UserID = &user.ID
	session.OrganizationID = orgID
	return nil
}

// createCLIFirstOrganization grants an account-only session access to the
// existing organization creation operation. Its new owner membership and the
// session binding commit together.
func (s *Server) createCLIFirstOrganization(w http.ResponseWriter, r *http.Request) {
	identity, err := middleware.AuthenticateCLISession(r, s.sso)
	if middleware.IsCLISessionRejection(err) {
		writeCLIError(w, cliError(http.StatusUnauthorized, "sign_in_required"))
		return
	}
	if err != nil {
		writeCLIError(w, err)
		return
	}
	if identity.Organization != nil {
		writeCLIError(w, cliError(http.StatusConflict, "organization_already_exists"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	s.createOrganizationForAccount(w, r, identity.Account, identity.Session)
}

func requireFirstCLIOrganization(tx *gorm.DB, account *models.Account, session *models.CLIDeviceSession) error {
	current, err := models.LockAccount(tx, account.ID)
	if err != nil {
		return err
	}
	if current.IsBlocked() || session.PasswordVersion != current.PasswordVersion() {
		return cliError(http.StatusUnauthorized, "sign_in_required")
	}
	organizations, err := models.ListCLIOrganizationsForAccount(tx, account.ID)
	if err != nil {
		return err
	}
	if len(organizations) != 0 {
		return cliError(http.StatusConflict, "organization_already_exists")
	}
	return nil
}

func bindCLIFirstOrganization(tx *gorm.DB, session *models.CLIDeviceSession, accountID, organizationID uuid.UUID) error {
	owner, err := models.FindActiveHumanUserByAccountAndOrganization(tx, organizationID, accountID)
	if err != nil {
		return err
	}
	return session.BindFirstOrganization(tx, owner)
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
	session := cliauth.Session{AccountID: identity.Account.ID, Email: identity.Account.Email}
	if identity.Organization != nil {
		session.OrganizationID = &identity.Organization.ID
		session.Organization = identity.Organization.Slug
	}
	return session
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
	writeCLIJSON(w, requestError.status, requestError.body)
}

func writeCLIJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
