package grpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

type erringPermissionChecker struct {
	err error
}

func (c erringPermissionChecker) CheckOrganizationPermission(_ context.Context, _, _, _, _ string) (bool, error) {
	return false, c.err
}

type denyingPermissionChecker struct{}

func (denyingPermissionChecker) CheckOrganizationPermission(_ context.Context, _, _, _, _ string) (bool, error) {
	return false, nil
}

func TestGatewayAuthorizationMiddlewareReturnsJSONErrorOnAuthorizationFailure(t *testing.T) {
	t.Parallel()

	authorizer := authorization.NewGatewayAuthorizer(erringPermissionChecker{err: errors.New("db down")})
	middleware := GatewayAuthorizationMiddleware(authorizer)

	called := false
	handler := middleware(func(_ http.ResponseWriter, _ *http.Request, _ map[string]string) {
		called = true
	})

	r := httptest.NewRequest(http.MethodGet, "/api/v1/actions", nil)
	r.Header.Set("x-user-id", "22222222-2222-4222-8222-222222222222")
	r.Header.Set("x-organization-id", "11111111-1111-4111-8111-111111111111")

	rec := httptest.NewRecorder()
	require.NotPanics(t, func() {
		handler(rec, r, nil)
	})

	assert.False(t, called)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "internal error", body["message"])
}

func TestGatewayAuthorizationMiddlewareReturnsNotFoundWhenPermissionDenied(t *testing.T) {
	t.Parallel()

	authorizer := authorization.NewGatewayAuthorizer(denyingPermissionChecker{})
	middleware := GatewayAuthorizationMiddleware(authorizer)

	called := false
	handler := middleware(func(_ http.ResponseWriter, _ *http.Request, _ map[string]string) {
		called = true
	})

	r := httptest.NewRequest(http.MethodGet, "/api/v1/actions", nil)
	r.Header.Set("x-user-id", "22222222-2222-4222-8222-222222222222")
	r.Header.Set("x-organization-id", "11111111-1111-4111-8111-111111111111")

	rec := httptest.NewRecorder()
	require.NotPanics(t, func() {
		handler(rec, r, nil)
	})

	assert.False(t, called)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "Not found", body["message"])
}

func TestGatewayAuthorizationMiddlewareDeniesCanvasDeletionAfterRoleDowngrade(t *testing.T) {
	// Shared fixtures truncate the disposable test database, so this test stays sequential.
	r := support.Setup(t)
	defer r.Close()
	orgID := r.Organization.ID.String()
	maintainer := support.CreateUser(t, r, r.Organization.ID)
	require.NoError(t, r.AuthService.AssignRole(maintainer.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	svc := newTestCanvasService(r)
	authorizer := authorization.NewGatewayAuthorizer(r.AuthService)
	called := false
	var deletionError error
	handler := GatewayAuthorizationMiddleware(authorizer)(func(w http.ResponseWriter, req *http.Request, params map[string]string) {
		called = true
		_, deletionError = svc.DeleteCanvas(req.Context(), &pb.DeleteCanvasRequest{Id: params["id"]})
		if deletionError != nil {
			writeGatewayHTTPError(req.Context(), w, deletionError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	deleteCanvas := func(id uuid.UUID) *httptest.ResponseRecorder {
		called = false
		deletionError = nil
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/canvases/"+id.String(), nil)
		// Supply the dummy identity at the existing authenticated middleware boundary.
		req.Header.Set("x-user-id", maintainer.ID.String())
		req.Header.Set("x-organization-id", orgID)
		rec := httptest.NewRecorder()
		handler(rec, req, map[string]string{"id": id.String()})
		return rec
	}

	// Prime the same gateway without deleting a canvas.
	rec := deleteCanvas(uuid.New())
	require.True(t, called)
	code, _, ok := grpcerrors.HandlerStatus(deletionError)
	require.True(t, ok)
	require.Equal(t, codes.NotFound, code)
	require.Equal(t, http.StatusNotFound, rec.Code)

	require.NoError(t, r.AuthService.AssignRole(maintainer.ID.String(), models.RoleOrgOperator, orgID, models.DomainTypeOrganization))
	allowed, err := r.AuthService.CheckOrganizationPermission(t.Context(), maintainer.ID.String(), orgID, "canvases", "delete")
	require.NoError(t, err)
	require.False(t, allowed)

	rec = deleteCanvas(canvas.ID)
	assert.False(t, called, "authorization must stop the deletion handler")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	db := database.DB(t.Context())
	stored, err := models.FindCanvasInTransaction(db, r.Organization.ID, canvas.ID)
	assert.NoError(t, err, "denied deletion must leave the canvas active")
	if stored != nil {
		assert.False(t, stored.DeletedAt.Valid)
	}
	var persisted models.Canvas
	require.NoError(t, db.Unscoped().First(&persisted, "id = ?", canvas.ID).Error)
	assert.False(t, persisted.DeletedAt.Valid, "denied deletion must not set the soft-delete timestamp")

	// Restore the maintainer grant and verify successful deletion through the same gateway.
	require.NoError(t, r.AuthService.AssignRole(maintainer.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
	rec = deleteCanvas(canvas.ID)
	assert.True(t, called)
	require.NoError(t, deletionError)
	assert.Equal(t, http.StatusOK, rec.Code)
	_, err = models.FindCanvasInTransaction(db, r.Organization.ID, canvas.ID)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, db.Unscoped().First(&persisted, "id = ?", canvas.ID).Error)
	assert.True(t, persisted.DeletedAt.Valid)
}
