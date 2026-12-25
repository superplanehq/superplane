package workspaces

import (
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func DescribeStageRun(ctx core.CommandContext, workspaceID, runID string) (openapi_client.FactoriesFactoryStageRun, *http.Response, error) {
	response, httpResponse, err := describeStageRun(ctx, workspaceID, runID, false)
	if err != nil {
		return openapi_client.FactoriesFactoryStageRun{}, httpResponse, err
	}
	return response.GetRun(), httpResponse, nil
}

func TraceStageRun(ctx core.CommandContext, workspaceID, runID string) (*openapi_client.FactoriesDescribeFactoryStageRunResponse, error) {
	response, _, err := describeStageRun(ctx, workspaceID, runID, true)
	return response, err
}

func describeStageRun(ctx core.CommandContext, workspaceID, runID string, trace bool) (*openapi_client.FactoriesDescribeFactoryStageRunResponse, *http.Response, error) {
	var response *openapi_client.FactoriesDescribeFactoryStageRunResponse
	var httpResponse *http.Response
	var err error
	switch {
	case !trace:
		response, httpResponse, err = ctx.API.FactoriesAPI.FactoriesDescribeFactoryStageRun(ctx.Context, workspaceID, runID).ExactRun(true).Execute()
	case workspaceID == "":
		response, httpResponse, err = ctx.API.FactoriesAPI.FactoriesDescribeFactoryStageRunById(ctx.Context, runID).Execute()
	default:
		response, httpResponse, err = ctx.API.FactoriesAPI.FactoriesDescribeFactoryStageRun(ctx.Context, workspaceID, runID).
			IncludeQueued(true).IncludeTrace(true).Execute()
	}
	if err != nil {
		return nil, httpResponse, err
	}
	stage := response.GetRun()
	run := stage.GetRun()
	if run.GetId() == runID && run.GetCanvasId() != "" {
		return response, httpResponse, nil
	}
	correlation := response.GetTrace()
	if trace && response.GetQueuedAutomationId() != "" && correlation.GetQueueItemId() == runID {
		return response, httpResponse, nil
	}
	return nil, httpResponse, fmt.Errorf("server did not return the requested workspace run")
}
