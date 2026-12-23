package bedrock

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/bedrock"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
)

func init() { registry.RegisterIntegration(models.UsageProviderBedrock, &Bedrock{}) }

type Bedrock struct{}

func (*Bedrock) Name() string        { return models.UsageProviderBedrock }
func (*Bedrock) Label() string       { return "Amazon Bedrock" }
func (*Bedrock) Icon() string        { return "key" }
func (*Bedrock) Description() string { return "Run workspace agents with your Amazon Bedrock API key" }
func (*Bedrock) Instructions() string {
	return "Enter the AWS Region, an Amazon Bedrock API key, and the model or inference profile IDs."
}
func (*Bedrock) Configuration() []configuration.Field {
	return []configuration.Field{
		{Name: "region", Label: "AWS Region", Type: configuration.FieldTypeString, Required: true},
		{Name: "apiKey", Label: "API key", Type: configuration.FieldTypeString, Required: true, Sensitive: true},
		{Name: "models", Label: "Model or inference profile IDs", Type: configuration.FieldTypeText, Required: true},
	}
}

func (*Bedrock) Actions() []core.Action                       { return nil }
func (*Bedrock) Triggers() []core.Trigger                     { return nil }
func (*Bedrock) Hooks() []core.Hook                           { return nil }
func (*Bedrock) HandleHook(core.IntegrationHookContext) error { return nil }
func (*Bedrock) Cleanup(core.IntegrationCleanupContext) error { return nil }
func (*Bedrock) HandleRequest(core.HTTPRequestContext)        {}

func (*Bedrock) Sync(ctx core.SyncContext) error {
	config, _ := ctx.Configuration.(map[string]any)
	for name := range config {
		switch name {
		case "apiKey", "region", "models":
		default:
			return fmt.Errorf("Amazon Bedrock accepts only an API key, AWS Region, and model IDs")
		}
	}
	region, _ := config["region"].(string)
	endpoint, err := bedrock.Endpoint(region)
	if err != nil {
		return err
	}
	raw, _ := config["models"].(string)
	targets := bedrock.Targets(raw)
	if len(targets) == 0 || len(targets) > 10 {
		return fmt.Errorf("enter one to ten model or inference profile IDs")
	}
	for _, id := range targets {
		if !bedrock.ValidTarget(region, id) {
			return fmt.Errorf("use supported inference profile IDs or foundation-model ARNs for the selected Region")
		}
	}
	key, err := ctx.Integration.GetConfig("apiKey")
	if err != nil || strings.TrimSpace(string(key)) == "" {
		return fmt.Errorf("enter an Amazon Bedrock API key")
	}
	// Verify the first configured target with a small tool-capable Converse request.
	if err := verify(ctx.HTTP, endpoint, targets[0], strings.TrimSpace(string(key))); err != nil {
		return err
	}
	ctx.Integration.Ready()
	return nil
}

func verify(client core.HTTPContext, endpoint, model, key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	body := `{"messages":[{"role":"user","content":[{"text":"Reply OK."}]}],"inferenceConfig":{"maxTokens":8},"toolConfig":{"tools":[{"toolSpec":{"name":"check","description":"Check availability","inputSchema":{"json":{"type":"object","properties":{}}}}}]}}`
	req, err := http.NewRequestWithContext(core.WithCredentialRedirectPolicy(ctx), http.MethodPost, endpoint+"/model/"+url.PathEscape(model)+"/converse", strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("could not prepare the Amazon Bedrock connection check")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach Amazon Bedrock in the selected Region")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return fmt.Errorf("Amazon Bedrock rejected the API key. Check the key and its expiry")
	case http.StatusForbidden:
		return fmt.Errorf("Amazon Bedrock denied access. Check the API key, its expiry, and its permissions for the first target")
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		return fmt.Errorf("the first model or inference profile is unavailable in the selected Region")
	default:
		return fmt.Errorf("Amazon Bedrock could not verify the connection (HTTP %d). Try again", resp.StatusCode)
	}
}

func (*Bedrock) ListResources(resource string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	if resource != "model" {
		return nil, nil
	}
	raw, err := ctx.Integration.GetConfig("models")
	if err != nil {
		return nil, err
	}
	var resources []core.IntegrationResource
	for _, id := range bedrock.Targets(string(raw)) {
		resources = append(resources, core.IntegrationResource{Type: resource, Name: id, ID: id})
	}
	return resources, nil
}

func (*Bedrock) ResolveSecrets(ctx core.IntegrationSecretContext) (core.IntegrationSecrets, error) {
	key, err := ctx.Integration.GetConfig("apiKey")
	if err != nil || strings.TrimSpace(string(key)) == "" {
		return core.IntegrationSecrets{}, fmt.Errorf("replace the Amazon Bedrock API key")
	}
	region, err := ctx.Integration.GetConfig("region")
	if err != nil {
		return core.IntegrationSecrets{}, fmt.Errorf("set the AWS Region on the Amazon Bedrock connection")
	}
	return core.IntegrationSecrets{Values: map[string][]byte{
		bedrock.KeyEnv: []byte(strings.TrimSpace(string(key))), bedrock.RegionEnv: region,
	}}, nil
}
