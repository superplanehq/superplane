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
	switch name {
	case "constructor", "prototype", "then", "toString", "toLocaleString", "valueOf", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable":
		return false
	default:
		return callIdentifier.MatchString(name)
	}
}

func validCallProvider(name string) bool {
	// These roots already belong to the built-in JavaScript SDK.
	switch name {
	case "members", "tasks", "checks", "artifacts", "pullRequests":
		return false
	default:
		return validCallIdentifier(name)
	}
}

func callToolName(name string) string {
	var tool strings.Builder
	for _, char := range name {
		if char == '.' {
			tool.WriteByte('_')
			continue
		}
		if unicode.IsUpper(char) {
			tool.WriteByte('_')
		}
		tool.WriteRune(unicode.ToLower(char))
	}
	return tool.String()
}

// CallableActions includes only integration actions that explicitly opt in.
func (r *Registry) CallableActions() ([]ActionCall, error) {
	calls := []ActionCall{}
	names := map[string]bool{}
	namespaces := map[string]bool{}
	tools := map[string]string{}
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
			name := action.Name()
			method, found := strings.CutPrefix(name, provider+".")
			if !found || !validCallProvider(provider) {
				return nil, fmt.Errorf("invalid callable action name %q", name)
			}
			for segment := range strings.SplitSeq(method, ".") {
				if !validCallIdentifier(segment) {
					return nil, fmt.Errorf("invalid callable action name %q", name)
				}
			}
			if names[name] {
				return nil, fmt.Errorf("duplicate callable action %q", name)
			}
			if namespaces[name] {
				return nil, fmt.Errorf("callable action namespace conflict at %q", name)
			}
			for i := strings.LastIndexByte(name, '.'); i >= 0; i = strings.LastIndexByte(name[:i], '.') {
				namespace := name[:i]
				if names[namespace] {
					return nil, fmt.Errorf("callable action namespace conflict at %q", namespace)
				}
				namespaces[namespace] = true
			}
			tool := callToolName(name)
			if previous, exists := tools[tool]; exists {
				return nil, fmt.Errorf("duplicate call tool %s for %q and %q", tool, previous, name)
			}
			names[name] = true
			tools[tool] = name
			definition := callable.CallDefinition()
			if len(definition.OutputSchema) == 0 {
				return nil, fmt.Errorf("action %s has no call output schema", action.Name())
			}
			input, err := core.CallInputSchema(action.Configuration(), definition.PartialUpdate)
			if err != nil {
				return nil, fmt.Errorf("action %s: %w", action.Name(), err)
			}
			calls = append(calls, ActionCall{name, provider, method, tool, action.Description(), input, definition.OutputSchema, definition.ReadOnly})
		}
	}
	sort.Slice(calls, func(i, j int) bool { return calls[i].Name < calls[j].Name })
	return calls, nil
}
