package me

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const cursorFixtureCredential = "cursor-fixture-private-credential"

func cursorFixture(t *testing.T) *CursorLogins {
	t.Helper()
	directory := t.TempDir()
	for _, name := range []string{"package.json", "index.cjs"} {
		content, err := os.ReadFile(filepath.Join("testdata", "cursor-sdk", name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(directory, name), content, 0600))
	}
	return &CursorLogins{
		sdkDirectory: directory,
		catalogClient: &http.Client{Transport: cursorCatalogTransport(func(*http.Request) (*http.Response, error) {
			return cursorCatalogResponse(http.StatusOK, `{"items":[]}`), nil
		})},
	}
}

func cursorTestEncryptor(t *testing.T) crypto.Encryptor {
	t.Helper()
	db := database.DB(t.Context())
	for _, table := range []string{"application_encryption_migrations", "application_encryption_keys"} {
		require.NoError(t, db.Exec("DELETE FROM "+table).Error)
	}
	master := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	masters, err := crypto.ParseLocalMasterKeys("local-cursor-test:" + master)
	require.NoError(t, err)
	store := encryption.NewStore(masters, "local-cursor-test")
	require.NoError(t, store.Initialize(t.Context()))
	return encryption.NewApplicationEncryptor(crypto.NewVersionedEncryptor(store), store)
}

func drainCursorLogins(ctx context.Context, t *testing.T, service *CursorLogins) {
	t.Helper()
	_, _ = service.Disconnect(ctx)
	require.Eventually(t, func() bool { return len(cursorLoginSlots) == 0 }, 6*time.Second, 20*time.Millisecond)
}

func TestCursorLoginSubprocessStoresOnlyEncryptedCredentials(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	db := database.DB(ctx)
	service := cursorFixture(t)
	providerStarted := make(chan bool, 1)
	providerWait, releaseProvider := context.WithCancel(t.Context())
	defer releaseProvider()
	service.catalogClient.Transport = cursorCatalogTransport(func(req *http.Request) (*http.Response, error) {
		providerStarted <- req.Header.Get("Authorization") == "Bearer "+cursorFixtureCredential
		select {
		case <-providerWait.Done():
			return cursorCatalogResponse(http.StatusOK, `{"items":[{"id":"cursor-model","isDefault":true}]}`), nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	})
	t.Cleanup(func() { drainCursorLogins(ctx, t, service) })
	require.NoError(t, os.WriteFile(filepath.Join(service.sdkDirectory, "mode"), []byte("repeated-url"), 0600))
	encryptor := cursorTestEncryptor(t)
	var logs bytes.Buffer
	previousOutput := log.StandardLogger().Out
	log.SetOutput(&logs)
	defer log.SetOutput(previousOutput)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	var responses [2]*pb.StartCursorConnectionResponse
	attemptIDs := [2]string{uuid.Must(uuid.NewV7()).String(), uuid.Must(uuid.NewV7()).String()}
	var errs [2]error
	var wg sync.WaitGroup
	for i := range responses {
		wg.Add(1)
		go func() { defer wg.Done(); responses[i], errs[i] = service.Start(ctx, encryptor, attemptIDs[i]) }()
	}
	wg.Wait()
	for i := range responses {
		require.NoError(t, errs[i])
		connection := responses[i].GetConnection()
		require.Equal(t, "pending", connection.GetStatus())
		require.Equal(t, "https://cursor.com/login?fixture=1", connection.GetLoginUrl())
		require.NotNil(t, connection.GetAttemptExpiresAt())
		require.NotEmpty(t, connection.GetAttemptId())
		if responses[i].GetStartedAttemptId() != "" {
			require.Equal(t, attemptIDs[i], connection.GetAttemptId())
		}
	}
	require.Equal(t, responses[0].GetConnection().GetAttemptId(), responses[1].GetConnection().GetAttemptId())
	require.ElementsMatch(t, []string{"", responses[0].GetConnection().GetAttemptId()},
		[]string{responses[0].GetStartedAttemptId(), responses[1].GetStartedAttemptId()})
	calls, err := os.ReadFile(filepath.Join(service.sdkDirectory, "calls"))
	require.NoError(t, err)
	require.Equal(t, "1\n", string(calls))
	require.NoError(t, os.WriteFile(filepath.Join(service.sdkDirectory, "result-1"), []byte("success"), 0600))
	require.Eventually(t, func() bool { c, err := service.Describe(ctx); return err == nil && c.Status == "ready" }, 5*time.Second, 20*time.Millisecond)
	select {
	case usingNewCredential := <-providerStarted:
		require.True(t, usingNewCredential)
	case <-time.After(5 * time.Second):
		t.Fatal("successful sign-in did not start a catalog refresh")
	}
	selection, err := models.SelectableCursorModels(db, r.Organization.ID, nil, r.User, "")
	require.NoError(t, err)
	require.Equal(t, models.CursorCatalogRefreshing, selection.Status)
	releaseProvider()
	require.Eventually(t, func() bool {
		selection, err := models.SelectableCursorModels(db, r.Organization.ID, nil, r.User, "")
		return err == nil && selection.DefaultModelID == "cursor-model"
	}, 5*time.Second, 20*time.Millisecond)
	drainCursorLoginsAfterCompletion(t)
	// A separate instance uses the same database and needs no cancellation map.
	replica := &CursorLogins{sdkDirectory: service.sdkDirectory}
	safe, err := replica.Start(ctx, encryptor, "")
	require.NoError(t, err)
	require.Equal(t, "ready", safe.GetConnection().GetStatus())
	require.Empty(t, safe.GetConnection().GetLoginUrl())
	require.NotNil(t, safe.GetConnection().GetCredentialExpiresAt())
	require.NotEmpty(t, safe.GetConnection().GetCredentialRevision())
	require.NotContains(t, protojson.Format(safe), cursorFixtureCredential)
	saved, err := models.FindCursorConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.NotContains(t, string(saved.CredentialCiphertext), cursorFixtureCredential)
	plain, err := encryptor.Decrypt(ctx, saved.CredentialCiphertext, []byte(saved.ID.String()))
	require.NoError(t, err)
	require.Equal(t, cursorFixtureCredential, string(plain))
	_, err = encryptor.Decrypt(ctx, saved.CredentialCiphertext, []byte(uuid.NewString()))
	require.Error(t, err)
	_, err = replica.Cancel(ctx, "")
	require.NoError(t, err)
	status, err := replica.Describe(ctx)
	require.NoError(t, err)
	require.Equal(t, "ready", status.Status)
	support.SetHostedDefaultModel(t, "hosted-model")
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	status, err = replica.Describe(ctx)
	require.NoError(t, err)
	require.Equal(t, "ready", status.Status)
	require.False(t, status.Available)
	_, err = service.Start(ctx, encryptor, "")
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	for range 2 {
		_, err = replica.Disconnect(ctx)
		require.NoError(t, err)
	}
	saved, err = models.FindCursorConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.Empty(t, saved.CredentialCiphertext)
	require.NotContains(t, logs.String(), cursorFixtureCredential)
	home, err := os.ReadFile(filepath.Join(service.sdkDirectory, "home-1"))
	require.NoError(t, err)
	_, err = os.Stat(string(home))
	require.True(t, os.IsNotExist(err), "the subprocess home must be removed")
}

func drainCursorLoginsAfterCompletion(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool { return len(cursorLoginSlots) == 0 }, 6*time.Second, 20*time.Millisecond)
}

func TestConcurrentCursorStartsSharePendingURLPoll(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	db := database.DB(ctx)
	service := cursorFixture(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	// An existing attempt makes both requests wait for the URL in PostgreSQL.
	attempt, started, err := models.BeginCursorLogin(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.True(t, started)

	type requestKey struct{}
	pollStarted := make(chan struct{})
	pause, resume := context.WithCancel(t.Context())
	var firstPoll sync.Once
	var followerPolled atomic.Bool
	const callback = "test:cursor-url-poll"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		_, locked := tx.Statement.Clauses["FOR"]
		if tx.Statement.Table != "cursor_connections" || locked {
			return
		}
		switch tx.Statement.Context.Value(requestKey{}) {
		case "leader":
			firstPoll.Do(func() {
				close(pollStarted)
				<-pause.Done()
			})
		case "follower":
			followerPolled.Store(true)
		}
	}))
	defer func() { require.NoError(t, db.Callback().Query().Remove(callback)) }()

	var response *pb.StartCursorConnectionResponse
	var startErr error
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		response, startErr = service.Start(context.WithValue(ctx, requestKey{}, "leader"), r.Encryptor, "")
	}()
	defer func() { resume(); <-finished }()
	select {
	case <-pollStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first start did not poll for a URL")
	}

	follower, cancel := context.WithTimeout(context.WithValue(ctx, requestKey{}, "follower"), time.Second)
	defer cancel()
	_, err = service.Start(follower, r.Encryptor, "")
	require.False(t, followerPolled.Load(), "the second start must share the in-flight poll")
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))

	const loginURL = "https://cursor.com/login?shared=1"
	require.NoError(t, attempt.RecordLoginURL(db, loginURL, time.Now()))
	resume()
	<-finished
	require.NoError(t, startErr)
	require.Equal(t, loginURL, response.GetConnection().GetLoginUrl())
}

func TestDescribeCursorConnectionDoesNotWaitForMemberLock(t *testing.T) {
	r := support.Setup(t)
	tx := database.DB(t.Context()).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var member models.User
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", r.User).First(&member).Error)

	ctx, cancel := context.WithTimeout(meContext(r), time.Second)
	defer cancel()
	status, err := cursorFixture(t).Describe(ctx)
	require.NoError(t, err)
	require.Equal(t, "disconnected", status.Status)
}

func TestCursorCancellationOnAnotherReplicaStopsTheProvider(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	service := cursorFixture(t)
	t.Cleanup(func() { drainCursorLogins(ctx, t, service) })
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	attemptID := uuid.Must(uuid.NewV7()).String()
	first, err := service.Start(ctx, r.Encryptor, attemptID)
	require.NoError(t, err)
	require.Equal(t, attemptID, first.GetStartedAttemptId())
	replica := &CursorLogins{sdkDirectory: service.sdkDirectory}
	pending, err := replica.Describe(ctx)
	require.NoError(t, err)
	require.Equal(t, attemptID, pending.GetAttemptId())
	status, err := replica.Cancel(ctx, strings.ToUpper(attemptID))
	require.NoError(t, err)
	require.Equal(t, "disconnected", status.GetStatus())
	drainCursorLoginsAfterCompletion(t)
	second, err := replica.Start(ctx, r.Encryptor, "")
	require.NoError(t, err)
	require.NotEmpty(t, second.GetStartedAttemptId())
	require.NotEqual(t, first.GetStartedAttemptId(), second.GetStartedAttemptId())
	require.Equal(t, uuid.Version(4), uuid.MustParse(second.GetStartedAttemptId()).Version())
	status, err = replica.Cancel(ctx, first.GetStartedAttemptId())
	require.NoError(t, err)
	require.Equal(t, second.GetStartedAttemptId(), status.GetAttemptId())
	status, err = service.Cancel(ctx, second.GetStartedAttemptId())
	require.NoError(t, err)
	require.Equal(t, "disconnected", status.GetStatus())
	drainCursorLoginsAfterCompletion(t)
	replay, err := service.Start(ctx, r.Encryptor, second.GetStartedAttemptId())
	require.NoError(t, err)
	require.Equal(t, "disconnected", replay.GetConnection().GetStatus())
}

func TestCursorLegacyClientStartAndCancelDuringRollout(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	db := database.DB(ctx)
	service := cursorFixture(t)
	t.Cleanup(func() { drainCursorLogins(ctx, t, service) })
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))

	// Older replicas omit expires_at when reserving an attempt ID.
	oldID := uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id)
		VALUES (?, ?, ?)`, r.Organization.ID, r.User, oldID).Error)
	freshID := uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO cursor_login_attempt_ids (organization_id, owner_user_id, attempt_id)
		VALUES (?, ?, ?)`, r.Organization.ID, r.User, freshID).Error)
	// A replica from before the reservation table only writes the connection.
	legacyAttemptID, deadline := uuid.New(), time.Now().Add(time.Minute).Truncate(time.Microsecond)
	legacyConnection := models.CursorConnection{
		ID: uuid.New(), OrganizationID: r.Organization.ID, OwnerUserID: r.User,
		AttemptID: &legacyAttemptID, AttemptExpiresAt: &deadline,
	}
	require.NoError(t, db.Create(&legacyConnection).Error)
	require.NoError(t, legacyConnection.EndLogin(db, time.Now()))

	// Exercise both API writers before reading the oldest and previous API quotas.
	for range 29 {
		_, err := service.Cancel(ctx, uuid.NewString())
		require.NoError(t, err)
	}
	// The previous API writes straight to replay history with a reservation time.
	require.NoError(t, db.Exec(`INSERT INTO cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id, reserved_at)
		VALUES (?, ?, ?, clock_timestamp())`, r.Organization.ID, r.User, uuid.New()).Error)
	require.NoError(t, db.Exec(`DELETE FROM cursor_login_attempt_ids
		WHERE organization_id = ? AND owner_user_id = ? AND expires_at <= clock_timestamp()`, r.Organization.ID, r.User).Error)
	var previousQuota int64
	require.NoError(t, db.Table("cursor_login_attempt_ids").Where("organization_id = ? AND owner_user_id = ?", r.Organization.ID, r.User).Count(&previousQuota).Error)
	require.EqualValues(t, 31, previousQuota)
	var recentLegacy int64
	require.NoError(t, db.Table("cursor_legacy_login_attempt_ids").
		Where("organization_id = ? AND owner_user_id = ? AND reserved_at > clock_timestamp() - interval '5 minutes'", r.Organization.ID, r.User).
		Count(&recentLegacy).Error)
	require.Zero(t, recentLegacy, "the previous API counts both tables")
	_, err := service.Cancel(ctx, uuid.Must(uuid.NewV7()).String())
	require.NoError(t, err, "the current API must count each legacy reservation only once")
	_, err = service.Cancel(ctx, uuid.Must(uuid.NewV7()).String())
	require.Equal(t, codes.ResourceExhausted, grpcerrors.Code(err))
	require.NoError(t, db.Exec(`UPDATE cursor_login_attempt_ids SET expires_at = clock_timestamp() - interval '1 second'
		WHERE organization_id = ? AND owner_user_id = ? AND substring(attempt_id::text, 15, 1) = '4'`, r.Organization.ID, r.User).Error)
	pruned := db.Exec(`DELETE FROM cursor_login_attempt_ids
		WHERE organization_id = ? AND owner_user_id = ? AND expires_at <= clock_timestamp()`, r.Organization.ID, r.User)
	require.NoError(t, pruned.Error)
	require.EqualValues(t, 31, pruned.RowsAffected)
	oldReplay := db.Exec(`INSERT INTO cursor_login_attempt_ids (organization_id, owner_user_id, attempt_id)
		VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, r.Organization.ID, r.User, freshID)
	require.NoError(t, oldReplay.Error)
	require.Zero(t, oldReplay.RowsAffected, "a previous replica cannot replay a pruned legacy ID")
	for _, id := range []uuid.UUID{oldID, freshID, legacyAttemptID} {
		replay, err := service.Start(ctx, r.Encryptor, id.String())
		require.NoError(t, err)
		require.Empty(t, replay.GetStartedAttemptId())
	}

	canceledID := uuid.NewString()
	_, err = service.Cancel(ctx, canceledID)
	require.NoError(t, err)
	replay, err := service.Start(ctx, r.Encryptor, canceledID)
	require.NoError(t, err)
	require.Empty(t, replay.GetStartedAttemptId())

	legacyID := uuid.NewString()
	started, err := service.Start(ctx, r.Encryptor, legacyID)
	require.NoError(t, err)
	require.Equal(t, legacyID, started.GetStartedAttemptId())
	status, err := service.Cancel(ctx, legacyID)
	require.NoError(t, err)
	require.Equal(t, "disconnected", status.GetStatus())
}

func TestCursorCancelOnlyAcknowledgesPermanentlyExpiredIDs(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	service := cursorFixture(t)
	for _, tc := range []struct {
		offset time.Duration
		code   codes.Code
	}{{-10 * time.Minute, codes.OK}, {3 * time.Minute, codes.FailedPrecondition}} {
		id := cursorAttemptIDAt(time.Now().Add(tc.offset))
		_, err := service.Cancel(ctx, id.String())
		require.Equal(t, tc.code, grpcerrors.Code(err))
	}
}

func cursorAttemptIDAt(at time.Time) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	millis := uint64(at.UnixMilli())
	binary.BigEndian.PutUint32(id[:4], uint32(millis>>16))
	binary.BigEndian.PutUint16(id[4:6], uint16(millis))
	return id
}

func TestCursorAttemptIDCannotStartAfterCancellationOrExpiry(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	service := cursorFixture(t)
	t.Cleanup(func() { drainCursorLogins(ctx, t, service) })
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))

	canceledID := uuid.Must(uuid.NewV7()).String()
	status, err := service.Cancel(ctx, canceledID)
	require.NoError(t, err)
	require.Equal(t, "disconnected", status.GetStatus())
	late, err := service.Start(ctx, r.Encryptor, canceledID)
	require.NoError(t, err)
	require.Equal(t, "disconnected", late.GetConnection().GetStatus())
	require.Empty(t, late.GetStartedAttemptId())

	expiredID := uuid.Must(uuid.NewV7())
	_, started, err := models.BeginCursorLoginWithAttemptID(database.DB(ctx), r.Organization.ID, r.User, expiredID,
		time.Now().Add(-2*models.CursorAttemptLifetime))
	require.NoError(t, err)
	require.True(t, started)
	replay, err := service.Start(ctx, r.Encryptor, expiredID.String())
	require.NoError(t, err)
	require.Equal(t, "disconnected", replay.GetConnection().GetStatus())
	require.Empty(t, replay.GetStartedAttemptId())
}

func TestCursorStartReturnsMatchingPendingAttemptAfterIDExpires(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	service := cursorFixture(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	now := time.Now()
	id := cursorAttemptIDAt(now.Add(-10 * time.Minute))
	deadline := now.Add(models.CursorAttemptLifetime).Truncate(time.Microsecond)
	connection := &models.CursorConnection{
		ID: uuid.New(), OrganizationID: r.Organization.ID, OwnerUserID: r.User,
		AttemptID: &id, AttemptExpiresAt: &deadline, LoginURL: "https://cursor.com/login?fixture=1", UpdatedAt: now,
	}
	require.NoError(t, database.DB(ctx).Create(connection).Error)

	response, err := service.Start(ctx, r.Encryptor, id.String())
	require.NoError(t, err)
	require.Equal(t, id.String(), response.GetConnection().GetAttemptId())
	require.Empty(t, response.GetStartedAttemptId())

	_, err = service.Cancel(ctx, id.String())
	require.NoError(t, err)
	_, err = service.Start(ctx, r.Encryptor, id.String())
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
}

func TestCursorCancellationReservationsAreBounded(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	service := cursorFixture(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	db := database.DB(ctx)
	ownerReservations := db.Table("cursor_login_attempt_ids").Where("organization_id = ? AND owner_user_id = ?", r.Organization.ID, r.User)
	issued := time.Now().Add(-10 * time.Minute)
	old := cursorAttemptIDAt(issued)
	require.NoError(t, db.Exec(`INSERT INTO cursor_login_attempt_ids (organization_id, owner_user_id, attempt_id, expires_at)
		VALUES (?, ?, ?, ?)`, r.Organization.ID, r.User, old, issued.Add(5*time.Minute)).Error)

	var first string
	for i := range 32 {
		id := uuid.Must(uuid.NewV7()).String()
		if i%2 == 0 {
			id = uuid.NewString()
		}
		if i == 0 {
			first = id
		}
		_, err := service.Cancel(ctx, id)
		require.NoError(t, err)
	}
	_, err := service.Cancel(ctx, uuid.Must(uuid.NewV7()).String())
	require.Equal(t, codes.ResourceExhausted, grpcerrors.Code(err))
	_, err = service.Cancel(ctx, uuid.NewString())
	require.Equal(t, codes.ResourceExhausted, grpcerrors.Code(err))
	_, err = service.Cancel(ctx, first)
	require.NoError(t, err, "retrying a stored cancellation works at capacity")
	_, err = service.Start(ctx, r.Encryptor, old.String())
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	var count int64
	require.NoError(t, ownerReservations.Count(&count).Error)
	require.EqualValues(t, 32, count)
	require.NoError(t, ownerReservations.Where("attempt_id = ?", old).Count(&count).Error)
	require.Zero(t, count, "expired reservations are removed and cannot be re-created")
}

func TestCursorProviderFailuresAreBoundedAndSanitized(t *testing.T) {
	for _, mode := range []string{"missing", "malformed", "oversized", "bad-url", "failure", "expired", "no-url"} {
		t.Run(mode, func(t *testing.T) {
			r := support.Setup(t)
			ctx := meContext(r)
			service := cursorFixture(t)
			t.Cleanup(func() { drainCursorLogins(ctx, t, service) })
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
			require.NoError(t, os.WriteFile(filepath.Join(service.sdkDirectory, "mode"), []byte(mode), 0600))
			if mode == "missing" {
				service.sdkDirectory = filepath.Join(service.sdkDirectory, "missing")
			}
			started := time.Now()
			_, err := service.Start(ctx, r.Encryptor, "")
			// URL delivery can precede a provider failure; status must settle safely.
			if err != nil {
				require.NotContains(t, err.Error(), cursorFixtureCredential)
			}
			drainCursorLoginsAfterCompletion(t)
			require.Less(t, time.Since(started), 15*time.Second)
			status, err := service.Describe(ctx)
			require.NoError(t, err)
			require.Equal(t, "disconnected", status.Status)
			require.Empty(t, status.LoginUrl)
		})
	}
}

func TestCursorOperationsRequireAHumanMember(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	service := cursorFixture(t)
	apiKey, err := models.CreateAPIKey(database.DB(t.Context()), r.Organization.ID, "bot", nil, r.User, nil, nil)
	require.NoError(t, err)
	managed, err := models.CreateFactoryConfigurationServiceActor(database.DB(t.Context()), r.Organization.ID, uuid.New())
	require.NoError(t, err)
	for _, identity := range []string{"support", "scoped", "malformed scope", "API key", "managed service", "missing", "wrong organization", "removed", "blocked", "deleted account"} {
		t.Run(identity, func(t *testing.T) {
			md := metadata.Pairs("x-organization-id", r.Organization.ID.String(), "x-user-id", r.User.String())
			switch identity {
			case "support":
				md.Set(authentication.SupportSessionMetadataKey, "true")
			case "scoped":
				md.Set(authentication.TokenScopesMetadataKey, `["read"]`)
			case "malformed scope":
				md.Set(authentication.TokenScopesMetadataKey, "invalid")
			case "API key":
				md.Set("x-user-id", apiKey.ID.String())
			case "managed service":
				md.Set("x-user-id", managed.ID.String())
			case "missing":
				md.Delete("x-user-id")
			case "wrong organization":
				md.Set("x-organization-id", uuid.NewString())
			case "removed":
				require.NoError(t, r.UserModel.SoftDelete(database.DB(t.Context()), time.Now(), ""))
				defer func() { require.NoError(t, r.UserModel.RestoreInTransaction(database.DB(t.Context()))) }()
			case "blocked":
				require.NoError(t, r.Account.Block(database.DB(t.Context()), time.Now()))
				defer func() { require.NoError(t, r.Account.Unblock(database.DB(t.Context()))) }()
			case "deleted account":
				require.NoError(t, database.DB(t.Context()).Delete(r.Account).Error)
				defer func() {
					require.NoError(t, database.DB(t.Context()).Unscoped().Model(r.Account).Update("deleted_at", nil).Error)
				}()
			}
			ctx := metadata.NewIncomingContext(t.Context(), md)
			_, usageErr := NewCursorUsage(r.Encryptor).Describe(ctx)
			require.Error(t, usageErr)
			_, startErr := service.Start(ctx, r.Encryptor, "")
			require.Error(t, startErr)
			for _, operation := range []func(context.Context) (*pb.CursorConnection, error){service.Describe, service.Disconnect, func(ctx context.Context) (*pb.CursorConnection, error) { return service.Cancel(ctx, "") }} {
				_, err := operation(ctx)
				require.Error(t, err)
			}
		})
	}
}

func TestCursorConnectionsAreIsolatedByOrganizationAndMember(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	service := cursorFixture(t)
	secondOrganization, err := models.CreateOrganizationInTransaction(db, support.RandomName("other"), "Other")
	require.NoError(t, err)
	secondAccount, err := models.CreateAccountInTransaction(db, "Other", "other-cursor@example.com")
	require.NoError(t, err)
	var members []*models.User
	var contexts []context.Context
	for _, organization := range []*models.Organization{r.Organization, secondOrganization} {
		require.NoError(t, models.EnableExperimentalFeature(organization.ID, features.FeatureCursor))
		for _, account := range []*models.Account{r.Account, secondAccount} {
			member := r.UserModel
			if organization.ID != r.Organization.ID || account.ID != r.Account.ID {
				member, err = models.CreateUserInTransaction(db, organization.ID, account.ID, account.Email, account.Name)
				require.NoError(t, err)
			}
			members = append(members, member)
			contexts = append(contexts, metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-organization-id", organization.ID.String(), "x-user-id", member.ID.String())))
			connection, _, err := models.BeginCursorLogin(db, organization.ID, member.ID, time.Now())
			require.NoError(t, err)
			require.NoError(t, connection.RecordLoginURL(db, "https://cursor.com/login?member="+member.ID.String(), time.Now()))
		}
	}
	for i, ctx := range contexts {
		status, err := service.Describe(ctx)
		require.NoError(t, err)
		require.Equal(t, "https://cursor.com/login?member="+members[i].ID.String(), status.LoginUrl)
	}
	_, err = service.Cancel(contexts[0], "")
	require.NoError(t, err)
	_, err = service.Disconnect(contexts[2])
	require.NoError(t, err)
	for i, expected := range []string{"disconnected", "pending", "disconnected", "pending"} {
		status, err := service.Describe(contexts[i])
		require.NoError(t, err)
		require.Equal(t, expected, status.Status)
	}
}
