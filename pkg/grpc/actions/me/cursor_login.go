package me

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

//go:embed cursor_login.cjs
var cursorLoginScript string

func (l *CursorLogins) runLogin(c *models.CursorConnection, encryptor crypto.Encryptor) error {
	ctx, cancel := context.WithDeadline(context.Background(), *c.AttemptExpiresAt)
	defer cancel()
	privateDirectory, err := os.MkdirTemp("", "superplane-cursor-login-")
	if err != nil {
		return cursorLoginFailure()
	}
	defer os.RemoveAll(privateDirectory)
	reader, writer, err := os.Pipe()
	if err != nil {
		return cursorLoginFailure()
	}
	defer reader.Close()
	defer writer.Close()
	cmd := exec.CommandContext(ctx, "node", "-e", cursorLoginScript, l.sdkDirectory) // #nosec G204 -- the embedded bridge and SDK directory are fixed by the API image.
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + privateDirectory, "XDG_CONFIG_HOME=" + privateDirectory}
	cmd.Dir = privateDirectory
	cmd.ExtraFiles = []*os.File{writer}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return cursorLoginFailure()
	}
	_ = writer.Close()
	defer func() { cancel(); _ = cmd.Wait() }()
	urlReady := make(chan struct{})
	go watchCursorLogin(ctx, cancel, c, urlReady)
	decoder := json.NewDecoder(io.LimitReader(reader, 64<<10))
	decoder.DisallowUnknownFields()
	var prompt struct {
		LoginURL string `json:"loginUrl"`
	}
	if err := decoder.Decode(&prompt); err != nil {
		return cursorLoginFailure()
	}
	if err := c.RecordLoginURL(database.DB(ctx), prompt.LoginURL, time.Now()); err != nil {
		return cursorLoginFailure()
	}
	close(urlReady)
	var result struct {
		APIKey            string `json:"apiKey"`
		APIKeyExpiresAtMs int64  `json:"apiKeyExpiresAtMs"`
	}
	if err := decoder.Decode(&result); err != nil {
		return cursorLoginFailure()
	}
	expiresAt := time.UnixMilli(result.APIKeyExpiresAtMs)
	if !validCursorCredential(result.APIKey, expiresAt) {
		return cursorLoginFailure()
	}
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		ciphertext, err := encryption.ForDB(tx, encryptor).Encrypt(ctx, []byte(result.APIKey), []byte(c.ID.String()))
		if err != nil {
			return err
		}
		return c.CompleteLogin(tx, ciphertext, expiresAt, time.Now())
	})
	if err != nil {
		return cursorLoginFailure()
	}
	return nil
}

func watchCursorLogin(ctx context.Context, cancel context.CancelFunc, c *models.CursorConnection, urlReady <-chan struct{}) {
	initialURL := time.NewTimer(cursorInitialURLWait)
	defer initialURL.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-initialURL.C:
			cancel()
			return
		case <-urlReady:
			initialURL.Stop()
			urlReady = nil
		case <-ticker.C:
			checkCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			err := c.CheckLogin(database.DB(checkCtx), time.Now())
			stop()
			if err != nil {
				cancel()
				return
			}
		}
	}
}

func validCursorCredential(key string, expiresAt time.Time) bool {
	if len(key) == 0 || len(key) > 8192 || strings.TrimSpace(key) != key || !expiresAt.After(time.Now()) || expiresAt.Year() > 9999 {
		return false
	}
	return !strings.ContainsFunc(key, func(r rune) bool { return r <= 32 || r > 126 })
}
