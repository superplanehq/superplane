package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/zalando/go-keyring"
)

func TestDeviceClientRecoversInterruptedRefreshBeforeSendingAPIRequest(t *testing.T) {
	setupViper(t)
	var refreshes, requests atomic.Int32
	var first cliauth.RefreshExchange
	id := uuid.NewString()
	file, err := credentialFile(id)
	require.NoError(t, err)
	dir := filepath.Dir(file)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case cliauth.RefreshPath:
			if r.Header.Get("Authorization") != "" {
				t.Error("refresh sent an Authorization header")
			}
			var exchange cliauth.RefreshExchange
			if err := json.NewDecoder(r.Body).Decode(&exchange); err != nil {
				t.Error("invalid refresh request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			attempt := refreshes.Add(1)
			if attempt == 1 {
				first = exchange
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if first != exchange {
				t.Error("retry did not use the persisted exchange")
			}
			if attempt == 2 {
				// Block the final local save once after the server accepted rotation.
				if err := os.Rename(dir, dir+".pending"); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(dir, nil, 0o600); err != nil {
					t.Error(err)
				}
			}
			_ = json.NewEncoder(w).Encode(cliauth.TokenGrant{AccessToken: exchange.NextAccessToken, RefreshToken: exchange.NextRefreshToken, ExpiresIn: 28800, RefreshExpiresIn: 15552000})
		case "/api/v1/me":
			requests.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+first.NextAccessToken {
				t.Error("request did not use the replacement access token")
			}
			_, _ = w.Write([]byte(`{"user":{"email":"cli@example.com"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	selected := ConfigContext{URL: server.URL, CredentialID: id, CredentialInFile: true, CredentialKind: deviceCredential}
	record := deviceCredentialRecord{
		Installation: server.URL, AccessToken: cliauth.NewSecret(cliauth.CredentialPrefix),
		RefreshToken: cliauth.NewSecret(cliauth.RefreshPrefix), AccessExpiresAt: time.Now().Add(-time.Hour), RefreshExpiresAt: time.Now().Add(time.Hour),
	}
	serialized, err := json.Marshal(record)
	require.NoError(t, err)
	require.NoError(t, writeCredentialFile(selected.CredentialID, string(serialized)))
	client := NewAPIClient(&ClientConfig{BaseURL: server.URL, credential: &selected})
	_, _, err = client.MeAPI.MeMe(t.Context()).Execute()
	require.ErrorContains(t, err, "503")
	require.Zero(t, requests.Load())
	_, _, err = client.MeAPI.MeMe(t.Context()).Execute()
	require.ErrorContains(t, err, "could not save renewed CLI credentials")
	require.Zero(t, requests.Load())
	require.NoError(t, os.Remove(dir))
	require.NoError(t, os.Rename(dir+".pending", dir))

	for range 2 {
		_, _, err = client.MeAPI.MeMe(t.Context()).Execute()
		require.NoError(t, err)
	}
	require.EqualValues(t, 3, refreshes.Load())
	require.EqualValues(t, 2, requests.Load())
}

func TestDeviceRefreshDoesNotFollowRedirectsOrUseAnotherInstallation(t *testing.T) {
	setupViper(t)
	var redirected, refreshes atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(other.Close)
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(issuer.Close)
	selected := ConfigContext{URL: issuer.URL, CredentialID: uuid.NewString(), CredentialInFile: true, CredentialKind: deviceCredential}
	record := deviceCredentialRecord{
		Installation: issuer.URL, AccessToken: cliauth.NewSecret(cliauth.CredentialPrefix),
		RefreshToken: cliauth.NewSecret(cliauth.RefreshPrefix), AccessExpiresAt: time.Now(), RefreshExpiresAt: time.Now().Add(time.Hour),
	}
	require.NoError(t, selected.saveCredentialRecord(record))
	_, err := selected.resolveCredential(t.Context())
	require.ErrorContains(t, err, "307")
	selected.URL = other.URL
	_, err = selected.resolveCredential(t.Context())
	require.ErrorContains(t, err, "invalid for this installation")
	require.EqualValues(t, 1, refreshes.Load())
	require.Zero(t, redirected.Load())
}

func TestDeviceClientRenewsOnLaterRequestWithKeychain(t *testing.T) {
	setupViper(t)
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	initial := cliauth.NewSecret(cliauth.CredentialPrefix)
	var replacement atomic.Pointer[string]
	var refreshes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == cliauth.RefreshPath {
			refreshes.Add(1)
			var exchange cliauth.RefreshExchange
			if err := json.NewDecoder(r.Body).Decode(&exchange); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			replacement.Store(&exchange.NextAccessToken)
			_ = json.NewEncoder(w).Encode(cliauth.TokenGrant{AccessToken: exchange.NextAccessToken, RefreshToken: exchange.NextRefreshToken, ExpiresIn: 28800, RefreshExpiresIn: 15552000})
			return
		}
		expected := initial
		if issued := replacement.Load(); issued != nil {
			expected = *issued
		}
		if r.Header.Get("Authorization") != "Bearer "+expected {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"user":{"email":"cli@example.com"}}`))
	}))
	t.Cleanup(server.Close)
	selected := ConfigContext{URL: server.URL, CredentialID: uuid.NewString(), CredentialKind: deviceCredential}
	record := deviceCredentialRecord{
		Installation: server.URL, AccessToken: initial, RefreshToken: cliauth.NewSecret(cliauth.RefreshPrefix),
		AccessExpiresAt: time.Now().Add(time.Hour), RefreshExpiresAt: time.Now().Add(24 * time.Hour),
	}
	require.NoError(t, selected.saveCredentialRecord(record))
	client := NewAPIClient(&ClientConfig{BaseURL: server.URL, credential: &selected})
	_, _, err := client.MeAPI.MeMe(t.Context()).Execute()
	require.NoError(t, err)
	require.Zero(t, refreshes.Load())

	// Age the stored deadline between requests of the same client.
	record.AccessExpiresAt = time.Now().Add(-time.Second)
	require.NoError(t, selected.saveCredentialRecord(record))
	_, _, err = client.MeAPI.MeMe(t.Context()).Execute()
	require.NoError(t, err)
	require.EqualValues(t, 1, refreshes.Load())
}
