package workspaces

import (
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func DescribeStageRun(ctx core.CommandContext, workspaceID, runID string) (openapi_client.FactoriesFactoryStageRun, *http.Response, error) {
	response, httpResponse, err := ctx.API.FactoriesAPI.FactoriesDescribeFactoryStageRun(ctx.Context, workspaceID, runID).Execute()
	if err != nil {
		return openapi_client.FactoriesFactoryStageRun{}, httpResponse, err
	}
	stage := response.GetRun()
	run := stage.GetRun()
	if run.GetId() != runID || run.GetCanvasId() == "" {
		return stage, httpResponse, fmt.Errorf("server did not return the requested workspace run")
	}
	return stage, httpResponse, nil
}
