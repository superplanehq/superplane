package models_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestRevokeSessionsKeepsTheLaterTime(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	now := time.Now().UTC().Truncate(time.Microsecond)
	connection := &models.SSOConnection{
		ID:                   uuid.New(),
		OrganizationID:       r.Organization.ID,
		Protocol:             models.SSOProtocolOIDC,
		Preset:               models.SSOPresetOkta,
		DisplayName:          "Okta",
		Status:               models.SSOStatusActive,
		Enforcement:          models.SSOEnforcementRequired,
		DefaultRole:          models.RoleOrgOperator,
		MaxSessionAgeSeconds: models.SSODefaultSessionAge,
		Config:               datatypes.JSON(`{}`),
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	require.NoError(t, database.Conn().Create(connection).Error)
	subject := "subject-1"
	userID := r.User
	identity := &models.SSOIdentity{
		ConnectionID:   connection.ID,
		OrganizationID: r.Organization.ID,
		AccountID:      r.Account.ID,
		UserID:         &userID,
		Subject:        &subject,
		Email:          "ada@example.com",
		Active:         true,
		ProvisionedBy:  models.SSOProvisionedByJIT,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	require.NoError(t, database.Conn().Create(identity).Error)

	t2 := now.Add(-time.Minute)
	t1 := t2.Add(-time.Minute)
	t3 := now
	require.NoError(t, identity.RevokeSessions(database.Conn(), t2))
	requireRevokedAt(t, identity, t2)
	require.NoError(t, identity.RevokeSessions(database.Conn(), t1))
	requireRevokedAt(t, identity, t2)
	require.NoError(t, identity.RevokeSessions(database.Conn(), t3))
	requireRevokedAt(t, identity, t3)
}

func TestListSSOIdentitiesUserNameUsesNameOrEmail(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	now := time.Now().UTC().Truncate(time.Microsecond)
	connection := &models.SSOConnection{
		ID:                   uuid.New(),
		OrganizationID:       r.Organization.ID,
		Protocol:             models.SSOProtocolOIDC,
		Preset:               models.SSOPresetOkta,
		DisplayName:          "Okta",
		Status:               models.SSOStatusActive,
		Enforcement:          models.SSOEnforcementRequired,
		DefaultRole:          models.RoleOrgOperator,
		MaxSessionAgeSeconds: models.SSODefaultSessionAge,
		Config:               datatypes.JSON(`{}`),
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	require.NoError(t, database.Conn().Create(connection).Error)
	scimAccount, err := models.CreateAccount("SCIM Ada", "scim-ada@example.com")
	require.NoError(t, err)
	scimName := "Ada.SCIM@example.com"
	scimSubject := "scim-subject"
	scimIdentity := &models.SSOIdentity{
		ConnectionID:   connection.ID,
		OrganizationID: r.Organization.ID,
		AccountID:      scimAccount.ID,
		Subject:        &scimSubject,
		SCIMUserName:   &scimName,
		Email:          "other@example.com",
		Active:         true,
		ProvisionedBy:  models.SSOProvisionedBySCIM,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	require.NoError(t, database.Conn().Create(scimIdentity).Error)
	jitSubject := "jit-subject"
	userID := r.User
	jitIdentity := &models.SSOIdentity{
		ConnectionID:   connection.ID,
		OrganizationID: r.Organization.ID,
		AccountID:      r.Account.ID,
		UserID:         &userID,
		Subject:        &jitSubject,
		Email:          "ada@example.com",
		Active:         true,
		ProvisionedBy:  models.SSOProvisionedByJIT,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	require.NoError(t, database.Conn().Create(jitIdentity).Error)

	named, namedTotal, err := models.ListSSOIdentities(database.Conn(), connection.ID, "userName", "ada.scim@example.com", 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), namedTotal)
	require.Equal(t, []uuid.UUID{scimIdentity.ID}, identityIDs(named))

	emailed, emailedTotal, err := models.ListSSOIdentities(database.Conn(), connection.ID, "userName", "ada@example.com", 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), emailedTotal)
	require.Equal(t, []uuid.UUID{jitIdentity.ID}, identityIDs(emailed))
}

func identityIDs(identities []models.SSOIdentity) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(identities))
	for _, identity := range identities {
		ids = append(ids, identity.ID)
	}
	return ids
}

func requireRevokedAt(t *testing.T, identity *models.SSOIdentity, want time.Time) {
	t.Helper()
	require.NotNil(t, identity.SessionsRevokedAt)
	require.Equal(t, want, identity.SessionsRevokedAt.UTC().Truncate(time.Microsecond))

	var stored models.SSOIdentity
	require.NoError(t, database.Conn().First(&stored, "id = ?", identity.ID).Error)
	require.NotNil(t, stored.SessionsRevokedAt)
	require.Equal(t, want, stored.SessionsRevokedAt.UTC().Truncate(time.Microsecond))
}
