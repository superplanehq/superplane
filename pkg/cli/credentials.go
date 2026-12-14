package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
	"github.com/spf13/viper"
	"github.com/zalando/go-keyring"
)

const (
	credentialStoreService = "SuperPlane CLI"
	deviceCredential       = "device"
	apiTokenCredential     = "api-token"
)

func (c ConfigContext) loadCredential() (string, error) {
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

	err = updateAuthConfig(ctx, func() {
		contexts := GetContexts()
		for i := len(contexts) - 1; selected.OrganizationID != "" && i >= 0; i-- {
			previous := contexts[i]
			if previous.URL == selected.URL && previous.OrganizationID == selected.OrganizationID {
				selected.App, selected.Canvas = previous.App, previous.Canvas
				selected.Workspace, selected.Factory = previous.Workspace, previous.Factory
				break
			}
		}
		viper.Set(ConfigKeyContexts, append(contexts, selected))
		viper.Set(ConfigKeyCurrentContext, ContextSelector(selected))
	})
	if err != nil {
		if cleanupErr := selected.deleteCredential(); cleanupErr != nil {
			fmt.Fprintln(stderr, "Warning: SuperPlane could not remove the unused local credential.")
		}
	}
	return err
}

func saveCLIOrganization(ctx context.Context, selected ConfigContext, orgID, organization string) error {
	return updateAuthConfig(ctx, func() {
		contexts := GetContexts()
		for i := range contexts {
			if contexts[i].CredentialID == selected.CredentialID {
				contexts[i].OrganizationID = orgID
				contexts[i].Organization = organization
				viper.Set(ConfigKeyContexts, contexts)
				return
			}
		}
	})
}

func removeCredentialContext(ctx context.Context, selected ConfigContext) error {
	if err := selected.deleteCredential(); err != nil {
		return err
	}
	return updateAuthConfig(ctx, func() {
		var remaining []ConfigContext
		selector := ContextSelector(selected)
		for _, existing := range GetContexts() {
			if ContextSelector(existing) != selector {
				remaining = append(remaining, existing)
			}
		}
		viper.Set(ConfigKeyContexts, remaining)
		if normalizeContextSelector(viper.GetString(ConfigKeyCurrentContext)) != selector {
			return
		}
		next := ""
		if len(remaining) > 0 {
			next = ContextSelector(remaining[len(remaining)-1])
		}
		viper.Set(ConfigKeyCurrentContext, next)
	})
}

func isMissingCredential(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, keyring.ErrNotFound)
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

	// #nosec G304 -- path is a generated UUID beneath the private credential directory.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create private credential file: %w", err)
	}
	_, writeErr := io.WriteString(file, token)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write private credential file: %w", err)
	}
	return nil
}

func updateAuthConfig(ctx context.Context, update func()) error {
	path := viper.ConfigFileUsed()
	if path == "" {
		return fmt.Errorf("CLI configuration file is unavailable")
	}
	lock := flock.New(path + ".lock")
	lockContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	locked, err := lock.TryLockContext(lockContext, 50*time.Millisecond)
	if err != nil || !locked {
		return fmt.Errorf("cannot lock CLI configuration")
	}
	defer lock.Close()

	// The browser approval can take minutes. Reload while holding the lock so
	// simultaneous logins preserve each other's contexts.
	if err := viper.ReadInConfig(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read CLI configuration: %w", err)
	}
	update()

	file, err := os.CreateTemp(filepath.Dir(path), ".superplane-*"+filepath.Ext(path))
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Close(); err != nil {
		return err
	}
	if err := viper.WriteConfigAs(file.Name()); err != nil {
		return fmt.Errorf("write CLI configuration: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("replace CLI configuration: %w", err)
	}
	return nil
}
