package common

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/superplanehq/superplane/pkg/core"
)

var resourceSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]{0,254}$`)

func StringFieldsSchema(title string, fields ...string) map[string]any {
	properties := make(map[string]any, len(fields))
	for _, field := range fields {
		properties[field] = map[string]any{"type": "string"}
	}
	return core.ObjectCallSchema(title, properties)
}

// ValidateResourceSegments checks identifiers used to construct authenticated API paths.
func ValidateResourceSegments(segments ...string) error {
	for _, segment := range segments {
		if !resourceSegment.MatchString(segment) {
			return &core.ActionInputError{Err: fmt.Errorf("enter a valid Google Cloud resource identifier")}
		}
	}
	return nil
}

func DecodeObject(body []byte) (map[string]any, error) {
	var object map[string]any
	if err := json.Unmarshal(body, &object); err != nil || object == nil {
		return nil, fmt.Errorf("Google Cloud did not return a JSON object")
	}
	return object, nil
}
