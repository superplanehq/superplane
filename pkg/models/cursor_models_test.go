package models_test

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

type cursorCatalogTransport func(*http.Request) (*http.Response, error)

func (transport cursorCatalogTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestCursorCatalogUsesOnlyAnActiveConnectedMember(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))
	crypto.SetProcessEncryptor(r.Encryptor)
	t.Cleanup(func() { crypto.SetProcessEncryptor(nil) })
	previousTransport := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = previousTransport })
	requests := 0
	http.DefaultClient.Transport = cursorCatalogTransport(func(request *http.Request) (*http.Response, error) {
		requests++
		key, password, ok := request.BasicAuth()
		require.True(t, ok)
		require.Equal(t, "member-key", key)
		require.Empty(t, password)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"items":[{"id":"sonnet","displayName":"Sonnet"},{"id":"gpt-5","displayName":"GPT-5"}]}`)), Header: http.Header{}}, nil
	})
	pending, _, err := models.BeginCursorLogin(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.NoError(t, pending.Complete(db, r.Encryptor, "member-key", time.Now().Add(time.Hour)))
	listed, err := models.CursorModels(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	require.Equal(t, "gpt-5", listed[0].ID)
	require.Equal(t, "GPT-5", listed[0].Name)
	require.Equal(t, 1, requests)

	for _, test := range []struct {
		name  string
		orgID uuid.UUID
		owner uuid.UUID
	}{
		{name: "different organization", orgID: uuid.New(), owner: r.User},
		{name: "unconnected member", orgID: r.Organization.ID, owner: uuid.New()},
		{name: "unassigned task", orgID: r.Organization.ID},
	} {
		t.Run(test.name, func(t *testing.T) {
			listed, err := models.CursorModels(db, test.orgID, test.owner)
			require.NoError(t, err)
			require.Empty(t, listed)
			require.Equal(t, 1, requests)
		})
	}

	require.NoError(t, db.Model(&models.CursorConnection{}).Where("user_id = ?", r.User).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	listed, err = models.CursorModels(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.Empty(t, listed)
	require.Equal(t, 1, requests)
}

func TestCursorCatalogOwnerUsesTheTaskAssignment(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("cursor"), "", "")
	require.NoError(t, err)
	other := models.User{OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: "Task owner"}
	require.NoError(t, db.Create(&other).Error)
	order, err := factory.CreateWorkOrder(db, "Owned task", "", &r.User, []uuid.UUID{other.ID}, nil)
	require.NoError(t, err)
	owner, err := factory.ResolveCursorCatalogOwner(db, r.User, "")
	require.NoError(t, err)
	require.Equal(t, r.User, owner)
	owner, err = factory.ResolveCursorCatalogOwner(db, r.User, order.ID.String())
	require.NoError(t, err)
	require.Equal(t, other.ID, owner)
	require.NoError(t, order.ReplaceAssignees(db, nil))
	owner, err = factory.ResolveCursorCatalogOwner(db, r.User, order.ID.String())
	require.NoError(t, err)
	require.Equal(t, uuid.Nil, owner)
	_, err = factory.ResolveCursorCatalogOwner(db, uuid.New(), "")
	require.Error(t, err)
}
