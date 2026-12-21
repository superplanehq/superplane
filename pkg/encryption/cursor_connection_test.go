package encryption

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/models"
)

func TestCursorCredentialStoreParticipatesInKeyMigration(t *testing.T) {
	db := storeTestDB(t)
	ctx := t.Context()
	organization := &models.Organization{ID: uuid.New(), Name: "cursor-encryption-" + uuid.NewString()}
	require.NoError(t, db.Create(organization).Error)
	t.Cleanup(func() { require.NoError(t, db.Unscoped().Delete(organization).Error) })
	account, err := models.CreateAccountInTransaction(db, "Cursor encryption", uuid.NewString()+"@example.com")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Unscoped().Delete(account).Error) })
	member, err := models.CreateUserInTransaction(db, organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Unscoped().Delete(member).Error) })
	store := NewStore(storeTestMasterKeys(t), "local-v1")
	require.NoError(t, store.Initialize(ctx))
	encryptor := NewApplicationEncryptor(crypto.NewVersionedEncryptor(store), store)
	connection := &models.CursorConnection{ID: uuid.New(), OrganizationID: organization.ID, OwnerUserID: member.ID}
	ciphertext, err := encryptor.Encrypt(ctx, []byte("private Cursor credential"), []byte(connection.ID.String()))
	require.NoError(t, err)
	expiry := time.Now().Add(time.Hour)
	connection.CredentialCiphertext, connection.CredentialExpiresAt = ciphertext, &expiry
	require.NoError(t, db.Create(connection).Error)
	target, err := store.CreateAndActivateDataKey(ctx)
	require.NoError(t, err)
	var location models.EncryptedStorageLocation
	for _, candidate := range models.ApplicationEncryptedStorage() {
		if candidate.Name == "cursor_connections.credential_ciphertext" {
			location = candidate
		}
	}
	require.NotNil(t, location.ReadPage)
	job := &models.ApplicationEncryptionMigration{ID: uuid.New(), TargetKeyID: target, RegistryVersion: RegistryVersion, StorageLocation: location.Name, State: "pending"}
	locations := []models.EncryptedStorageLocation{location}
	unreadable, err := NewMigrator(job, encryptor, nil, locations).ProcessBatch(ctx, db)
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Equal(t, "auditing", job.State)
	mismatches, err := NewAuditor(job, nil, locations).ProcessBatch(db)
	require.NoError(t, err)
	require.Empty(t, mismatches)
	require.Equal(t, "completed", job.State)
	saved, err := models.FindCursorConnection(db, organization.ID, member.ID)
	require.NoError(t, err)
	key, versioned, err := crypto.EncryptedDataKeyID(saved.CredentialCiphertext)
	require.NoError(t, err)
	require.True(t, versioned)
	require.Equal(t, target, key)
	plain, err := encryptor.Decrypt(ctx, saved.CredentialCiphertext, []byte(saved.ID.String()))
	require.NoError(t, err)
	require.Equal(t, "private Cursor credential", string(plain))
}
