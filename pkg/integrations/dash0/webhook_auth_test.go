package dash0

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

type guardedDash0Context struct{ core.IntegrationContext }

func (guardedDash0Context) ListSubscriptions() ([]core.IntegrationSubscriptionContext, error) {
	panic("unauthorized callback accessed subscriptions")
}

type unreadableDash0Body struct{}

func (unreadableDash0Body) Read([]byte) (int, error) { panic("unauthorized callback read body") }
func (unreadableDash0Body) Close() error             { return nil }

type failedDash0Secrets struct{ core.IntegrationSecretStorage }

func (failedDash0Secrets) Get(string) (string, error) { return "", errors.New("dummy storage failure") }

type failedDash0Context struct{ core.IntegrationContext }

func (failedDash0Context) Secrets() core.IntegrationSecretStorage { return failedDash0Secrets{} }

func TestDash0WebhookAdmissionOrdering(t *testing.T) {
	stored := &contexts.IntegrationContext{CurrentSecrets: map[string]core.IntegrationSecret{"webhookSecret": {Name: "webhookSecret", Value: []byte("dummy-secret")}}}
	for _, credential := range []string{"", "invalid"} {
		request := httptest.NewRequest(http.MethodPost, "/webhook", nil)
		request.Body = unreadableDash0Body{}
		request.Header.Set("X-SuperPlane-Webhook-Secret", credential)
		response := httptest.NewRecorder()
		(&Dash0{}).HandleRequest(core.HTTPRequestContext{Request: request, Response: response, Integration: guardedDash0Context{stored}})
		require.Equal(t, http.StatusUnauthorized, response.Code)
	}
	for _, test := range []struct {
		name        string
		integration core.IntegrationContext
		credential  string
		status      int
	}{
		{"missing stored secret", &contexts.IntegrationContext{}, "dummy-secret", http.StatusUnauthorized},
		{"empty stored secret", &contexts.IntegrationContext{CurrentSecrets: map[string]core.IntegrationSecret{"webhookSecret": {Name: "webhookSecret"}}}, "dummy-secret", http.StatusUnauthorized},
		{"storage failure", failedDash0Context{}, "dummy-secret", http.StatusInternalServerError},
		{"authenticated malformed payload", guardedDash0Context{stored}, "dummy-secret", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader("{"))
			request.Header.Set("X-SuperPlane-Webhook-Secret", test.credential)
			response := httptest.NewRecorder()
			(&Dash0{}).HandleRequest(core.HTTPRequestContext{Request: request, Response: response, Integration: test.integration, Logger: logrus.NewEntry(logrus.New())})
			require.Equal(t, test.status, response.Code)
		})
	}
}
