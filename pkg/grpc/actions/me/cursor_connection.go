package me

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
)

const cursorSDKDirectory = "/opt/cursor-sdk/node_modules/@cursor/sdk"

//go:embed cursor_login.cjs
var cursorLoginScript string

type CursorLogins struct {
	cancellations sync.Map
}

func CursorLoginAvailable() bool {
	_, err := os.Stat(cursorSDKDirectory + "/package.json")
	return err == nil
}

func DescribeCursorConnection(ctx context.Context) (*pb.CursorConnection, error) {
	member, enabled, err := cursorMemberAccess(ctx)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return cursorStatus(nil, false), nil
	}
	c, err := models.FindCursorConnection(database.DB(ctx), member.ID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not read the Cursor connection.")
	}
	return cursorStatus(c, true), nil
}

func (l *CursorLogins) Start(ctx context.Context, encryptor crypto.Encryptor) (*pb.CursorConnection, error) {
	member, enabled, err := cursorMemberAccess(ctx)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, grpcerrors.PermissionDenied(nil, "Cursor Agent is disabled for this organization.")
	}
	if !CursorLoginAvailable() || encryptor == nil {
		return nil, grpcerrors.FailedPrecondition(nil, "Cursor sign-in requires the local Docker SDK.")
	}
	connection, started, err := models.BeginCursorLogin(database.DB(ctx), member.OrganizationID, member.ID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not start Cursor sign-in.")
	}
	if !started {
		return cursorStatus(connection, true), nil
	}
	// Sign-in continues while the member visits the provider in another tab.
	loginCtx, cancel := context.WithDeadline(context.Background(), connection.ExpiresAt)
	l.cancellations.Store(connection.AttemptID, cancel)
	ready := make(chan *pb.CursorConnection, 1)
	go func() {
		defer l.cancellations.Delete(connection.AttemptID)
		defer cancel()
		defer close(ready)
		if err := runCursorLogin(loginCtx, connection, encryptor, ready); err != nil {
			if cleanupErr := connection.EndLogin(database.DB(context.Background())); cleanupErr != nil {
				log.WithError(cleanupErr).Error("Could not clear the pending Cursor connection")
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-ready:
		if result == nil {
			return nil, grpcerrors.FailedPrecondition(nil, "Could not start Cursor sign-in. Try connecting again.")
		}
		return result, nil
	}
}

func (l *CursorLogins) Disconnect(ctx context.Context) (*pb.CursorConnection, error) {
	member, enabled, err := cursorMemberAccess(ctx)
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	c, err := models.FindCursorConnection(db, member.ID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not read the Cursor connection.")
	}
	if err := models.DisconnectCursor(db, member.ID); err != nil {
		return nil, grpcerrors.Internal(err, "Could not disconnect Cursor.")
	}
	if c != nil {
		if cancel, ok := l.cancellations.Load(c.AttemptID); ok {
			cancel.(context.CancelFunc)()
		}
	}
	return cursorStatus(nil, enabled), nil
}

func cursorMemberAccess(ctx context.Context) (*models.User, bool, error) {
	if _, scoped := authentication.GetScopedTokenScopesFromMetadata(ctx); scoped || authentication.IsSupportSessionFromMetadata(ctx) {
		return nil, false, grpcerrors.PermissionDenied(nil, "Sign in as yourself to access your Cursor connection.")
	}
	orgID, err := currentOrganizationID(ctx)
	if err != nil {
		return nil, false, err
	}
	id, err := currentUserID(ctx)
	if err != nil {
		return nil, false, err
	}
	member, err := loadUser(ctx, orgID.String(), id.String())
	if err != nil {
		return nil, false, err
	}
	if !member.IsHuman() {
		return nil, false, grpcerrors.PermissionDenied(nil, "Only workspace members can connect a Cursor account.")
	}
	err = models.RequireCursorAgentFeature(database.DB(ctx), member.OrganizationID)
	if errors.Is(err, models.ErrCursorFeatureDisabled) {
		return member, false, nil
	}
	if err != nil {
		return nil, false, grpcerrors.Internal(err, "Could not check the Cursor Agent setting.")
	}
	return member, true, nil
}

func cursorStatus(c *models.CursorConnection, enabled bool) *pb.CursorConnection {
	status := &pb.CursorConnection{Status: c.Status(), Available: enabled && CursorLoginAvailable()}
	if status.Status == "pending" {
		status.LoginUrl = c.LoginURL
	}
	return status
}

func runCursorLogin(ctx context.Context, c *models.CursorConnection, encryptor crypto.Encryptor, ready chan<- *pb.CursorConnection) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", cursorLoginScript, cursorSDKDirectory) // #nosec G204 -- both the embedded script and SDK path are fixed at build time.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	decoder := json.NewDecoder(io.LimitReader(stdout, 64<<10))
	var prompt struct{ LoginURL string }
	if err := decoder.Decode(&prompt); err != nil {
		return err
	}
	uri, err := url.Parse(prompt.LoginURL)
	if err != nil || uri.Scheme != "https" || uri.Host == "" || uri.User != nil {
		return errors.New("Cursor did not return a secure sign-in URL")
	}
	db := database.DB(ctx)
	if err := c.SetLoginURL(db, prompt.LoginURL); err != nil {
		return err
	}
	c.LoginURL = prompt.LoginURL
	ready <- cursorStatus(c, true)
	var result struct {
		APIKey            string
		APIKeyExpiresAtMs int64
	}
	if err := decoder.Decode(&result); err != nil {
		return err
	}
	return c.Complete(db, encryption.ForDB(db, encryptor), result.APIKey, time.UnixMilli(result.APIKeyExpiresAtMs))
}
