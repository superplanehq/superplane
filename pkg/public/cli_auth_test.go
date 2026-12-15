package public

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestCLIDeviceApprovalCanOnlyBeRedeemedOnce(t *testing.T) {
	resources := support.Setup(t)
	server, _, cookie := setupTestServer(resources, t)

	request := func(method, path, auth string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.AddCookie(&http.Cookie{Name: "account_token", Value: auth})
		}
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		return rec
	}

	start := request(http.MethodPost, "/api/v1/cli/device", "", nil)
	require.Equal(t, http.StatusOK, start.Code)
	var grant cliauth.DeviceGrant
	require.NoError(t, json.Unmarshal(start.Body.Bytes(), &grant))
	require.NotEmpty(t, grant.DeviceCode)
	require.NotEqual(t, uuid.Nil, grant.RequestID)
	decisionPath := "/account/cli/authorize/" + grant.RequestID.String()
	decision, err := json.Marshal(cliApprovalDecision{Decision: "approve", OrganizationID: &resources.Organization.ID})
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, request(http.MethodPost, decisionPath, "", decision).Code)

	policy := &cliApprovalSSO{required: true}
	server.sso = policy
	sso := request(http.MethodPost, decisionPath, cookie, decision)
	require.Equal(t, http.StatusUnauthorized, sso.Code)
	var challenge cliauth.Error
	require.NoError(t, json.Unmarshal(sso.Body.Bytes(), &challenge))
	require.Equal(t, "sso_required", challenge.Code)
	redirect, err := url.Parse(challenge.StartURL)
	require.NoError(t, err)
	require.Equal(t, cliauth.AuthorizePath+grant.RequestID.String(), redirect.Query().Get("redirect"))

	policy.required = false
	approved := request(http.MethodPost, decisionPath, cookie, decision)
	require.Equal(t, http.StatusOK, approved.Code)
	require.NotContains(t, approved.Body.String(), grant.DeviceCode)

	var results [2]*httptest.ResponseRecorder
	var attempts sync.WaitGroup
	device, err := json.Marshal(cliauth.DeviceProof{DeviceCode: grant.DeviceCode})
	require.NoError(t, err)
	for i := range results {
		attempts.Go(func() {
			results[i] = request(http.MethodPost, "/api/v1/cli/device/token", "", device)
		})
	}
	attempts.Wait()
	codes := []int{results[0].Code, results[1].Code}
	require.ElementsMatch(t, []int{http.StatusOK, http.StatusBadRequest}, codes)
	for _, result := range results {
		if result.Code == http.StatusOK {
			var session cliauth.TokenGrant
			require.NoError(t, json.Unmarshal(result.Body.Bytes(), &session))
			gateway := server.organizationAuth()(server.organizationGatewayHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})))
			createToken := httptest.NewRequest(http.MethodPost, "/api/v1/me/tokens", nil)
			createToken.Header.Set("Authorization", "Bearer "+session.AccessToken)
			refused := httptest.NewRecorder()
			gateway.ServeHTTP(refused, createToken)
			require.Equal(t, http.StatusForbidden, refused.Code)

			policy.required = true
			req := httptest.NewRequest(http.MethodGet, cliauth.SessionPath, nil)
			req.Header.Set("Authorization", "Bearer "+session.AccessToken)
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusUnauthorized, rec.Code)
		}
	}
}

type cliApprovalSSO struct {
	enterprise.SSO
	required bool
}

func (policy *cliApprovalSSO) CheckOrganizationAccess(context.Context, *models.User, enterprise.SSOAccessSession) (*enterprise.SSORequired, error) {
	if policy.required {
		return &enterprise.SSORequired{StartURL: "/auth/sso/example/start"}, nil
	}
	return nil, nil
}
