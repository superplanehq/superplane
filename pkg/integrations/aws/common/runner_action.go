package common

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type RunnerAction struct {
	ID         string
	Summary    string
	Fields     []configuration.Field
	Definition core.ActionCallDefinition
	Invoke     func(core.ActionCallContext) (any, error)
}

func (a RunnerAction) Name() string                              { return a.ID }
func (a RunnerAction) Description() string                       { return a.Summary }
func (a RunnerAction) Configuration() []configuration.Field      { return a.Fields }
func (a RunnerAction) CallDefinition() core.ActionCallDefinition { return a.Definition }
func (a RunnerAction) Call(ctx core.ActionCallContext) (any, error) {
	return a.Invoke(ProtectRunnerCall(ctx))
}

func ProtectRunnerCall(ctx core.ActionCallContext) core.ActionCallContext {
	ctx.HTTP = awsRunnerHTTP{underlying: ctx.HTTP}
	return ctx
}

type awsRunnerHTTP struct{ underlying core.HTTPContext }

var awsServiceHost = regexp.MustCompile(`^(?:(?:api\.ecr|aps|aps-workspaces|codeartifact|codepipeline|ec2|ecs|elasticloadbalancing|lambda|logs|monitoring|sns|sqs|ssm)\.[a-z]{2}(?:-[a-z0-9]+)+-[0-9]+|route53|iam)\.amazonaws\.com(?:\.cn)?$`)

func (h awsRunnerHTTP) Do(req *http.Request) (*http.Response, error) {
	// Some canvas clients accept URLs or construct endpoints from a region. A
	// runner must never send the role's signed headers to a caller-chosen host.
	if req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Port() != "" || req.Host != req.URL.Host || !awsServiceHost.MatchString(strings.ToLower(req.URL.Host)) {
		return nil, &core.ActionInputError{Err: fmt.Errorf("use an AWS service endpoint")}
	}
	return h.underlying.Do(core.WithoutHTTPRedirects(req))
}

func CallStringField(name, description string, required bool) configuration.Field {
	return configuration.Field{Name: name, Description: description, Type: configuration.FieldTypeString, Required: required}
}

func CallRegionField() configuration.Field {
	return configuration.Field{Name: "region", Description: "AWS region", Type: configuration.FieldTypeSelect, Required: true,
		TypeOptions: &configuration.TypeOptions{Select: &configuration.SelectTypeOptions{Options: AllRegions}}}
}
