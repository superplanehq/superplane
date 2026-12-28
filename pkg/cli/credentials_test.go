package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestCredentialFileRejectsInvalidIDs(t *testing.T) {
	setupViper(t)

	_, err := credentialFile("../escape")
	require.Error(t, err)
	_, err = credentialFile(uuid.NewString())
	require.NoError(t, err)

	viper.Reset()
	_, err = credentialFile(uuid.NewString())
	require.Error(t, err)
}

func TestFileCredentialRoundTrip(t *testing.T) {
	setupViper(t)

	id := uuid.NewString()
	require.NoError(t, writeCredentialFile(id, "secret"))
	require.Error(t, writeCredentialFile(id, "again"))

	ctx := ConfigContext{CredentialID: id, CredentialInFile: true}
	token, err := ctx.loadCredential()
	require.NoError(t, err)
	require.Equal(t, "secret", token)

	require.NoError(t, ctx.deleteCredential())
	_, err = ctx.loadCredential()
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, ctx.deleteCredential())
}

func TestSaveCredentialFileWithoutConfigDirectoryReadPermission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix directory permissions")
	}
	setupViper(t)
	parent := filepath.Dir(viper.ConfigFileUsed())
	t.Cleanup(func() { require.NoError(t, os.Chmod(parent, 0o700)) })
	require.NoError(t, os.Chmod(parent, 0o300))
	_, err := os.ReadDir(parent)
	if err == nil {
		t.Skip("directory read permission is not enforced for this process")
	}
	require.ErrorIs(t, err, os.ErrPermission)

	id := uuid.NewString()
	require.NoError(t, writeCredentialFile(id, "initial"))
	require.NoError(t, saveCredentialFile(id, "renewed", true))

	selected := ConfigContext{CredentialID: id, CredentialInFile: true}
	token, err := selected.loadCredential()
	require.NoError(t, err)
	require.Equal(t, "renewed", token)
}

func TestLoadCredentialWithoutReferenceReturnsAPIToken(t *testing.T) {
	token, err := ConfigContext{APIToken: "tok"}.loadCredential()
	require.NoError(t, err)
	require.Equal(t, "tok", token)
	require.NoError(t, ConfigContext{}.deleteCredential())
}

func TestRemoveCredentialContext(t *testing.T) {
	setupViper(t)

	first := ConfigContext{URL: "https://a.example.com", OrganizationID: uuid.NewString(), CredentialID: uuid.NewString(), CredentialInFile: true}
	second := ConfigContext{URL: "https://b.example.com", OrganizationID: uuid.NewString(), CredentialID: uuid.NewString(), CredentialInFile: true}
	require.NoError(t, writeCredentialFile(first.CredentialID, "one"))
	require.NoError(t, writeCredentialFile(second.CredentialID, "two"))
	require.NoError(t, updateAuthConfig(t.Context(), func(config *viper.Viper) error {
		config.Set(ConfigKeyContexts, []ConfigContext{first, second})
		config.Set(ConfigKeyCurrentContext, ContextSelector(second))
		return nil
	}))

	require.NoError(t, removeCredentialContext(t.Context(), second))

	remaining := GetContexts()
	require.Len(t, remaining, 1)
	require.Equal(t, first.CredentialID, remaining[0].CredentialID)
	_, active := GetCurrentContext()
	require.False(t, active)

	path, err := credentialFile(second.CredentialID)
	require.NoError(t, err)
	_, err = os.Stat(path)
	require.ErrorIs(t, err, os.ErrNotExist)

	// A command that started before logout cannot restore the deleted context.
	stale := NewCurrentContext(second)
	require.Error(t, stale.SetActiveWorkspace("workspace"))
	require.Len(t, GetContexts(), 1)
	_, active = GetCurrentContext()
	require.False(t, active)
}

func TestRemoveCredentialContextPreservesSecretOnConfigFailure(t *testing.T) {
	setupViper(t)

	selected := ConfigContext{URL: "https://app.superplane.com", CredentialID: uuid.NewString(), CredentialInFile: true}
	require.NoError(t, writeCredentialFile(selected.CredentialID, "secret"))
	require.NoError(t, SaveContexts([]ConfigContext{selected}))
	_, err := saveCurrent(selected)
	require.NoError(t, err)
	lockPath := viper.ConfigFileUsed() + ".lock"
	if err := os.Remove(lockPath); !os.IsNotExist(err) {
		require.NoError(t, err)
	}
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "missing", "config.lock"), lockPath))

	require.Error(t, removeCredentialContext(t.Context(), selected))

	token, err := selected.loadCredential()
	require.NoError(t, err)
	require.Equal(t, "secret", token)
	current, ok := GetCurrentContext()
	require.True(t, ok)
	require.Equal(t, selected.CredentialID, current.CredentialID)
}

func TestRemoveCredentialContextPreservesConfigSymlink(t *testing.T) {
	setupViper(t)

	selected := ConfigContext{URL: "https://app.superplane.com", APIToken: "secret"}
	require.NoError(t, SaveContexts([]ConfigContext{selected}))
	_, err := saveCurrent(selected)
	require.NoError(t, err)

	target := viper.ConfigFileUsed()
	link := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.Symlink(target, link))
	viper.SetConfigFile(link)
	require.NoError(t, viper.ReadInConfig())

	require.NoError(t, removeCredentialContext(t.Context(), selected))

	actualTarget, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, target, actualTarget)
	viper.Reset()
	viper.SetConfigFile(target)
	require.NoError(t, viper.ReadInConfig())
	require.Empty(t, GetContexts())
}

func TestRepeatedSignInPreservesCredentialsWhenKeyringIsUnavailable(t *testing.T) {
	setupViper(t)
	keyring.MockInitWithError(errors.New("store unavailable"))
	t.Cleanup(keyring.MockRestore)

	var warnings bytes.Buffer
	selected := ConfigContext{
		URL: "https://app.superplane.com", OrganizationID: uuid.NewString(), Organization: "Example Team",
		OrganizationSlug: "example", Email: "user@example.com", CredentialKind: deviceCredential,
	}
	require.NoError(t, saveCredentialContext(t.Context(), selected, "first", &warnings))
	require.NoError(t, saveCredentialContext(t.Context(), selected, "second", &warnings))

	contexts := GetContexts()
	require.Len(t, contexts, 2)
	current, active := GetCurrentContext()
	require.True(t, active)
	require.Equal(t, contexts[1].CredentialID, current.CredentialID)
	token, err := current.loadCredential()
	require.NoError(t, err)
	require.Equal(t, "second", token)

	require.NoError(t, removeCredentialContext(t.Context(), current))
	_, active = GetCurrentContext()
	require.False(t, active)
	require.NoError(t, saveCredentialContext(t.Context(), selected, "third", &warnings))

	contexts = GetContexts()
	require.Len(t, contexts, 2)
	token, err = contexts[0].loadCredential()
	require.NoError(t, err)
	require.Equal(t, "first", token)
	token, err = contexts[1].loadCredential()
	require.NoError(t, err)
	require.Equal(t, "third", token)
	require.Contains(t, warnings.String(), "credential store is unavailable")
}
