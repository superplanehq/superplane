package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
	"github.com/spf13/viper"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/zalando/go-keyring"
)

const (
	credentialStoreService = "SuperPlane CLI"
	deviceCredential       = "device"
	apiTokenCredential     = "api-token"
)

func (c ConfigContext) credentialType() string {
	if c.CredentialKind != "" {
		return c.CredentialKind
	}
	if cliauth.IsCredential(c.APIToken) {
		return deviceCredential
	}
	return apiTokenCredential
}

func (c ConfigContext) loadCredential() (string, error) {
	record, err := c.loadCredentialRecord()
	return record.AccessToken, err
}

type deviceCredentialRecord struct {
	Installation     string                   `json:"installation"`
	AccessToken      string                   `json:"access_token"`
	RefreshToken     string                   `json:"refresh_token"`
	AccessExpiresAt  time.Time                `json:"access_expires_at"`
	RefreshExpiresAt time.Time                `json:"refresh_expires_at"`
	Pending          *cliauth.RefreshExchange `json:"pending,omitempty"`
}

func (c ConfigContext) loadCredentialRecord() (deviceCredentialRecord, error) {
	stored, err := c.readCredential()
	if err != nil {
		return deviceCredentialRecord{}, fmt.Errorf("could not read the local CLI credential: %w", err)
	}
	if c.credentialType() != deviceCredential || !strings.HasPrefix(stored, "{") {
		return deviceCredentialRecord{AccessToken: stored}, nil
	}
	var record deviceCredentialRecord
	if err := json.Unmarshal([]byte(stored), &record); err != nil || record.Installation != normalizeBaseURL(c.URL) {
		return deviceCredentialRecord{}, errors.New("the saved CLI credential is invalid for this installation")
	}
	return record, nil
}

func (c ConfigContext) readCredential() (string, error) {
	if c.CredentialID == "" {
		return c.APIToken, nil
	}
	if !c.CredentialInFile {
		return keyring.Get(credentialStoreService, c.CredentialID)
	}

	path, err := credentialFile(c.CredentialID)
	if err != nil {
		return "", err
	}
	// #nosec G304 -- credentialFile accepts only a UUID beneath the config's credential directory.
	token, err := os.ReadFile(path)
	return string(token), err
}

func saveCredentialContext(ctx context.Context, selected ConfigContext, token string, stderr io.Writer) error {
	selected.CredentialID = uuid.NewString()
	err := keyring.Set(credentialStoreService, selected.CredentialID, token)
	if err != nil {
		selected.CredentialInFile = true
		if err := writeCredentialFile(selected.CredentialID, token); err != nil {
			return err
		}
		fmt.Fprintln(stderr, "Warning: The system credential store is unavailable. SuperPlane saved this credential in a private file.")
	}

	err = updateAuthConfig(ctx, func(config *viper.Viper) error {
		contexts := readContexts(config)
		for i := len(contexts) - 1; selected.OrganizationID != "" && i >= 0; i-- {
			previous := contexts[i]
			if previous.URL == selected.URL && previous.OrganizationID == selected.OrganizationID &&
				strings.EqualFold(previous.Email, selected.Email) {
				selected.App, selected.Canvas = previous.App, previous.Canvas
				selected.Workspace, selected.Factory = previous.Workspace, previous.Factory
				break
			}
		}
		config.Set(ConfigKeyContexts, append(contexts, selected))
		setActiveAccount(config, selected, true)
		return nil
	})
	if err != nil {
		if cleanupErr := selected.deleteCredential(); cleanupErr != nil {
			fmt.Fprintln(stderr, "Warning: SuperPlane could not remove the unused local credential.")
		}
	}
	return err
}

func updateCLIIdentity(ctx context.Context, identity ConfigContext) error {
	return updateAuthConfig(ctx, func(config *viper.Viper) error {
		contexts := readContexts(config)
		for i := range contexts {
			if ContextSelector(contexts[i]) == ContextSelector(identity) {
				if contexts[i].OrganizationID != identity.OrganizationID {
					// Saved app and workspace choices belong to the previous organization.
					contexts[i].PendingWorkspaceSetup = nil
					contexts[i].App, contexts[i].Canvas = nil, nil
					contexts[i].Workspace, contexts[i].Factory = nil, nil
				}
				contexts[i].OrganizationID = identity.OrganizationID
				contexts[i].Organization = identity.Organization
				contexts[i].OrganizationSlug = identity.OrganizationSlug
				contexts[i].Email = identity.Email
				config.Set(ConfigKeyContexts, contexts)
				break
			}
		}
		return nil
	})
}

func removeCredentialContext(ctx context.Context, selected ConfigContext) error {
	if err := updateAuthConfig(ctx, func(config *viper.Viper) error {
		selector := ContextSelector(selected)
		contexts := readContexts(config)
		remaining := make([]ConfigContext, 0, len(contexts))
		for _, existing := range contexts {
			if ContextSelector(existing) != selector {
				remaining = append(remaining, existing)
			}
		}
		if len(remaining) == len(contexts) {
			return fmt.Errorf("the selected CLI context is no longer saved")
		}
		config.Set(ConfigKeyContexts, remaining)
		accounts := config.GetStringMapString(activeAccountsKey)
		for _, key := range []string{activeAccountKey(selected.URL), hostKey(selected.URL)} {
			if accounts[key] == selector {
				delete(accounts, key)
			}
		}
		config.Set(activeAccountsKey, accounts)
		if normalizeContextSelector(config.GetString(ConfigKeyCurrentContext)) == selector {
			config.Set(ConfigKeyCurrentContext, "")
		}
		return nil
	}); err != nil {
		return err
	}
	if err := selected.deleteCredential(); err != nil {
		return fmt.Errorf("the CLI context was removed, but its local credential could not be deleted: %w", err)
	}
	return nil
}

func (c ConfigContext) deleteCredential() error {
	if c.CredentialID == "" {
		return nil
	}
	if !c.CredentialInFile {
		err := keyring.Delete(credentialStoreService, c.CredentialID)
		if errors.Is(err, keyring.ErrNotFound) {
			return nil
		}
		return err
	}

	path, err := credentialFile(c.CredentialID)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func credentialFile(id string) (string, error) {
	if parsed, err := uuid.Parse(id); err != nil || id != parsed.String() {
		return "", fmt.Errorf("invalid local credential reference")
	}
	if viper.ConfigFileUsed() == "" {
		return "", fmt.Errorf("CLI configuration file is unavailable")
	}
	return filepath.Join(viper.ConfigFileUsed()+".credentials", id), nil
}

func writeCredentialFile(id, token string) error {
	return saveCredentialFile(id, token, false)
}

func saveCredentialFile(id, token string, replace bool) error {
	path, err := credentialFile(id)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create private credential directory: %w", err)
	}
	entry, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !entry.IsDir() || entry.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("credential directory must be private")
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open private credential directory: %w", err)
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil {
		return fmt.Errorf("check private credential directory: %w", err)
	}
	if !os.SameFile(entry, opened) || opened.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("credential directory must be private and must not change while opening")
	}

	temporary := ".credential-" + uuid.NewString()
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create private credential file: %w", err)
	}
	defer root.Remove(temporary)
	if _, err := io.WriteString(file, token); err != nil {
		_ = file.Close()
		return fmt.Errorf("write private credential: %w", err)
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("sync private credential: %w", err)
	}
	if replace {
		err = root.Rename(temporary, id)
	} else {
		err = root.Link(temporary, id)
	}
	if err != nil {
		return fmt.Errorf("save private credential: %w", err)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	// The pending exchange must survive a crash after the server rotates.
	directory, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("open private credential directory for sync: %w", err)
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func updateAuthConfig(ctx context.Context, update func(*viper.Viper) error) error {
	path := viper.ConfigFileUsed()
	if path == "" {
		return fmt.Errorf("CLI configuration file is unavailable")
	}
	target, err := resolveAuthConfigPath(path)
	if err != nil {
		return fmt.Errorf("resolve CLI configuration path: %w", err)
	}
	lock := flock.New(target + ".lock")
	lockContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	locked, err := lock.TryLockContext(lockContext, 50*time.Millisecond)
	if err != nil || !locked {
		return fmt.Errorf("cannot lock CLI configuration")
	}
	defer lock.Close()

	// The browser approval can take minutes. Reload while holding the lock so
	// simultaneous logins preserve each other's contexts.
	config := viper.New()
	config.SetConfigFile(path)
	if err := config.ReadInConfig(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read CLI configuration: %w", err)
	}
	if err := update(config); err != nil {
		return err
	}

	file, err := os.CreateTemp(filepath.Dir(target), ".superplane-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := config.WriteConfigTo(file); err != nil {
		return fmt.Errorf("write CLI configuration: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync CLI configuration: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close CLI configuration: %w", err)
	}
	if err := os.Rename(file.Name(), target); err != nil {
		return fmt.Errorf("replace CLI configuration: %w", err)
	}

	viper.Set(ConfigKeyContexts, readContexts(config))
	viper.Set(ConfigKeyCurrentContext, config.GetString(ConfigKeyCurrentContext))
	viper.Set(activeAccountsKey, config.GetStringMapString(activeAccountsKey))
	return nil
}

func resolveAuthConfigPath(path string) (string, error) {
	target, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
			return path, nil
		}
	}
	return target, err
}
