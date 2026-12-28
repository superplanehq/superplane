package grpc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

func TestFactoryHealthRestrictsRunDetails(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID.String()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, node := support.CreateFactoryAppWithOnRunTrigger(t, r, workspace.ID, "Check", "start")
	now := time.Now().UTC().Add(-time.Second)
	for _, result := range []string{models.CanvasRunResultFailed, models.CanvasRunResultFailed, models.CanvasRunResultPassed} {
		require.NoError(t, db.Create(&models.CanvasRun{
			WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID,
			State: models.CanvasRunStateFinished, Result: result, FinishedAt: &now,
		}).Error)
	}
	require.NoError(t, r.AuthService.CreateCustomRole(org, &authorization.RoleDefinition{
		Name: "metrics-task-reader", DomainType: models.DomainTypeOrganization,
		Permissions: []*authorization.Permission{{Resource: "work_orders", Action: "read"}},
	}))
	account, err := models.CreateAccount("Task reader", "metrics-task-reader@example.com")
	require.NoError(t, err)
	reader, err := models.CreateUser(r.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(reader.ID.String(), "metrics-task-reader", org, models.DomainTypeOrganization))
	service := NewFactoryService(r.Registry, r.Encryptor, r.AuthService, "")
	for _, tc := range []struct {
		name, user, scopes string
		showDetails        bool
	}{
		{name: "task reader role", user: reader.ID.String()},
		{name: "task read scope", user: r.User.String(), scopes: `["work_orders:read"]`},
		{name: "one canvas scope", user: r.User.String(), scopes: `["work_orders:read","canvases:read:` + canvas.ID.String() + `"]`},
		{name: "workspace-wide scopes", user: r.User.String(), scopes: `["work_orders:read","canvases:read"]`, showDetails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md := metadata.Pairs("x-user-id", tc.user)
			if tc.scopes != "" {
				md.Set(authentication.TokenScopesMetadataKey, tc.scopes)
			}
			ctx := context.WithValue(metadata.NewIncomingContext(t.Context(), md), authorization.OrganizationContextKey, org)
			report, err := service.DescribeFactoryHealth(ctx, &pb.DescribeFactoryHealthRequest{FactoryId: workspace.ID.String()})
			require.NoError(t, err)
			period := report.Current
			require.EqualValues(t, 3, period.Totals.FinishedRuns)
			require.EqualValues(t, 2, period.Totals.FailedRuns)
			require.Len(t, period.Automations, 1)
			require.Equal(t, !tc.showDetails, period.RunDetailsHidden)
			page, err := service.ListFactoryHealthFailures(ctx, &pb.ListFactoryHealthFailuresRequest{FactoryId: workspace.ID.String()})
			if tc.showDetails {
				require.NoError(t, err)
				require.Len(t, page.Failures, 2)
				require.Len(t, period.RecurringFailures, 1)
				require.NotEmpty(t, period.Automations[0].LatestSuccessRunId)
				return
			}
			require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
			require.Nil(t, page)
			require.Empty(t, period.RecurringFailures)
			require.Empty(t, period.Automations[0].LatestSuccessRunId)
			require.Nil(t, period.Automations[0].LatestSuccessAt)
			require.Empty(t, period.Automations[0].LatestFailure)
		})
	}
}

func TestFactoryPullRequestGatewayRoutes(t *testing.T) {
	mux := runtime.NewServeMux()
	require.NoError(t, pb.RegisterFactoriesHandlerServer(t.Context(), mux, &pb.UnimplementedFactoriesServer{}))

	for _, test := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodPost, "/api/v1/factories/factory-1/prs/pr-1/merge", http.StatusNotFound},
		{http.MethodGet, "/api/v1/factories/factory-1/prs/pr-1/mergeability", http.StatusNotImplemented},
	} {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(`{}`))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			assert.Equal(t, test.status, response.Code)
		})
	}
}
