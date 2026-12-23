package bedrock

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	KeyEnv    = "AWS_BEARER_TOKEN_BEDROCK"
	RegionEnv = "SUPERPLANE_BEDROCK_REGION"
)

// Public commercial Bedrock Runtime endpoints that support bearer keys.
var regions = []string{
	"ap-northeast-1", "ap-northeast-2", "ap-northeast-3", "ap-south-1", "ap-south-2",
	"ap-southeast-1", "ap-southeast-2", "ca-central-1", "eu-central-1", "eu-central-2",
	"eu-north-1", "eu-south-1", "eu-south-2", "eu-west-1", "eu-west-2", "eu-west-3",
	"sa-east-1", "us-east-1", "us-east-2", "us-west-2",
}

func Endpoint(region string) (string, error) {
	if !slices.Contains(regions, region) {
		return "", fmt.Errorf("enter a public AWS Region, such as us-east-1")
	}
	return "https://bedrock-runtime." + region + ".amazonaws.com", nil
}

// The pinned OpenCode runtime can rewrite unqualified Claude and Nova IDs.
// Explicit profile IDs and regional foundation-model ARNs bypass that logic.
var targetPattern = regexp.MustCompile(`^(?:(?:global|us|eu|jp|apac|au)\.|arn:aws:bedrock:[a-z0-9-]+::foundation-model/)(?:anthropic\.claude-(?:3-5|3-7|sonnet-4|opus-4|haiku-4)|amazon\.nova-(?:lite|pro|premier|2-lite))[a-z0-9.:-]*$`)

func ValidTarget(region, id string) bool {
	return len(id) <= 256 && targetPattern.MatchString(id) &&
		(!strings.HasPrefix(id, "arn:") || strings.HasPrefix(id, "arn:aws:bedrock:"+region+"::foundation-model/"))
}

func Targets(raw string) []string {
	var targets []string
	for _, id := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' }) {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(targets, id) {
			targets = append(targets, id)
		}
	}
	return targets
}
