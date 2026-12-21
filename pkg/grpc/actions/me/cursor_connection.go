package me

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
	"golang.org/x/sync/singleflight"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const cursorSDKDirectory = "/opt/cursor-sdk/node_modules/@cursor/sdk"
const cursorInitialURLWait = 10 * time.Second

// All service instances in this API process share the subprocess limit.
var cursorLoginSlots = make(chan struct{}, 8)
var cursorURLPolls singleflight.Group

type CursorLogins struct {
	sdkDirectory  string
	catalogClient *http.Client
}

func NewCursorLogins() *CursorLogins { return &CursorLogins{sdkDirectory: cursorSDKDirectory} }

func (l *CursorLogins) available() bool {
	_, err := exec.LookPath("node")
	if err != nil {
		return false
	}
	_, err = os.Stat(l.sdkDirectory + "/package.json")
	return err == nil
}

func (l *CursorLogins) Describe(ctx context.Context) (*pb.CursorConnection, error) {
	organizationID, userID, err := cursorIdentity(ctx)
	if err != nil {
		return nil, err
	}
	var connection *models.CursorConnection
	var enabled bool
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := models.CheckCursorMemberForRead(tx, organizationID, userID); err != nil {
			return err
		}
		var err error
		enabled, err = models.CursorSubscriptionAvailable(tx, organizationID)
		if err != nil {
			return err
		}
		connection, err = models.FindCursorConnection(tx, organizationID, userID)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, cursorConnectionError(err)
	}
	return l.status(connection, enabled), nil
}

func (l *CursorLogins) Cancel(ctx context.Context, attemptID string) (*pb.CursorConnection, error) {
	if attemptID == "" {
		return l.cleanConnection(ctx, nil, (*models.CursorConnection).CancelLogin)
	}
	id, err := uuid.Parse(attemptID)
	if err != nil || id.Variant() != uuid.RFC4122 || (id.Version() != 4 && id.Version() != 7) {
		return nil, grpcerrors.InvalidArgument(nil, "The sign-in attempt ID is invalid.")
	}
	return l.cleanConnection(ctx, &id, (*models.CursorConnection).CancelLogin)
}

func (l *CursorLogins) Disconnect(ctx context.Context) (*pb.CursorConnection, error) {
	return l.cleanConnection(ctx, nil, (*models.CursorConnection).Disconnect)
}

func (l *CursorLogins) cleanConnection(ctx context.Context, attemptID *uuid.UUID, clean func(*models.CursorConnection, *gorm.DB, time.Time) error) (*pb.CursorConnection, error) {
	organizationID, userID, err := cursorIdentity(ctx)
	if err != nil {
		return nil, err
	}
	var connection *models.CursorConnection
	var enabled bool
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := models.ActiveCursorMember(tx, organizationID, userID); err != nil {
			return err
		}
		var err error
		enabled, err = models.CursorSubscriptionAvailable(tx, organizationID)
		if err != nil {
			return err
		}
		connection, err = models.FindCursorConnection(tx.Clauses(clause.Locking{Strength: "UPDATE"}), organizationID, userID)
		if err != nil {
			return err
		}
		if attemptID != nil && (connection == nil || connection.AttemptID == nil || *connection.AttemptID != *attemptID) {
			// Older APIs issued UUIDv4 IDs. A client cannot start a new attempt with one.
			if attemptID.Version() == 4 {
				return nil
			}
			_, err := models.ReserveCursorLoginAttemptID(tx, organizationID, userID, *attemptID)
			if err != nil && !errors.Is(err, models.ErrCursorAttemptIDExpired) {
				return err
			}
			return nil
		}
		if connection == nil {
			return nil
		}
		if err := clean(connection, tx, time.Now()); err != nil {
			return err
		}
		connection, err = models.FindCursorConnection(tx, organizationID, userID)
		return err
	})
	if err != nil {
		return nil, cursorConnectionError(err)
	}
	return l.status(connection, enabled), nil
}

func (l *CursorLogins) Start(ctx context.Context, encryptor crypto.Encryptor, requestedID string) (*pb.StartCursorConnectionResponse, error) {
	organizationID, userID, err := cursorIdentity(ctx)
	if err != nil {
		return nil, err
	}
	attemptID := uuid.Nil
	if requestedID != "" {
		attemptID, err = uuid.Parse(requestedID)
		if err != nil || attemptID.Variant() != uuid.RFC4122 || attemptID.Version() != 7 {
			return nil, grpcerrors.InvalidArgument(nil, "The sign-in attempt ID is invalid.")
		}
	}
	connection, started, err := models.BeginCursorLoginWithAttemptID(database.DB(ctx), organizationID, userID, attemptID, time.Now())
	if err != nil {
		return nil, cursorConnectionError(err)
	}
	if !started && !connection.Pending(time.Now()) {
		return &pb.StartCursorConnectionResponse{Connection: l.status(connection, true)}, nil
	}
	if started {
		if !l.available() || encryptor == nil {
			l.endLogin(connection)
			return nil, grpcerrors.FailedPrecondition(nil, "Grok Build sign-in is unavailable on this API.")
		}
		select {
		case cursorLoginSlots <- struct{}{}:
		default:
			l.endLogin(connection)
			return nil, grpcerrors.ResourceExhausted(nil, "Grok Build sign-in is busy. Try again later.")
		}
		go func() {
			ciphertext := l.finishLogin(connection, encryptor)
			if len(ciphertext) > 0 {
				NewCursorCatalogs(l.catalogClient, encryptor).refreshAfterLogin(organizationID, userID, ciphertext)
			}
		}()
	}
	status, err := l.waitForURL(ctx, connection)
	if err != nil {
		return nil, err
	}
	matched := status.GetAttemptId() == connection.AttemptID.String() && status.GetAttemptExpiresAt().AsTime().Equal(*connection.AttemptExpiresAt)
	if status.GetStatus() == "pending" && !matched {
		return nil, cursorLoginFailure()
	}
	response := &pb.StartCursorConnectionResponse{Connection: status}
	if started && matched {
		response.StartedAttemptId = status.GetAttemptId()
	}
	return response, nil
}

func (l *CursorLogins) finishLogin(connection *models.CursorConnection, encryptor crypto.Encryptor) []byte {
	defer func() { <-cursorLoginSlots }()
	defer l.endLogin(connection)
	// SDK errors and output can contain credentials. Do not log them.
	ciphertext, _ := l.runLogin(connection, encryptor)
	return ciphertext
}

func (l *CursorLogins) waitForURL(ctx context.Context, attempt *models.CursorConnection) (*pb.CursorConnection, error) {
	ctx, cancel := context.WithTimeout(ctx, cursorInitialURLWait)
	defer cancel()
	pollKey := attempt.ID.String() + ":" + attempt.AttemptID.String() + ":" + attempt.AttemptExpiresAt.UTC().Format(time.RFC3339Nano)
	poll := cursorURLPolls.DoChan(pollKey, func() (any, error) {
		return nil, l.pollForURL(ctx, attempt)
	})
	select {
	case <-ctx.Done():
		return nil, cursorLoginFailure()
	case result := <-poll:
		if result.Err != nil {
			return nil, result.Err
		}
		return l.Describe(ctx)
	}
}

func (l *CursorLogins) pollForURL(ctx context.Context, attempt *models.CursorConnection) error {
	// A request can leave early while other requests still need the URL.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cursorInitialURLWait)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		connection, err := models.FindCursorConnection(database.DB(ctx), attempt.OrganizationID, attempt.OwnerUserID)
		if err != nil {
			return cursorConnectionError(err)
		}
		now := time.Now()
		pending := connection.Pending(now)
		if connection.Status(now) == "ready" {
			return nil
		}
		if !pending || *connection.AttemptID != *attempt.AttemptID || !connection.AttemptExpiresAt.Equal(*attempt.AttemptExpiresAt) {
			return cursorLoginFailure()
		}
		if connection.LoginURL != "" {
			return nil
		}
		select {
		case <-ctx.Done():
			l.endLogin(attempt)
			return cursorLoginFailure()
		case <-ticker.C:
		}
	}
}

func (l *CursorLogins) endLogin(connection *models.CursorConnection) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The conditional update cannot erase a completed or newer connection.
	_ = connection.EndLogin(database.DB(ctx), time.Now())
}

func (l *CursorLogins) status(c *models.CursorConnection, enabled bool) *pb.CursorConnection {
	now := time.Now()
	result := &pb.CursorConnection{Status: c.Status(now), Available: enabled && l.available()}
	if c == nil {
		return result
	}
	if c.Pending(now) {
		result.LoginUrl = c.LoginURL
		result.AttemptExpiresAt = timestamppb.New(*c.AttemptExpiresAt)
		result.AttemptId = c.AttemptID.String()
	}
	if c.CredentialExpiresAt != nil {
		result.CredentialExpiresAt = timestamppb.New(*c.CredentialExpiresAt)
	}
	if len(c.CredentialCiphertext) != 0 {
		// Hash the encrypted value, not the provider credential.
		revision := sha256.Sum256(c.CredentialCiphertext)
		result.CredentialRevision = hex.EncodeToString(revision[:])
	}
	if usage := c.CurrentPlanUsage(now); enabled && usage != nil {
		result.Usage = &pb.DescribeCursorUsageResponse{
			PlanUsedPercent:        usage.PlanUsedPercent,
			GrokModelsUsedPercent:  usage.GrokModelsUsedPercent,
			OtherModelsUsedPercent: usage.OtherModelsUsedPercent,
			PlanPeriodEnd:          timestamppb.New(*usage.PlanPeriodEnd),
		}
	}
	return result
}

func cursorIdentity(ctx context.Context) (uuid.UUID, uuid.UUID, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get(authentication.TokenScopesMetadataKey)) > 0 || authentication.IsSupportSessionFromMetadata(ctx) {
		return uuid.Nil, uuid.Nil, grpcerrors.PermissionDenied(nil, "Sign in as yourself to access your Grok Build connection.")
	}
	organizationID, err := currentOrganizationID(ctx)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	userID, err := currentUserID(ctx)
	return organizationID, userID, err
}

func cursorConnectionError(err error) error {
	if errors.Is(err, models.ErrCursorAttemptIDExpired) {
		return grpcerrors.FailedPreconditionWithReason("The sign-in request expired. Check your device time and start again.", "CURSOR_ATTEMPT_ID_EXPIRED")
	}
	if errors.Is(err, models.ErrCursorAttemptIDFuture) {
		return grpcerrors.FailedPreconditionWithReason("Your device time is ahead of the server. Correct your device time and try again.", "CURSOR_ATTEMPT_ID_FUTURE")
	}
	if errors.Is(err, models.ErrCursorAttemptIDLimit) {
		return grpcerrors.ResourceExhaustedWithReason("Too many recent Grok Build sign-in requests. Try again later.", "CURSOR_ATTEMPT_ID_LIMIT")
	}
	if errors.Is(err, models.ErrCursorFeatureDisabled) || errors.Is(err, models.ErrCursorMemberIneligible) || errors.Is(err, gorm.ErrRecordNotFound) {
		return grpcerrors.PermissionDenied(nil, "Grok Build requires an active member and organization access.")
	}
	return grpcerrors.Internal(errors.New("Cursor connection storage failed"), "Could not access the Grok Build connection.")
}

func cursorLoginFailure() error {
	return grpcerrors.FailedPrecondition(nil, "Could not complete Grok Build sign-in. Try again.")
}
