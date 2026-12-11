package ecr

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/aws/common"
)

type ScanImage struct{}

type ScanImageConfiguration struct {
	Region      string `json:"region" mapstructure:"region"`
	Repository  string `json:"repository" mapstructure:"repository"`
	ImageDigest string `json:"imageDigest" mapstructure:"imageDigest"`
	ImageTag    string `json:"imageTag" mapstructure:"imageTag"`
}

type ScanImageMetadata struct {
	Region      string `json:"region" mapstructure:"region"`
	Repository  string `json:"repository" mapstructure:"repository"`
	ImageDigest string `json:"imageDigest" mapstructure:"imageDigest"`
}

func (c *ScanImage) Name() string {
	return "aws.ecr.scanImage"
}

func (c *ScanImage) Label() string {
	return "ECR • Scan Image"
}

func (c *ScanImage) Description() string {
	return "Scan an ECR image for vulnerabilities"
}

func (c *ScanImage) Documentation() string {
	return `The Scan Image component scans an ECR image for vulnerabilities.

## Use Cases

- **Security automation**: Scan images for vulnerabilities
- **Compliance checks**: Validate images against severity thresholds
- **Reporting**: Capture scan summaries and findings for audits

## Configuration

- **Region**: AWS region of the ECR repository
- **Repository**: ECR repository name or ARN
- **Image Digest**: Digest of the image (optional)
- **Image Tag**: Tag of the image (optional)

At least one of **Image Digest** or **Image Tag** is required. If both are provided, the request includes both.`
}

func (c *ScanImage) Icon() string {
	return "aws"
}

func (c *ScanImage) Color() string {
	return "gray"
}

func (c *ScanImage) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *ScanImage) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:     "region",
			Label:    "Region",
			Type:     configuration.FieldTypeSelect,
			Required: true,
			Default:  "us-east-1",
			TypeOptions: &configuration.TypeOptions{
				Select: &configuration.SelectTypeOptions{
					Options: common.AllRegions,
				},
			},
		},
		{
			Name:        "repository",
			Label:       "Repository",
			Type:        configuration.FieldTypeIntegrationResource,
			Required:    true,
			Description: "ECR repository name or ARN",
			VisibilityConditions: []configuration.VisibilityCondition{
				{
					Field:  "region",
					Values: []string{"*"},
				},
			},
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type: "ecr.repository",
					Parameters: []configuration.ParameterRef{
						{
							Name: "region",
							ValueFrom: &configuration.ParameterValueFrom{
								Field: "region",
							},
						},
					},
				},
			},
		},
		{
			Name:        "imageDigest",
			Label:       "Image Digest",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Placeholder: "sha256:...",
			VisibilityConditions: []configuration.VisibilityCondition{
				{
					Field:  "region",
					Values: []string{"*"},
				},
				{
					Field:  "repository",
					Values: []string{"*"},
				},
			},
		},
		{
			Name:        "imageTag",
			Label:       "Image Tag",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Placeholder: "latest",
			VisibilityConditions: []configuration.VisibilityCondition{
				{
					Field:  "region",
					Values: []string{"*"},
				},
				{
					Field:  "repository",
					Values: []string{"*"},
				},
			},
		},
	}
}

func (c *ScanImage) Setup(ctx core.SetupContext) error {
	var config GetImageConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	region := strings.TrimSpace(config.Region)
	if region == "" {
		return fmt.Errorf("region is required")
	}

	if strings.TrimSpace(config.Repository) == "" {
		return fmt.Errorf("repository is required")
	}

	if strings.TrimSpace(config.ImageDigest) == "" && strings.TrimSpace(config.ImageTag) == "" {
		return fmt.Errorf("image digest or image tag is required")
	}

	return nil
}

func (c *ScanImage) Execute(ctx core.ExecutionContext) error {
	var config GetImageConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	creds, err := common.CredentialsFromInstallation(ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to get AWS credentials: %w", err)
	}

	client := NewClient(ctx.HTTP, creds, config.Region)
	response, err := client.ScanImage(config.Repository, config.ImageDigest, config.ImageTag)
	if err != nil {
		return fmt.Errorf("failed to scan image: %w", err)
	}

	//
	// If the scan is not complete, poll for findings every 10 seconds.
	//
	if response.ScanStatus.Status != "COMPLETE" {
		err = ctx.Metadata.Set(ScanImageMetadata{
			Region:      config.Region,
			Repository:  config.Repository,
			ImageDigest: config.ImageDigest,
		})

		if err != nil {
			return fmt.Errorf("failed to set metadata: %w", err)
		}

		return ctx.Requests.ScheduleActionCall(
			"pollFindings",
			map[string]any{},
			10*time.Second,
		)
	}

	findings, err := client.DescribeImageScanFindings(config.Repository, config.ImageDigest, config.ImageTag)
	if err != nil {
		return fmt.Errorf("failed to describe image scan findings: %w", err)
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		"aws.ecr.image.scanFindings",
		[]any{findings},
	)
}

func (c *ScanImage) RunnerAction() core.CallableIntegrationAction {
	return common.RunnerAction{ID: c.Name(), Summary: "Start an ECR image scan. Use getImageScanFindings to check status and findings.", Fields: c.Configuration(),
		Definition: core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("AWSScanStart", map[string]any{
			"imageId":         map[string]any{"type": "object", "properties": map[string]any{"imageDigest": map[string]any{"type": "string"}, "imageTag": map[string]any{"type": "string"}}},
			"imageScanStatus": map[string]any{"type": "object", "properties": map[string]any{"status": map[string]any{"type": "string"}}},
		}, "imageId", "imageScanStatus")},
		Invoke: func(ctx core.ActionCallContext) (any, error) {
			var config GetImageConfiguration
			if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
				return nil, &core.ActionInputError{Err: err}
			}
			if strings.TrimSpace(config.ImageDigest) == "" && strings.TrimSpace(config.ImageTag) == "" {
				return nil, &core.ActionInputError{Err: fmt.Errorf("image digest or image tag is required")}
			}
			creds, err := common.CredentialsFromInstallation(ctx.Integration)
			if err != nil {
				return nil, err
			}
			return NewClient(ctx.HTTP, creds, config.Region).ScanImage(config.Repository, config.ImageDigest, config.ImageTag)
		},
	}
}

func (c *ScanImage) Hooks() []core.Hook {
	return []core.Hook{
		{
			Name: "pollFindings",
			Type: core.HookTypeInternal,
		},
	}
}

func (c *ScanImage) HandleHook(ctx core.ActionHookContext) error {
	switch ctx.Name {
	case "pollFindings":
		return c.pollFindings(ctx)

	default:
		return fmt.Errorf("unknown action: %s", ctx.Name)
	}
}

func (c *ScanImage) pollFindings(ctx core.ActionHookContext) error {
	metadata := ScanImageMetadata{}
	err := mapstructure.Decode(ctx.Metadata.Get(), &metadata)
	if err != nil {
		return fmt.Errorf("failed to decode metadata: %w", err)
	}

	creds, err := common.CredentialsFromInstallation(ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to get AWS credentials: %w", err)
	}

	client := NewClient(ctx.HTTP, creds, metadata.Region)
	findings, err := client.DescribeImageScanFindings(metadata.Repository, metadata.ImageDigest, "")
	if err != nil {
		return fmt.Errorf("failed to describe image scan findings: %w", err)
	}

	if findings.ImageScanStatus.Status != "COMPLETE" {
		return ctx.Requests.ScheduleActionCall(
			"pollFindings",
			map[string]any{},
			10*time.Second,
		)
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		"aws.ecr.image.scanFindings",
		[]any{findings},
	)
}

func (c *ScanImage) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (c *ScanImage) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (c *ScanImage) Cleanup(ctx core.SetupContext) error {
	return nil
}
