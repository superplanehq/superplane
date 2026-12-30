package automationspec

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

type InputError struct {
	Name    string
	Message string
}

func (e *InputError) Error() string {
	return fmt.Sprintf("input %q: %s", e.Name, e.Message)
}

// ResolveInputs applies defaults only when the Factory did not supply a key.
func (d Definition) ResolveInputs(supplied map[string]any) (map[string]string, *InputError) {
	for _, name := range slices.Sorted(maps.Keys(supplied)) {
		if _, declared := d.Inputs[name]; !declared {
			return nil, &InputError{name, "Remove this value or declare this input in the Automation file."}
		}
	}
	resolved := make(map[string]string, len(d.Inputs))
	for _, name := range slices.Sorted(maps.Keys(d.Inputs)) {
		input := d.Inputs[name]
		value, supplied := supplied[name]
		if !supplied {
			if input.Default == nil {
				return nil, &InputError{name, fmt.Sprintf("Supply a value for the required input %q in Factory YAML.", name)}
			}
			value = input.Default
		}
		text, message := input.validateValue(value)
		if message != "" {
			return nil, &InputError{name, message}
		}
		resolved[name] = text
	}
	return resolved, nil
}

var inputName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func (d *Document) validateInputNames() error {
	inputs := mappingProperty(d.root, "inputs").value
	if inputs == nil || inputs.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(inputs.Content); i += 2 {
		key := inputs.Content[i]
		if !inputName.MatchString(key.Value) {
			path, _ := d.sourceAt([]string{"inputs", key.Value})
			return at(path, key, "Start the input name with a lowercase letter. Use only lowercase letters, digits, and underscores.")
		}
	}
	return nil
}

func (d *Document) validateInputs() error {
	for _, name := range slices.Sorted(maps.Keys(d.Inputs)) {
		input := d.Inputs[name]
		field := "inputs." + name
		if input.Format != "" && input.Type != "string" {
			return d.Diagnostic(field+".format", "Only string inputs support a format.")
		}
		for i, value := range input.Enum {
			if _, message := input.scalarText(value); message != "" {
				return d.Diagnostic(itemPath(field+".enum", i), message)
			}
		}
		if input.Default != nil {
			if _, message := input.validateValue(input.Default); message != "" {
				return d.Diagnostic(field+".default", message)
			}
		}
	}
	for i, step := range d.Steps {
		if err := d.validateInputReferences(itemPath("steps", i)+".javascript", step.JavaScript); err != nil {
			return err
		}
		if err := d.validateInputReferences(itemPath("steps", i)+".bash", step.Bash); err != nil {
			return err
		}
		for _, part := range d.PromptParts(step.Prompt) {
			if err := d.validateInputReferences(itemPath("steps", i)+".prompt", part); err != nil {
				return err
			}
		}
	}
	if d.Agent != nil && d.Agent.AdditionalInstructions != nil {
		return d.validateInputReferences("agent.additional_instructions", *d.Agent.AdditionalInstructions)
	}
	return nil
}

func (i Input) validateValue(value any) (string, string) {
	text, message := i.scalarText(value)
	if message != "" || len(i.Enum) == 0 {
		return text, message
	}
	for _, allowed := range i.Enum {
		if candidate, _ := i.scalarText(allowed); candidate == text {
			return text, ""
		}
	}
	return "", "Use a value from the input enum."
}

func (i Input) scalarText(value any) (string, string) {
	switch i.Type {
	case "string":
		if text, ok := value.(string); ok {
			if strings.ContainsRune(text, 0) {
				return "", "Remove null characters from this string."
			}
			if i.Format == "uuid" && (len(text) != 36 || uuid.Validate(text) != nil) {
				return "", "Enter a UUID."
			}
			return text, ""
		}
	case "boolean":
		if flag, ok := value.(bool); ok {
			return strconv.FormatBool(flag), ""
		}
	case "number":
		switch value := value.(type) {
		case int, int64, uint64:
			return fmt.Sprint(value), ""
		case float64:
			if !math.IsNaN(value) && !math.IsInf(value, 0) {
				if value == 0 {
					return "0", ""
				}
				return strconv.FormatFloat(value, 'f', -1, 64), ""
			}
		}
	}
	return "", fmt.Sprintf("Enter a %s value.", i.Type)
}

var inputReference = regexp.MustCompile(`^\s*inputs\.([a-z][a-z0-9_]*)\s*$`)
var inputNamespace = regexp.MustCompile(`^\s*inputs\s*(?:[.\[]|$)`)
var textExpression = regexp.MustCompile(`(?s)\{\{(.*?)\}\}`)

// PromptParts keeps validation and input binding in sync. In review rules,
// a literal opening delimiter must not hide the next input reference.
func (d *Document) PromptParts(text string) []string {
	if !d.PublishReviewCheck || d.Agent == nil || !d.Agent.EnableReviewer {
		return []string{text}
	}
	parts := strings.Split(text, "{{")
	for i := 1; i < len(parts); i++ {
		parts[i] = "{{" + parts[i]
	}
	return parts
}

func (d *Document) validateInputReferences(field, text string) error {
	for _, expression := range textExpression.FindAllStringSubmatch(text, -1) {
		match := inputReference.FindStringSubmatch(expression[1])
		if match == nil {
			if inputNamespace.MatchString(expression[1]) {
				return d.Diagnostic(field, "Use a simple input reference such as {{ inputs.name }}.")
			}
			continue
		}
		if _, exists := d.Inputs[match[1]]; !exists {
			return d.Diagnostic(field, fmt.Sprintf("Declare the input %q in inputs.", match[1]))
		}
	}
	return nil
}

// BindInputText replaces simple input references and leaves other expressions intact.
func BindInputText(text string, resolved map[string]string, literal func(string) string) string {
	if len(resolved) == 0 {
		return text
	}
	return textExpression.ReplaceAllStringFunc(text, func(expression string) string {
		match := inputReference.FindStringSubmatch(expression[2 : len(expression)-2])
		if match == nil {
			return expression
		}
		return literal(resolved[match[1]])
	})
}
