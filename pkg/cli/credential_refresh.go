package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/zalando/go-keyring"
)

func credentialRecord(installation string, grant cliauth.TokenGrant, started time.Time) (deviceCredentialRecord, error) {
	if !cliauth.ValidSecret(grant.AccessToken, cliauth.CredentialPrefix) || !cliauth.ValidSecret(grant.RefreshToken, cliauth.RefreshPrefix) ||
		grant.ExpiresIn < 1 || grant.ExpiresIn > 86400 || grant.RefreshExpiresIn < grant.ExpiresIn || grant.RefreshExpiresIn > 366*86400 {
		return deviceCredentialRecord{}, errors.New("SuperPlane returned an invalid renewable CLI session")
	}
	return deviceCredentialRecord{
		Installation: installation, AccessToken: grant.AccessToken, RefreshToken: grant.RefreshToken,
		AccessExpiresAt:  started.Add(time.Duration(grant.ExpiresIn) * time.Second),
		RefreshExpiresAt: started.Add(time.Duration(grant.RefreshExpiresIn) * time.Second),
	}, nil
}

func (c ConfigContext) saveCredentialRecord(record deviceCredentialRecord) error {
	serialized, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if c.CredentialInFile {
		return saveCredentialFile(c.CredentialID, string(serialized), true)
	}
	return keyring.Set(credentialStoreService, c.CredentialID, string(serialized))
}

func (r deviceCredentialRecord) needsRefresh(now time.Time) bool {
	return r.RefreshToken != "" && (r.Pending != nil || !r.AccessExpiresAt.After(now.Add(5*time.Minute)))
}

func (c ConfigContext) resolveCredential(ctx context.Context) (string, error) {
	record, err := c.loadCredentialRecord()
	if err != nil || !record.needsRefresh(time.Now()) {
		return record.AccessToken, err
	}
	lock, err := c.lockCredential(ctx)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	record, err = c.loadCredentialRecord()
	if err != nil || !record.needsRefresh(time.Now()) {
		return record.AccessToken, err
	}
	return c.refreshCredential(ctx, record)
}

func (c ConfigContext) refreshCredential(ctx context.Context, record deviceCredentialRecord) (string, error) {
	client, err := newCLIAuthClient(record.Installation)
	if err != nil {
		return "", err
	}
	exchange := record.Pending
	if exchange == nil {
		if !time.Now().Before(record.RefreshExpiresAt) {
			return "", &cliAuthError{status: http.StatusUnauthorized, code: cliauth.Expired}
		}
		exchange, err = c.savePendingRefresh(record, record.RefreshToken)
		if err != nil {
			return "", err
		}
	}

	var grant cliauth.TokenGrant
	started := time.Now()
	err = client.request(ctx, http.MethodPost, cliauth.RefreshPath, "", exchange, &grant)
	var rejection *cliAuthError
	if record.Pending != nil && errors.As(err, &rejection) && rejection.code == cliauth.InvalidGrant {
		// The server may have committed the rotation even if the replay window closed.
		exchange, err = c.savePendingRefresh(record, record.Pending.NextRefreshToken)
		if err != nil {
			return "", err
		}
		started = time.Now()
		err = client.request(ctx, http.MethodPost, cliauth.RefreshPath, "", exchange, &grant)
	}
	if err != nil {
		return "", err
	}
	if grant.AccessToken != exchange.NextAccessToken || grant.RefreshToken != exchange.NextRefreshToken {
		return "", errors.New("SuperPlane returned a different CLI credential pair")
	}
	next, err := credentialRecord(record.Installation, grant, started)
	if err != nil {
		return "", err
	}
	if err := c.saveCredentialRecord(next); err != nil {
		return "", fmt.Errorf("could not save renewed CLI credentials: %w", err)
	}
	return next.AccessToken, nil
}

func (c ConfigContext) savePendingRefresh(record deviceCredentialRecord, refreshToken string) (*cliauth.RefreshExchange, error) {
	record.Pending = &cliauth.RefreshExchange{
		RefreshToken:     refreshToken,
		NextAccessToken:  cliauth.NewSecret(cliauth.CredentialPrefix),
		NextRefreshToken: cliauth.NewSecret(cliauth.RefreshPrefix),
	}
	if err := c.saveCredentialRecord(record); err != nil {
		return nil, fmt.Errorf("could not save the pending CLI renewal: %w", err)
	}
	return record.Pending, nil
}

func (c ConfigContext) lockCredential(ctx context.Context) (*flock.Flock, error) {
	path, err := credentialFile(c.CredentialID)
	if err != nil {
		return nil, err
	}
	// The config directory exists for both keychain and file credentials.
	lock := flock.New(filepath.Join(filepath.Dir(filepath.Dir(path)), ".credential-"+c.CredentialID+".lock"))
	wait, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	locked, err := lock.TryLockContext(wait, 50*time.Millisecond)
	if err != nil || !locked {
		_ = lock.Close()
		return nil, errors.New("cannot lock the CLI credential")
	}
	return lock, nil
}
