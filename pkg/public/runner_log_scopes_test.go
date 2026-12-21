package public

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/blob/filesystem"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	runnerlogsfs "github.com/superplanehq/superplane/pkg/runners/logs/fs"
	"github.com/superplanehq/superplane/test/support"
	"go.opentelemetry.io/otel"
	"gorm.io/datatypes"
)

func TestRunnerLogCredentialScopes(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	server, signer := mustRunnerLiveLogServer(t, r)
	task := createSessionRunnerTask(t, r)
	canvasA, _ := createCanvasWithComponentExecution(t, r, "runner", "canvas-a", nil)
	canvasB, executionB := createCanvasWithComponentExecution(t, r, "runner", "canvas-b", map[string]any{
		runneraction.ExecutionMetadataBrokerTaskID: task.ID.String(),
	})
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", executionB).
		Update("configuration", datatypes.NewJSONType(map[string]any{
			"model": "gpt-4o", "hostedProvider": "openai", "credentials": map[string]any{"source": "hosted"},
		})).Error)
	const output = "DUMMY_PRIVATE_B_OUTPUT\n"
	store, err := runnerlogsfs.New(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, store.Setup(runnerlogs.SetupContext{Context: t.Context(), MeterProvider: otel.GetMeterProvider()}))
	active := &countingRunnerLogStore{Store: store}
	previousStore := runnerlogs.Current()
	runnerlogs.SetCurrent(active)
	t.Cleanup(func() { runnerlogs.SetCurrent(previousStore) })
	require.NoError(t, store.Initialize(t.Context(), task.ID))
	_, err = store.Append(t.Context(), task.ID, 0, []byte(output))
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.RunnerTaskLogLifecycle{
		TaskID: task.ID, ActiveStore: runnerlogs.StoreFS, State: models.RunnerTaskLogStateActive,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}).Error)
	provider, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	archive := &countingRunnerLogBlob{Provider: provider}
	previousProvider := blob.Current()
	blob.SetCurrent(archive)
	t.Cleanup(func() { blob.SetCurrent(previousProvider) })
	installationID, err := models.GetInstallationID(db)
	require.NoError(t, err)
	key := runnerlogs.FinalKey(installationID, r.Organization.ID, task.ID)
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err = writer.Write([]byte(output))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	require.NoError(t, provider.Put(t.Context(), key, &compressed, blob.PutOptions{ContentEncoding: "gzip"}))

	newKey := func(canvasIDs []string) (*models.User, string) {
		expires := time.Now().Add(time.Hour)
		user, err := models.CreateAPIKey(db, r.Organization.ID, support.RandomName("log-key"), nil, r.User, &expires, canvasIDs)
		require.NoError(t, err)
		token, err := crypto.Base64String(32)
		require.NoError(t, err)
		require.NoError(t, user.UpdateTokenHash(db, crypto.HashToken(token)))
		require.NoError(t, r.AuthService.AssignRole(user.ID.String(), models.RoleOrgOperator,
			r.Organization.ID.String(), models.DomainTypeOrganization))
		return user, token
	}
	keyA, tokenA := newKey([]string{canvasA.String()})
	keyB, tokenB := newKey([]string{canvasB.String()})
	unrestricted, unrestrictedToken := newKey(nil)
	scopedToken := func(user *models.User, scopes []string) string {
		if len(scopes) == 0 {
			// The normal issuer rejects empty scopes; sign a synthetic token to test authentication denial.
			token, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, gojwt.MapClaims{
				"sub": user.ID.String(), "org_id": r.Organization.ID.String(), "purpose": "runner-logs",
				"aud": jwt.ScopedTokenAudience, "token_type": jwt.ScopedTokenType, "scopes": scopes,
				"iat": time.Now().Unix(), "nbf": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
			}).SignedString([]byte(signer.Secret))
			require.NoError(t, err)
			return token
		}
		token, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: user.ID.String(), OrgID: r.Organization.ID.String(), Purpose: "runner-logs", Scopes: scopes,
		}, time.Hour)
		require.NoError(t, err)
		return token
	}
	readA := []string{"canvases:read:" + canvasA.String()}
	readB := []string{"canvases:read:" + canvasB.String()}
	accountToken, err := authentication.GenerateAccountToken(signer, r.Account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	credentials := []struct {
		name, token  string
		user         *models.User
		cookie       bool
		denialStatus int
	}{
		{"key excludes target", tokenA, keyA, false, http.StatusForbidden},
		{"key allows target", tokenB, keyB, false, 0},
		{"empty key canvas IDs", unrestrictedToken, unrestricted, false, 0},
		{"JWT excludes target", scopedToken(r.UserModel, readA), r.UserModel, false, http.StatusForbidden},
		{"JWT lacks read", scopedToken(r.UserModel, []string{"canvases:update:" + canvasB.String()}), r.UserModel, false, http.StatusForbidden},
		{"empty JWT scopes", scopedToken(r.UserModel, nil), r.UserModel, false, http.StatusUnauthorized},
		{"JWT allows target", scopedToken(r.UserModel, readB), r.UserModel, false, 0},
		{"JWT allows but key denies", scopedToken(keyA, readB), keyA, false, http.StatusForbidden},
		{"broad JWT cannot override key", scopedToken(keyA, []string{"canvases:read"}), keyA, false, http.StatusForbidden},
		{"key allows but JWT denies", scopedToken(keyB, readA), keyB, false, http.StatusForbidden},
		{"both allow", scopedToken(keyB, readB), keyB, false, 0},
		{"account session", accountToken, r.UserModel, true, 0},
	}
	for _, mode := range []string{"active", "archive inline", "archive signed"} {
		t.Run(mode, func(t *testing.T) {
			state := models.RunnerTaskLogStateActive
			if mode != "active" {
				state = models.RunnerTaskLogStateArchived
			}
			require.NoError(t, db.Model(&models.RunnerTaskLogLifecycle{}).Where("task_id = ?", task.ID).
				Updates(map[string]any{"state": state, "final_object_key": key}).Error)
			archive.signedURL = ""
			if mode == "archive signed" {
				archive.signedURL = "https://storage.example/dummy-private-log"
			}
			endpoints := []string{"runner-logs"}
			if mode == "active" {
				endpoints = append(endpoints, "runner-live-logs/session")
			}
			for _, endpoint := range endpoints {
				for _, credential := range credentials {
					t.Run(endpoint+"/"+credential.name, func(t *testing.T) {
						allowed, err := r.AuthService.CheckOrganizationPermission(t.Context(), credential.user.ID.String(),
							r.Organization.ID.String(), "canvases", "read")
						require.NoError(t, err)
						require.True(t, allowed, "scope denials must not come from organization permission")
						active.reads, archive.heads, archive.gets, archive.signs = 0, 0, 0, 0
						// Use a noncanonical UUID to exercise canonical resource matching.
						req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/canvases/%s/node-executions/%s/%s",
							strings.ToUpper(canvasB.String()), executionB, endpoint), nil)
						req.Header.Set("x-organization-id", r.Organization.ID.String())
						req.Header.Set("x-Token-Scopes", `["canvases:read"]`)
						if credential.cookie {
							req.AddCookie(&http.Cookie{Name: "account_token", Value: credential.token})
						} else {
							req.Header.Set("Authorization", "Bearer "+credential.token)
						}
						response := httptest.NewRecorder()
						server.Router.ServeHTTP(response, req)
						if credential.denialStatus != 0 {
							assert.Equal(t, credential.denialStatus, response.Code, response.Body.String())
							assert.NotContains(t, response.Body.String(), output)
							assert.Empty(t, response.Header().Get(runnerlogs.HeaderURL))
							assert.NotContains(t, response.Body.String(), "stream_url")
							assert.NotContains(t, response.Body.String(), "hosted_pricing")
							assert.Zero(t, active.reads)
							assert.Zero(t, archive.heads)
							assert.Zero(t, archive.gets)
							assert.Zero(t, archive.signs)
							return
						}
						if endpoint == "runner-live-logs/session" {
							require.Equal(t, http.StatusOK, response.Code, response.Body.String())
							var session runneraction.LiveLogSession
							require.NoError(t, json.Unmarshal(response.Body.Bytes(), &session))
							assert.Contains(t, session.StreamURL, canvasB.String())
							require.NotNil(t, session.HostedPricing)
							return
						}
						if mode == "archive signed" {
							require.Equal(t, http.StatusNoContent, response.Code)
							assert.Equal(t, archive.signedURL, response.Header().Get(runnerlogs.HeaderURL))
							assert.Equal(t, 1, archive.signs)
							return
						}
						require.Equal(t, http.StatusOK, response.Code, response.Body.String())
						var reader io.Reader = response.Body
						if mode == "archive inline" {
							gz, err := gzip.NewReader(reader)
							require.NoError(t, err)
							defer gz.Close()
							reader = gz
						}
						content, err := io.ReadAll(reader)
						require.NoError(t, err)
						assert.Equal(t, output, string(content))
					})
				}
			}
		})
	}
}

type countingRunnerLogStore struct {
	runnerlogs.Store
	reads int
}

func (s *countingRunnerLogStore) ReadAfter(ctx context.Context, taskID uuid.UUID, cursor string) (*runnerlogs.ReadResult, error) {
	s.reads++
	return s.Store.ReadAfter(ctx, taskID, cursor)
}

type countingRunnerLogBlob struct {
	blob.Provider
	heads, gets, signs int
	signedURL          string
}

func (p *countingRunnerLogBlob) Head(ctx context.Context, key string) (*blob.ObjectInfo, error) {
	p.heads++
	return p.Provider.Head(ctx, key)
}

func (p *countingRunnerLogBlob) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	p.gets++
	return p.Provider.Get(ctx, key)
}

func (p *countingRunnerLogBlob) SignedGetURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	p.signs++
	if p.signedURL != "" {
		return p.signedURL, nil
	}
	return p.Provider.SignedGetURL(ctx, key, ttl)
}
