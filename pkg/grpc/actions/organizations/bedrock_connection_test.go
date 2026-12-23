package organizations

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/bedrock"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"
)

type bedrockHTTPFunc func(*http.Request) (*http.Response, error)

func (f bedrockHTTPFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

type bedrockTestConnection struct {
	bedrock.Bedrock
	http core.HTTPContext
}

func (b bedrockTestConnection) Sync(ctx core.SyncContext) error {
	ctx.HTTP = b.http
	return b.Bedrock.Sync(ctx)
}

func TestBedrockConnectionValidatesAndKeepsTheWorkingKey(t *testing.T) {
	t.Setenv("SUPERPLANE_SELF_HOSTED", "yes")
	t.Setenv("SUPERPLANE_BILLING_ENABLED", "no")
	t.Setenv("AWS_REGION", "us-east-1")
	r := support.Setup(t)
	const provider = models.UsageProviderBedrock
	const target = "eu.anthropic.claude-sonnet-4-6"
	var keys []string
	r.Registry.Integrations[provider] = &bedrockTestConnection{http: bedrockHTTPFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "https://bedrock-runtime.eu-west-1.amazonaws.com/model/"+target+"/converse", req.URL.String())
		require.Equal(t, http.MethodPost, req.Method)
		_, hasDeadline := req.Context().Deadline()
		require.True(t, hasDeadline)
		key := req.Header.Get("Authorization")
		keys = append(keys, key)
		status := http.StatusUnauthorized
		if key == "Bearer fixture-working" {
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}
	org := r.Organization.ID.String()
	config, err := structpb.NewStruct(map[string]any{"region": "eu-west-1", "apiKey": "fixture-working", "models": target})
	require.NoError(t, err)
	_, err = CreateIntegration(t.Context(), r.Registry, nil, "", "", org, provider, provider, config)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	require.Empty(t, keys)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBedrock))
	created, err := CreateIntegration(t.Context(), r.Registry, nil, "", "", org, provider, provider, config)
	require.NoError(t, err)
	require.Equal(t, "ready", created.Integration.Status.State)
	require.Equal(t, "<redacted>", created.Integration.Spec.Configuration.AsMap()["apiKey"])
	id := created.Integration.Metadata.Id
	_, err = UpdateIntegration(t.Context(), r.Registry, nil, "", "", org, id, map[string]any{"apiKey": "fixture-rejected"}, "")
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	require.Contains(t, err.Error(), "rejected the API key")
	listed, err := ListBYOKLLMModels(t.Context(), r.Registry, org, &pb.ListBYOKLLMModelsRequest{Provider: provider})
	require.NoError(t, err)
	require.Equal(t, target, listed.GetSelected()[0].GetId())
	require.Len(t, keys, 2, "picker refresh must not send a verification request")
	updated, err := UpdateIntegration(t.Context(), r.Registry, nil, "", "", org, id, map[string]any{"apiKey": "<redacted>"}, "")
	require.NoError(t, err, "a rejected replacement must leave the original key in place")
	require.Equal(t, id, updated.Integration.Metadata.Id)
	require.Equal(t, []string{"Bearer fixture-working", "Bearer fixture-rejected", "Bearer fixture-working"}, keys)
}
