package prometheus

import (
	"fmt"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

func (*Query) CallDefinition() core.ActionCallDefinition      { return queryDefinition() }
func (*QueryRange) CallDefinition() core.ActionCallDefinition { return queryDefinition() }

func queryDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: core.ObjectCallSchema("GCPPrometheusResult", map[string]any{
		"resultType": map[string]any{"type": "string"}, "result": map[string]any{}, "seriesCount": map[string]any{"type": "number"},
	}, "resultType", "result", "seriesCount")}
}

func (*Query) Call(ctx core.ActionCallContext) (any, error) {
	input := ctx.Configuration.(map[string]any)
	query, _ := input["query"].(string)
	if strings.TrimSpace(query) == "" {
		return nil, &core.ActionInputError{Err: fmt.Errorf("query is required")}
	}
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	if err := common.ValidateResourceSegments(client.ProjectID()); err != nil {
		return nil, err
	}
	return runQuery(ctx.Context, client, instantQueryURL(client.ProjectID(), query))
}

func (*QueryRange) Call(ctx core.ActionCallContext) (any, error) {
	var spec QueryRangeSpec
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := validateRangeSpec(spec); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	if err := common.ValidateResourceSegments(client.ProjectID()); err != nil {
		return nil, err
	}
	return runQuery(ctx.Context, client, rangeQueryURL(client.ProjectID(), strings.TrimSpace(spec.Query), strings.TrimSpace(spec.Start), strings.TrimSpace(spec.End), strings.TrimSpace(spec.Step)))
}
