package me

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

// Keep dashboard traffic separate from the slots used by model refreshes.
var cursorUsageSlots = make(chan struct{}, 8)

type CursorUsage struct {
	encryptor crypto.Encryptor
	readPlan  func(context.Context, string, string) (*cursor.PlanUsage, error)
}

func NewCursorUsage(encryptor crypto.Encryptor) *CursorUsage {
	provider := &cursor.Provider{Transport: http.DefaultTransport}
	return &CursorUsage{encryptor: encryptor, readPlan: provider.PlanUsage}
}

func (s *CursorUsage) Describe(ctx context.Context) (*pb.DescribeCursorUsageResponse, error) {
	orgID, memberID, err := cursorIdentity(ctx)
	if err != nil {
		return nil, err
	}
	response := &pb.DescribeCursorUsageResponse{}
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := models.CheckCursorMemberForRead(tx, orgID, memberID); err != nil {
			return err
		}
		if _, err := models.FindOrganizationByIDInTransaction(tx, orgID.String()); err != nil {
			return err
		}
		var err error
		response.LastFailureReason, err = models.LatestCursorFailureReason(tx, orgID, memberID, time.Now().UTC().AddDate(0, 0, -30))
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, cursorConnectionError(err)
	}
	if plan := s.currentPlan(ctx, orgID, memberID); plan != nil {
		response.PlanUsedPercent = plan.PercentUsed
		response.GrokModelsUsedPercent = plan.GrokModelsUsedPercent
		response.OtherModelsUsedPercent = plan.OtherModelsUsedPercent
		response.PlanPeriodEnd = timestamppb.New(plan.PeriodEnd)
	}
	return response, nil
}

// A missing reading must not hide recovery guidance, invalidate the
// connection, or imply an unused allowance.
func (s *CursorUsage) currentPlan(ctx context.Context, orgID, memberID uuid.UUID) *cursor.PlanUsage {
	if s.encryptor == nil {
		return nil
	}
	select {
	case cursorUsageSlots <- struct{}{}:
		defer func() { <-cursorUsageSlots }()
	default:
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db := database.DB(ctx)
	connection, err := models.CursorPlanConnection(db, orgID, memberID)
	if err != nil {
		return nil
	}
	ctx, cancelCredential := context.WithDeadline(ctx, *connection.CredentialExpiresAt)
	defer cancelCredential()
	key, err := encryption.ForDB(db, s.encryptor).Decrypt(ctx, connection.CredentialCiphertext, []byte(connection.ID.String()))
	if err != nil {
		return nil
	}
	defer clear(key)
	// Reconnecting can change the Cursor account while preserving the row ID.
	version := fmt.Sprintf("%s:%x", connection.ID, sha256.Sum256(connection.CredentialCiphertext))
	observedAt := time.Now()
	plan, err := s.readPlan(ctx, version, string(key))
	if err != nil || plan == nil {
		return nil
	}
	stored, err := connection.StorePlanUsage(db, *plan, observedAt)
	if err != nil {
		log.WithError(err).Warn("Could not save the Cursor plan usage snapshot")
	}
	if !stored {
		// A newer request or a different account may have replaced this reading.
		return nil
	}
	return plan
}
