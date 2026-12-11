package storage

import (
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

var bucketSchema = common.StringFieldsSchema("GCPBucket", "id", "name", "location", "locationType", "storageClass", "selfLink", "consoleUrl")

func (*CreateBucket) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: bucketSchema}
}

func (*GetBucket) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: bucketSchema}
}

func (*DeleteBucket) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("GCPBucketDeletion", map[string]any{
		"name": map[string]any{"type": "string"}, "deleted": map[string]any{"type": "boolean"},
	}, "name", "deleted")}
}

func (*CreateBucket) Call(ctx core.ActionCallContext) (any, error) {
	var spec CreateBucketSpec
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := common.ValidateResourceSegments(spec.Name, spec.Location); err != nil {
		return nil, err
	}
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	body := bucketRequest(spec)
	if spec.UniformBucketLevelAccess != nil {
		body["iamConfiguration"] = map[string]any{"uniformBucketLevelAccess": map[string]any{"enabled": *spec.UniformBucketLevelAccess}}
	}
	bucket, err := createBucket(ctx.Context, client, client.ProjectID(), body)
	if err != nil {
		return nil, err
	}
	return bucketPayload(bucket), nil
}

func (*GetBucket) Call(ctx core.ActionCallContext) (any, error) {
	name, _ := ctx.Configuration.(map[string]any)["bucket"].(string)
	if err := common.ValidateResourceSegments(name); err != nil {
		return nil, err
	}
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	bucket, err := getBucket(ctx.Context, client, name)
	if err != nil {
		return nil, err
	}
	return bucketPayload(bucket), nil
}

func (*DeleteBucket) Call(ctx core.ActionCallContext) (any, error) {
	name, _ := ctx.Configuration.(map[string]any)["bucket"].(string)
	if err := common.ValidateResourceSegments(name); err != nil {
		return nil, err
	}
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	if err := deleteBucket(ctx.Context, client, name); err != nil && !common.IsNotFoundError(err) {
		return nil, err
	}
	return map[string]any{"name": name, "deleted": true}, nil
}
