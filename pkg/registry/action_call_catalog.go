package registry

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/superplanehq/superplane/pkg/core"
)

// ActionCall is the contract shared by runner SDKs, CLI, MCP, and editors.
type ActionCall struct {
	Name         string         `json:"name"`
	Provider     string         `json:"provider"`
	Method       string         `json:"method"`
	ToolName     string         `json:"toolName"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema"`
	OutputSchema map[string]any `json:"outputSchema"`
	ReadOnly     bool           `json:"readOnly"`
}

var callIdentifier = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)

func validCallIdentifier(name string) bool {
	return callIdentifier.MatchString(name) && name != "constructor" && name != "prototype" && name != "then"
}

// CallableActions includes only integration actions that explicitly opt in.
func (r *Registry) CallableActions() ([]ActionCall, error) {
	calls := []ActionCall{}
	tools := map[string]bool{}
	for provider, integration := range r.Integrations {
		for _, action := range integration.Actions() {
			underlying := action
			if guarded, ok := action.(*PanicableAction); ok {
				underlying = guarded.underlying
			}
			callable, ok := underlying.(core.CallableAction)
			if !ok {
				continue
			}
			method, found := strings.CutPrefix(action.Name(), provider+".")
			if !found || !validCallIdentifier(provider) || !validCallIdentifier(method) {
				return nil, fmt.Errorf("invalid callable action name %q", action.Name())
			}
			definition := callable.CallDefinition()
			if len(definition.OutputSchema) == 0 {
				return nil, fmt.Errorf("action %s has no call output schema", action.Name())
			}
			input, err := core.CallInputSchema(action.Configuration(), definition.PartialUpdate)
			if err != nil {
				return nil, fmt.Errorf("action %s: %w", action.Name(), err)
			}
			var tool strings.Builder
			tool.WriteString(provider)
			tool.WriteByte('_')
			for _, char := range method {
				if unicode.IsUpper(char) {
					tool.WriteByte('_')
				}
				tool.WriteRune(unicode.ToLower(char))
			}
			if tools[tool.String()] {
				return nil, fmt.Errorf("duplicate call tool %s", tool.String())
			}
			tools[tool.String()] = true
			description := definition.Description
			if description == "" {
				description = action.Description()
			}
			calls = append(calls, ActionCall{action.Name(), provider, method, tool.String(), description, input, definition.OutputSchema, definition.ReadOnly})
		}
	}
	sort.Slice(calls, func(i, j int) bool { return calls[i].Name < calls[j].Name })
	return calls, nil
}
