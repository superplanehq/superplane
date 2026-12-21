package workspaces

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-isatty"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"gopkg.in/yaml.v3"
)

type configurationPlanText struct {
	strings.Builder
	color, diff             bool
	manifestPath, inputPath string
}

func terminalStylesEnabled(out io.Writer) bool {
	file, ok := out.(*os.File)
	return ok && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" &&
		(isatty.IsTerminal(file.Fd()) || isatty.IsCygwinTerminal(file.Fd()))
}

func (out *configurationPlanText) style(code, value string) string {
	if !out.color {
		return value
	}
	return "\x1b[" + code + "m" + value + "\x1b[0m"
}

func (out *configurationPlanText) marker(action planAction) string {
	switch action {
	case planAdd:
		return out.style("32", "+") + " "
	case planChange:
		return out.style("33", "~") + " "
	case planRemove:
		return out.style("31", "-") + " "
	default:
		return "  "
	}
}

func (out *configurationPlanText) render(workspace string, preview configurationPreview, diagnostics []openapi_client.FactoriesFactoryConfigurationDiagnostic) {
	fmt.Fprintf(out, "Workspace %s\n", safePlanText(workspace))
	for _, diagnostic := range diagnostics {
		path := diagnostic.GetPath()
		if path == out.manifestPath && out.inputPath != "" {
			path = out.inputPath
		}
		fmt.Fprintf(out, "%s: %s: %s\n", safePlanText(path), safePlanText(diagnostic.GetField()), safePlanText(diagnostic.GetMessage()))
	}

	counts := map[planAction]int{}
	if len(preview.workspace.fields) != 0 {
		out.WriteByte('\n')
		out.renderFields("", preview.workspace.fields, false)
		counts[preview.workspace.action]++
	}
	for _, stage := range preview.stages {
		automations := stage.changedAutomations()
		if stage.action == "" && len(automations) == 0 {
			continue
		}
		fmt.Fprintf(out, "\n%s%s\n", out.marker(stage.action), out.style("1", safePlanText(stage.name)))
		out.renderSnapshot("    ", stage.snapshot)
		out.renderFields("    ", stage.fields, true)
		counts[stage.action]++

		width := 0
		for _, automation := range automations {
			width = max(width, ansi.StringWidth(safePlanText(automation.name)))
		}
		for _, automation := range automations {
			out.renderAutomation(automation, width)
			counts[automation.action]++
		}
	}
	for _, resource := range preview.other {
		fmt.Fprintf(out, "\n%s%s\n", out.marker(resource.action), safePlanText(resource.name))
		out.renderFields("  ", resource.fields, false)
		counts[resource.action]++
	}

	added, changed, removed := counts[planAdd], counts[planChange], counts[planRemove]
	if added+changed+removed == 0 && len(preview.workspace.fields) == 0 {
		if len(diagnostics) == 0 {
			out.WriteString("\nNo changes.\n")
		}
		return
	}
	totals := fmt.Sprintf("%d to add, %d to change, %d to remove", added, changed, removed)
	fmt.Fprintf(out, "\nPlan: %s.\n", out.style("1", totals))
	if !out.diff {
		fmt.Fprintf(out, "\n%s\n", out.style("2", "Use --diff to see all change details."))
	}
}

func (stage *planStage) changedAutomations() []*planResource {
	var changed []*planResource
	for _, automation := range stage.automations {
		if automation.action != "" {
			changed = append(changed, automation)
		}
	}
	return changed
}

func (out *configurationPlanText) renderAutomation(automation *planResource, width int) {
	name := safePlanText(automation.name)
	fmt.Fprintf(out, "  %s%s", out.marker(automation.action), name)
	if automation.source != "" && (automation.action == planAdd || out.diff) {
		padding := strings.Repeat(" ", width-ansi.StringWidth(name)+2)
		fmt.Fprint(out, padding, out.style("2", safePlanText(automation.source)))
	}
	out.WriteByte('\n')
	out.renderSnapshot("      ", automation.snapshot)
	out.renderFields("      ", automation.fields, true)
}

func (out *configurationPlanText) renderSnapshot(indent string, snapshot map[string]json.RawMessage) {
	if !out.diff || len(snapshot) == 0 {
		return
	}
	settings := make(map[string]json.RawMessage, len(snapshot))
	for key, value := range snapshot {
		switch key {
		case "id", "name", "uses", "automations":
			// The resource rows show the identities and their hierarchy.
		default:
			settings[key] = value
		}
	}
	if len(settings) == 0 {
		return
	}
	encoded, _ := json.Marshal(settings)
	for _, line := range strings.Split(yamlPlanValue(string(encoded)), "\n") {
		fmt.Fprintln(out, indent+safePlanText(line))
	}
}

func (out *configurationPlanText) renderFields(indent string, fields []planField, compact bool) {
	if !out.diff {
		out.renderCompactFields(indent, fields, compact)
		return
	}
	fields = slices.Clone(fields)
	slices.SortStableFunc(fields, func(a, b planField) int { return slices.Compare(a.path, b.path) })
	var previous []string
	for _, field := range fields {
		parents := field.path[:len(field.path)-1]
		common := 0
		for common < min(len(previous), len(parents)) && previous[common] == parents[common] {
			common++
		}
		for depth := common; depth < len(parents); depth++ {
			fmt.Fprintf(out, "%s%s%s:\n", indent, strings.Repeat("  ", depth), safePlanText(parents[depth]))
		}
		out.renderDiffField(indent+strings.Repeat("  ", len(parents)), field)
		previous = parents
	}
}

func (out *configurationPlanText) renderCompactFields(indent string, fields []planField, compact bool) {
	width := 0
	for _, field := range fields {
		width = max(width, ansi.StringWidth(safePlanText(strings.Join(field.path, "."))))
	}
	for _, field := range fields {
		name := safePlanText(strings.Join(field.path, "."))
		value := planInlineValue(field.before) + " → " + planInlineValue(field.after)
		if compact && (strings.Contains(field.before, "\n") || strings.Contains(field.after, "\n") || ansi.StringWidth(value) > 90) {
			value = out.style("2", "changed")
		}
		fmt.Fprintf(out, "%s%s%s%s\n", indent, name, strings.Repeat(" ", width-ansi.StringWidth(name)+2), value)
	}
}

func (out *configurationPlanText) renderDiffField(indent string, field planField) {
	name := safePlanText(field.path[len(field.path)-1])
	before, after := field.before, field.after
	if (field.setting && name != "additional_instructions") || name == "binding" || strings.HasSuffix(name, ":integrations") {
		before, after = yamlPlanValue(before), yamlPlanValue(after)
	}
	if !strings.Contains(before, "\n") && !strings.Contains(after, "\n") && before == field.before && after == field.after {
		fmt.Fprintf(out, "%s%s%s: %s → %s\n", indent, out.marker(planChange), name, planInlineValue(before), planInlineValue(after))
		return
	}
	fmt.Fprintf(out, "%s%s%s:\n", indent, out.marker(planChange), name)
	for _, line := range planValueLines(before) {
		fmt.Fprintf(out, "%s    %s%s\n", indent, out.marker(planRemove), safePlanText(line))
	}
	for _, line := range planValueLines(after) {
		fmt.Fprintf(out, "%s    %s%s\n", indent, out.marker(planAdd), safePlanText(line))
	}
}

func planValueLines(value string) []string {
	return strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n")
}

func yamlPlanValue(value string) string {
	if !strings.HasPrefix(value, "{") && !strings.HasPrefix(value, "[") || !json.Valid([]byte(value)) {
		return value
	}
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(value), &node); err != nil {
		return value
	}
	useBlockYAML(&node)
	var output strings.Builder
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(&node); err != nil {
		return value
	}
	return strings.TrimSuffix(output.String(), "\n")
}

func useBlockYAML(node *yaml.Node) {
	node.Style = 0
	for _, child := range node.Content {
		useBlockYAML(child)
	}
}

func planInlineValue(value string) string {
	if value == "" {
		return `""`
	}
	return safePlanText(value)
}

// Escape control characters before applying any terminal styling. Multiline
// values are split into separate, indented lines by the caller.
func safePlanText(value string) string {
	var output strings.Builder
	for _, char := range value {
		if unicode.IsControl(char) || unicode.Is(unicode.Bidi_Control, char) || char == '\u2028' || char == '\u2029' {
			escaped := strconv.QuoteRuneToASCII(char)
			output.WriteString(escaped[1 : len(escaped)-1])
			continue
		}
		output.WriteRune(char)
	}
	return output.String()
}
