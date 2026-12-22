package me

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	orgpb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

type cursorCatalogTransport func(*http.Request) (*http.Response, error)

func (f cursorCatalogTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func connectCursorCatalogMember(t *testing.T, r *support.ResourceRegistry, owner uuid.UUID) *models.CursorConnection {
	t.Helper()
	db := database.DB(t.Context())
	attempt, started, err := models.BeginCursorLogin(db, r.Organization.ID, owner, time.Now())
	require.NoError(t, err)
	require.True(t, started)
	ciphertext, err := r.Encryptor.Encrypt(t.Context(), []byte(cursorFixtureCredential+"-"+owner.String()), []byte(attempt.ID.String()))
	require.NoError(t, err)
	require.NoError(t, attempt.CompleteLogin(db, ciphertext, time.Now().Add(time.Hour), time.Now()))
	return attempt
}

func cursorCatalogMemberContext(ctx context.Context, orgID, ownerID uuid.UUID) context.Context {
	return metadata.NewIncomingContext(ctx, metadata.Pairs("x-organization-id", orgID.String(), "x-user-id", ownerID.String()))
}

func cursorCatalogResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestCursorCatalogRefreshSharesLeaseAndFencesDisconnect(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	connectCursorCatalogMember(t, r, r.User)
	other := support.CreateUser(t, r, orgID)
	connectCursorCatalogMember(t, r, other.ID)
	factory, err := models.CreateFactory(db, orgID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Choose a model", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	request := &orgpb.ListSelectableLLMModelsRequest{Provider: "cursor", FundingSource: "subscription", FactoryId: factory.ID.String(), OrderId: order.ID.String()}
	read := func(want string) {
		t.Helper()
		response, err := organizations.ListSelectableLLMModels(ctx, nil, orgID.String(), request)
		require.NoError(t, err)
		require.Equal(t, want, response.EffectiveDefaultModelId)
		resolved, err := models.ResolveFactoryCursorSubscriptionModel(db, factory, r.User, request.OrderId, "")
		if want == "" {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		require.Equal(t, want, resolved)
	}
	var calls atomic.Int32
	var otherCalls atomic.Int32
	started := make(chan struct{}, 1)
	pause, resume := context.WithCancel(t.Context())
	defer resume()
	client := &http.Client{Transport: cursorCatalogTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") == "Bearer "+cursorFixtureCredential+"-"+other.ID.String() {
			otherCalls.Add(1)
			return cursorCatalogResponse(http.StatusOK, `{"items":[{"id":"other-model","isDefault":true},{"id":"gpt-shared"}]}`), nil
		}
		if req.Header.Get("Authorization") != "Bearer "+cursorFixtureCredential+"-"+r.User.String() {
			return cursorCatalogResponse(http.StatusUnauthorized, ""), nil
		}
		if calls.Add(1) == 2 {
			started <- struct{}{}
			select {
			case <-pause.Done():
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return cursorCatalogResponse(http.StatusOK, `{"items":[{"id":"cursor-model","isDefault":true,"displayName":"Cursor Model"},{"id":"gpt-shared"}]}`), nil
	})}
	service := NewCursorCatalogs(client, r.Encryptor)
	_, err = service.Refresh(cursorCatalogMemberContext(t.Context(), orgID, other.ID))
	require.NoError(t, err)
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{other.ID}))
	read("other-model")
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{r.User}))
	result, err := service.Refresh(ctx)
	require.NoError(t, err)
	require.Equal(t, "refreshed", result.Status)
	require.NotNil(t, result.ObservedAt)
	done := make(chan error, 1)
	go func() { _, err := service.Refresh(ctx); done <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("refresh did not reach the provider")
	}
	replica := NewCursorCatalogs(client, r.Encryptor)
	result, err = replica.Refresh(ctx)
	require.NoError(t, err)
	require.Equal(t, "refreshing", result.Status)
	for range 5 {
		read("cursor-model")
	}
	require.EqualValues(t, 2, calls.Load())
	cleanup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err = NewCursorLogins().Disconnect(cleanup)
	require.NoError(t, err, "disconnect must not wait for the provider")
	read("")
	resume()
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(<-done))
	read("")
	connectCursorCatalogMember(t, r, r.User)
	read("")
	result, err = replica.Refresh(ctx)
	require.NoError(t, err)
	require.Equal(t, "refreshing", result.Status, "reconnect must not start work under the old lease")
	connection, err := models.FindCursorConnection(db, orgID, r.User)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).UpdateColumn("catalog_refresh_until", time.Now().Add(-time.Second)).Error)
	_, err = replica.Refresh(ctx)
	require.NoError(t, err)
	read("cursor-model")
	support.SetHostedDefaultModel(t, "hosted-model")
	require.NoError(t, models.DisableExperimentalFeature(orgID, features.FeatureCursor))
	read("")
	_, err = replica.Refresh(ctx)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	require.EqualValues(t, 3, calls.Load())
	require.EqualValues(t, 1, otherCalls.Load())
	_, err = NewCursorLogins().Disconnect(ctx)
	require.NoError(t, err)
}

func TestCursorCatalogRefreshOutageTimeoutAndCancellationKeepSnapshot(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	connection := connectCursorCatalogMember(t, r, r.User)
	var calls int
	mode := "outage"
	entered := make(chan struct{}, 1)
	client := &http.Client{Transport: cursorCatalogTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		switch mode {
		case "outage":
			return cursorCatalogResponse(http.StatusServiceUnavailable, "private-provider-error"), nil
		case "wait":
			entered <- struct{}{}
			<-req.Context().Done()
			return nil, req.Context().Err()
		case "unauthorized":
			return cursorCatalogResponse(http.StatusUnauthorized, "private-provider-error"), nil
		default:
			return cursorCatalogResponse(http.StatusOK, `{"items":[{"id":"cursor-model","isDefault":true}]}`), nil
		}
	})}
	service := NewCursorCatalogs(client, r.Encryptor)
	_, err := service.Refresh(ctx)
	require.Equal(t, codes.Unavailable, grpcerrors.Code(err))
	selection, err := models.SelectableCursorModels(db, orgID, nil, r.User, "")
	require.NoError(t, err)
	require.Equal(t, models.CursorCatalogRetryLater, selection.Status)
	require.Empty(t, selection.Models)
	require.NoError(t, db.Model(connection).UpdateColumn("catalog_retry_at", time.Now().Add(-time.Second)).Error)
	mode = ""
	_, err = service.Refresh(ctx)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).UpdateColumn("catalog_observed_at", time.Now().Add(-16*time.Minute)).Error)
	previous, err := models.FindCursorConnection(db, orgID, r.User)
	require.NoError(t, err)
	mode = "outage"
	_, err = service.Refresh(ctx)
	require.Equal(t, codes.Unavailable, grpcerrors.Code(err))
	require.NotContains(t, err.Error(), "private-provider-error")
	selection, err = models.SelectableCursorModels(db, orgID, nil, r.User, "")
	require.NoError(t, err)
	require.Equal(t, models.CursorCatalogReady, selection.Status)
	require.Equal(t, "cursor-model", selection.DefaultModelID)
	checkCooldown := func(wantCalls int) {
		t.Helper()
		response, err := service.Refresh(ctx)
		require.NoError(t, err)
		require.Equal(t, "retry_later", response.Status)
		require.WithinDuration(t, *previous.CatalogObservedAt, response.ObservedAt.AsTime(), time.Microsecond)
		require.WithinDuration(t, time.Now().Add(30*time.Second), response.RetryAt.AsTime(), 2*time.Second)
		require.Equal(t, wantCalls, calls)
		require.NoError(t, db.Model(connection).UpdateColumn("catalog_retry_at", time.Now().Add(-time.Second)).Error)
	}
	checkCooldown(3)
	mode = "wait"
	client.Timeout = 200 * time.Millisecond
	_, err = service.Refresh(ctx)
	require.Equal(t, codes.Unavailable, grpcerrors.Code(err))
	<-entered
	checkCooldown(4)
	client.Timeout = 0
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := service.Refresh(requestCtx); done <- err }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("refresh did not reach the provider")
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	checkCooldown(5)
	mode = "unauthorized"
	_, err = service.Refresh(ctx)
	require.Equal(t, codes.Unavailable, grpcerrors.Code(err))
	response, err := service.Refresh(ctx)
	require.NoError(t, err)
	require.Equal(t, "retry_later", response.Status)
	require.Nil(t, response.ObservedAt, "provider revocation invalidates the prior entitlement")
	selection, err = models.SelectableCursorModels(db, orgID, nil, r.User, "")
	require.NoError(t, err)
	require.Equal(t, models.CursorCatalogRetryLater, selection.Status)
	require.Empty(t, selection.Models)
	_, err = service.Refresh(authentication.SetSupportSessionInMetadata(ctx))
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	require.Equal(t, 6, calls)
}

func TestCursorCatalogRefreshLimitsProviderConcurrencyAcrossServices(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	const maxActive = 8
	contexts := make([]context.Context, maxActive+1)
	for i := range contexts {
		member := support.CreateUser(t, r, r.Organization.ID)
		connectCursorCatalogMember(t, r, member.ID)
		contexts[i] = cursorCatalogMemberContext(t.Context(), r.Organization.ID, member.ID)
	}
	entered := make(chan struct{}, len(contexts))
	pause, resume := context.WithCancel(t.Context())
	var active sync.WaitGroup
	defer func() { resume(); active.Wait() }()
	client := &http.Client{Transport: cursorCatalogTransport(func(req *http.Request) (*http.Response, error) {
		entered <- struct{}{}
		select {
		case <-pause.Done():
			return cursorCatalogResponse(http.StatusOK, `{"items":[]}`), nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	})}
	done := make(chan error, maxActive)
	for _, ctx := range contexts[:maxActive] {
		active.Go(func() { _, err := NewCursorCatalogs(client, r.Encryptor).Refresh(ctx); done <- err })
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for range maxActive {
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("refresh stopped before all provider slots were active: %v", err)
		case <-timer.C:
			t.Fatal("provider did not reach expected concurrency")
		}
	}
	ctx, cancel := context.WithTimeout(contexts[maxActive], time.Second)
	defer cancel()
	_, err := NewCursorCatalogs(client, r.Encryptor).Refresh(ctx)
	require.Equal(t, codes.ResourceExhausted, grpcerrors.Code(err))
	require.Empty(t, entered)
	resume()
	for range maxActive {
		require.NoError(t, <-done)
	}
	_, err = NewCursorCatalogs(client, r.Encryptor).Refresh(contexts[maxActive])
	require.NoError(t, err, "process saturation must not leave a claim for the rejected member")
}
