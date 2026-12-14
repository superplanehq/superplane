package cli

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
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
	require.True(t, isMissingCredential(err))
	require.NoError(t, ctx.deleteCredential())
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
	require.NoError(t, updateAuthConfig(t.Context(), func() {
		viper.Set(ConfigKeyContexts, []ConfigContext{first, second})
		viper.Set(ConfigKeyCurrentContext, ContextSelector(second))
	}))

	require.NoError(t, removeCredentialContext(t.Context(), second))

	remaining := GetContexts()
	require.Len(t, remaining, 1)
	require.Equal(t, first.CredentialID, remaining[0].CredentialID)
	require.Equal(t, ContextSelector(first), viper.GetString(ConfigKeyCurrentContext))

	path, err := credentialFile(second.CredentialID)
	require.NoError(t, err)
	_, err = os.Stat(path)
	require.True(t, os.IsNotExist(err))
}

func TestSaveCLIOrganization(t *testing.T) {
	setupViper(t)

	selected := ConfigContext{URL: "https://a.example.com", CredentialID: uuid.NewString(), CredentialInFile: true}
	require.NoError(t, updateAuthConfig(t.Context(), func() {
		viper.Set(ConfigKeyContexts, []ConfigContext{selected})
	}))

	orgID := uuid.NewString()
	require.NoError(t, saveCLIOrganization(t.Context(), selected, orgID, "Acme"))

	contexts := GetContexts()
	require.Len(t, contexts, 1)
	require.Equal(t, orgID, contexts[0].OrganizationID)
	require.Equal(t, "Acme", contexts[0].Organization)
}
