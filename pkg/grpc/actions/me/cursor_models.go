package me

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

// All service instances in this process share the provider concurrency limit.
var cursorCatalogSlots = make(chan struct{}, 8)

type CursorCatalogs struct {
	client    *http.Client
	encryptor crypto.Encryptor
}

func NewCursorCatalogs(client *http.Client, encryptor crypto.Encryptor) *CursorCatalogs {
	return &CursorCatalogs{client: client, encryptor: encryptor}
}

func (s *CursorCatalogs) Refresh(ctx context.Context) (*pb.RefreshCursorModelsResponse, error) {
	orgID, ownerID, err := cursorIdentity(ctx)
	if err != nil {
		return nil, err
	}
	return s.refresh(ctx, func(db *gorm.DB) (*models.CursorConnection, bool, error) {
		return models.ClaimCursorCatalogRefresh(db, orgID, ownerID)
	})
}

func (s *CursorCatalogs) refreshAfterLogin(orgID, ownerID uuid.UUID, credential []byte) {
	// Sign-in is already complete. The picker can retry if this attempt fails.
	_, _ = s.refresh(context.Background(), func(db *gorm.DB) (*models.CursorConnection, bool, error) {
		return models.ClaimInitialCursorCatalogRefresh(db, orgID, ownerID, credential)
	})
}

func (s *CursorCatalogs) refresh(ctx context.Context, claim func(*gorm.DB) (*models.CursorConnection, bool, error)) (*pb.RefreshCursorModelsResponse, error) {
	if s.encryptor == nil {
		return nil, grpcerrors.FailedPrecondition(nil, "Grok Build model refresh is unavailable on this API.")
	}
	select {
	case cursorCatalogSlots <- struct{}{}:
		defer func() { <-cursorCatalogSlots }()
	default:
		return nil, grpcerrors.ResourceExhausted(nil, "Grok Build model refresh is busy. Try again later.")
	}
	// Start the local deadline before the 15-second database lease. This keeps
	// provider work inside the lease even if the API and database clocks differ.
	refreshCtx, cancelRefresh := context.WithTimeout(ctx, 12*time.Second)
	defer cancelRefresh()
	c, claimed, err := claim(database.DB(refreshCtx))
	if errors.Is(err, models.ErrCursorConnectionRequired) {
		return nil, grpcerrors.FailedPrecondition(nil, err.Error())
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, cursorConnectionError(err)
	}
	response := &pb.RefreshCursorModelsResponse{Status: models.CursorCatalogRefreshing}
	if c.CatalogObservedAt != nil {
		response.ObservedAt = timestamppb.New(*c.CatalogObservedAt)
	}
	if !claimed {
		if c.CatalogRetryAt != nil {
			response.Status = models.CursorCatalogRetryLater
			response.RetryAt = timestamppb.New(*c.CatalogRetryAt)
		}
		return response, nil
	}

	listed, refreshErr := s.readProvider(refreshCtx, c)
	// Finalize even when the caller disconnects, so cancellations cannot bypass cooldown.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	err = c.FinishCatalogRefresh(database.DB(finishCtx), listed, refreshErr)
	if errors.Is(err, models.ErrCursorRefreshSuperseded) {
		return nil, grpcerrors.FailedPrecondition(nil, "The Grok Build connection changed. Refresh again.")
	}
	if err != nil {
		return nil, cursorConnectionError(err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if refreshErr != nil {
		return nil, grpcerrors.UnavailableWithReason("Could not refresh Grok Build models. Try again later.", "CURSOR_CATALOG_UNAVAILABLE")
	}
	response.Status = "refreshed"
	if c.CatalogObservedAt != nil {
		response.ObservedAt = timestamppb.New(*c.CatalogObservedAt)
	}
	return response, nil
}

func (s *CursorCatalogs) readProvider(ctx context.Context, c *models.CursorConnection) ([]cursor.Model, error) {
	ctx, cancel := context.WithDeadline(ctx, *c.CredentialExpiresAt)
	defer cancel()
	credential, err := encryption.ForDB(database.DB(ctx), s.encryptor).Decrypt(ctx, c.CredentialCiphertext, []byte(c.ID.String()))
	if err != nil {
		return nil, cursor.ErrCatalogUnavailable
	}
	return cursor.ListModels(ctx, s.client, string(credential))
}
