package contexts

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

type cursorDispatchCatalogTransport func(*http.Request) (*http.Response, error)

func (transport cursorDispatchCatalogTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestBuildCursorModelUsesTheAssignedOwnersCatalog(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))
	crypto.SetProcessEncryptor(r.Encryptor)
	t.Cleanup(func() { crypto.SetProcessEncryptor(nil) })
	previousTransport := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = previousTransport })
	http.DefaultClient.Transport = cursorDispatchCatalogTransport(func(request *http.Request) (*http.Response, error) {
		key, _, ok := request.BasicAuth()
		require.True(t, ok)
		require.Equal(t, "owner-key", key)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"items":[{"id":"sonnet","displayName":"Sonnet"},{"id":"gpt-5","displayName":"GPT-5"}]}`)), Header: http.Header{}}, nil
	})
	owner := models.User{OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: "Task owner"}
	require.NoError(t, db.Create(&owner).Error)
	connection, _, err := models.BeginCursorLogin(db, r.Organization.ID, owner.ID)
	require.NoError(t, err)
	require.NoError(t, connection.Complete(db, r.Encryptor, "owner-key", time.Now().Add(time.Hour)))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("cursor"), "", "")
	require.NoError(t, err)
	canvas, event, run := setupRunnerAppExecution(t, r, factory.ID, models.CursorRunnerComponent)
	order, err := factory.CreateWorkOrder(db, "Owned task", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	linkRunToWorkOrder(t, r, factory, order.ID, run.ID)
	execution, err := models.FindWorkOrderExecutionByRunID(db, run.ID)
	require.NoError(t, err)
	dispatch, err := models.FindWorkOrderLineDispatch(db, execution.LineDispatchID)
	require.NoError(t, err)

	for _, test := range []struct {
		name        string
		configured  string
		override    string
		want        string
		unavailable bool
	}{
		{name: "native model override stays exact", configured: "gpt-5", override: "sonnet", want: "sonnet"},
		{name: "configured model stays exact", configured: "sonnet", want: "sonnet"},
		{name: "unavailable override fails", configured: "gpt-5", override: "creator-only-model", unavailable: true},
		{name: "unavailable configured model fails", configured: "creator-only-model", unavailable: true},
		{name: "blank model keeps the runtime default"},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, db.Model(dispatch).Update("model", test.override).Error)
			resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).
				WithNodeID("agent").WithRootEvent(&event.ID).
				Build(map[string]any{"model": test.configured})
			if test.unavailable {
				require.ErrorIs(t, err, models.ErrSubscriptionModelUnavailable)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want, resolved["model"])
		})
	}
}
