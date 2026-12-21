package grpc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/stretchr/testify/require"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

type stageRunRouteServer struct {
	pb.UnimplementedFactoriesServer
}

func (stageRunRouteServer) ListFactoryStageRunSummaries(context.Context, *pb.ListFactoryStageRunSummariesRequest) (*pb.ListFactoryStageRunSummariesResponse, error) {
	return &pb.ListFactoryStageRunSummariesResponse{}, nil
}

func TestFactoryStageRunSummaryRoute(t *testing.T) {
	mux := runtime.NewServeMux()
	require.NoError(t, pb.RegisterFactoriesHandlerServer(t.Context(), mux, stageRunRouteServer{}))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/factories/workspace/stage-runs/summary", nil))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
}
