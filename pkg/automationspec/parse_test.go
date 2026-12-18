package automationspec_test

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/superplanehq/superplane/pkg/automationspec"
)

const definitionHeader = `apiVersion: v2
kind: Automation
name: Inspect a task
`

const manualTrigger = `triggers:
  - uses: manual
`

const bashStep = `steps:
  - name: Inspect
    bash: git status --short
`

func TestJavaScriptStepsRoundTripWithSecretsAndInputReferences(t *testing.T) {
	script := "import superplane from \"@superplane/sdk\";\n" +
		"console.log(`Created ${process.env.PR_NUMBER}`);\n" +
		"await superplane.tasks.create({title: '{{ inputs.title }}'});\n"
	source := definitionHeader + "inputs: {title: {type: string}}\n" + manualTrigger +
		"steps:\n  - name: Create\n    secrets: [TOKEN]\n    javascript: |\n      " + strings.ReplaceAll(strings.TrimSuffix(script, "\n"), "\n", "\n      ") + "\n"
	document, err := automationspec.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := automationspec.Encode(document.Definition)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip, err := automationspec.Parse(encoded)
	if err != nil || !reflect.DeepEqual(document.Steps, roundTrip.Steps) {
		t.Fatalf("JavaScript steps changed on round trip: %s (%v)", encoded, err)
	}
	for _, action := range []string{"bash: pwd", "prompt: Summarize"} {
		if _, err := automationspec.Parse(source + "    " + action + "\n"); err == nil {
			t.Fatalf("accepted JavaScript with %s", action)
		}
	}
	if _, err := automationspec.Parse(strings.Replace(source, "inputs.title", "inputs.missing", 1)); err == nil {
		t.Fatal("accepted an unknown JavaScript input reference")
	}
}

func TestParseValidatesInputDeclarationsAndReferences(t *testing.T) {
	for _, test := range []struct{ name, declaration, text, field string }{
		{"missing type", "  branch: {}\n", bashStep, "inputs.branch.type"},
		{"unknown property", "  branch: {type: string, required: true}\n", bashStep, "inputs.branch.required"},
		{"invalid name", "  Branch: {type: string}\n", bashStep, "inputs"},
		{"null default", "  branch: {type: string, default: null}\n", bashStep, "inputs.branch.default"},
		{"wrong enum type", "  branch: {type: string, enum: [true]}\n", bashStep, "inputs.branch.enum[0]"},
		{"empty enum", "  branch: {type: string, enum: []}\n", bashStep, "inputs.branch.enum"},
		{"wrong format", "  branch: {type: number, format: uuid}\n", bashStep, "inputs.branch.format"},
		{"invalid UUID", "  branch: {type: string, format: uuid, default: main}\n", bashStep, "inputs.branch.default"},
		{"default outside enum", "  branch: {type: string, enum: [main], default: next}\n", bashStep, "inputs.branch.default"},
		{"unknown reference", "  branch: {type: string}\n", strings.Replace(bashStep, "git status --short", "echo {{ inputs.missing }}", 1), "steps[0].bash"},
		{"input expression", "  branch: {type: string}\n", strings.Replace(bashStep, "git status --short", `echo {{ inputs.branch + '-preview' }}`, 1), "steps[0].bash"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := automationspec.Parse(definitionHeader + "inputs:\n" + test.declaration + manualTrigger + test.text)
			var diagnostic *automationspec.Diagnostic
			if !errors.As(err, &diagnostic) || !strings.HasPrefix(diagnostic.Path, test.field) {
				t.Fatalf("expected a diagnostic at %s, got %v", test.field, err)
			}
		})
	}
}

func TestEncodePreservesEmptyAndZeroInputDefaults(t *testing.T) {
	document, err := automationspec.Parse(definitionHeader + `inputs:
  branch: {type: string, default: ''}
  dry_run: {type: boolean, default: false}
  retries: {type: number, default: 0}
` + manualTrigger + bashStep)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := automationspec.Encode(document.Definition)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip, err := automationspec.Parse(encoded)
	if err != nil {
		t.Fatal(err)
	}
	values, inputErr := roundTrip.ResolveInputs(nil)
	if inputErr != nil || !reflect.DeepEqual(values, map[string]string{"branch": "", "dry_run": "false", "retries": "0"}) {
		t.Fatalf("unexpected defaults: %v (%v)", values, inputErr)
	}
}

func TestParseKeepsStepOrderAndText(t *testing.T) {
	source := definitionHeader + `# Comments are allowed in the source.
triggers:
  - uses: schedule
    config:
      cron: "0 9 ? * 1-5"
      timezone: "5.5"
  - uses: schedule
    config:
      cron: "0 30 16 * * 5"
steps:
  - name: "Inspect"
    bash: |
      git status --short
        # Indentation and the final newline matter.
    secrets: [REPORT_TOKEN]
  - name: Inspect
    prompt: |-
        Summarize the change.
          Include test results.
`
	document, err := automationspec.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	if document.Icon != "sparkles" || document.TimeoutSeconds != 3600 || document.Agent != nil {
		t.Fatalf("unexpected defaults: %+v", document.Definition)
	}
	if len(document.Triggers) != 2 || document.Triggers[0].ID != "" || document.Triggers[1].ID != "" ||
		document.Triggers[0].Config.Timezone != "5.5" || document.Triggers[1].Config.Timezone != "" {
		t.Fatalf("unexpected schedules: %+v", document.Triggers)
	}
	if len(document.Steps) != 2 || document.Steps[0].Bash != "git status --short\n  # Indentation and the final newline matter.\n" ||
		document.Steps[1].Prompt != "Summarize the change.\n  Include test results." {
		t.Fatalf("unexpected steps: %+v", document.Steps)
	}
	normalized, err := automationspec.Encode(document.Definition)
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := automationspec.Parse(normalized)
	if err != nil {
		t.Fatal(err)
	}
	if reparsed.Steps[0].Bash != document.Steps[0].Bash || reparsed.Steps[1].Prompt != document.Steps[1].Prompt {
		t.Fatalf("normalized source changed step text: %s", normalized)
	}
}

func TestParseKeepsWebhookTriggers(t *testing.T) {
	id := "1f0c3c55-4a8f-4a8e-9a43-2a7d8f6b6f10"
	document, err := automationspec.Parse(definitionHeader + "triggers:\n  - uses: webhook\n    config:\n      webhook_id: " + id + "\n" + bashStep)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := automationspec.Encode(document.Definition)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(normalized, "webhook_id: "+id) || strings.Contains(normalized, "cron") {
		t.Fatalf("unexpected webhook trigger: %s", normalized)
	}
	if _, err := automationspec.Parse(normalized); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubPullRequestActivityRequiresWorkspaceContext(t *testing.T) {
	trigger := "triggers:\n  - uses: github_pull_request\n    config:\n      repository: acme/app\n"
	document, err := automationspec.Parse(definitionHeader + "github_pull_request_tools: [close_pull_request]\n" + trigger + bashStep)
	if err != nil {
		t.Fatal(err)
	}
	if got := document.Triggers[0].ResolvedRunContext(); !reflect.DeepEqual(got, []string{"workspace"}) {
		t.Fatalf("expected workspace context, got %v", got)
	}
	for _, source := range []string{
		strings.Replace(trigger, "    config:", "    run_context: [task]\n    config:", 1),
		trigger + "      actions: [assigned]\n",
		trigger + "github_pull_request_tools: [open_pull_request]\n",
	} {
		if _, err := automationspec.Parse(definitionHeader + source + bashStep); err == nil {
			t.Fatalf("accepted invalid definition:\n%s", source)
		}
	}
}

func TestParseAcceptsDurationTimeout(t *testing.T) {
	document, err := automationspec.Parse(definitionHeader + "timeout: 15m\n" + manualTrigger + bashStep)
	if err != nil {
		t.Fatal(err)
	}
	if document.TimeoutSeconds != 900 {
		t.Fatalf("expected a 900-second timeout, got %d", document.TimeoutSeconds)
	}
}

func TestParseRejectsInvalidDefinitionAtItsSource(t *testing.T) {
	schedule := "triggers:\n  - uses: schedule\n    config:\n      cron: \"0 9 * * *\"\n"
	cases := []struct {
		name   string
		source string
		path   string
		line   int
		column int
	}{
		{"unknown nested key", definitionHeader + manualTrigger + bashStep + "    command: pwd\n", "steps[0].command", 9, 5},
		{"duplicate nested key", definitionHeader + manualTrigger + bashStep + "    name: Again\n", "steps[0].name", 9, 5},
		{"missing step name", definitionHeader + manualTrigger + "steps:\n  - bash: pwd\n", "steps[0].name", 7, 5},
		{"null icon", definitionHeader + "icon: null\n" + manualTrigger + bashStep, "icon", 4, 7},
		{"wrong version case", strings.Replace(definitionHeader, "v2", "V2", 1) + manualTrigger + bashStep, "apiVersion", 1, 13},
		{"zero run limit", definitionHeader + "max_simultaneous_runs: 0\n" + manualTrigger + bashStep, "max_simultaneous_runs", 4, 24},
		{"fractional run limit", definitionHeader + "max_simultaneous_runs: 1.5\n" + manualTrigger + bashStep, "max_simultaneous_runs", 4, 24},
		{"run limit above API range", definitionHeader + "max_simultaneous_runs: 2147483648\n" + manualTrigger + bashStep, "max_simultaneous_runs", 4, 24},
		{"quoted number", definitionHeader + "timeout: '900'\n" + manualTrigger + bashStep, "timeout", 4, 10},
		{"timeout over integer range", definitionHeader + "timeout: 18446744073709551615\n" + manualTrigger + bashStep, "timeout", 4, 10},
		{"out of range timeout", definitionHeader + "timeout: 86401s\n" + manualTrigger + bashStep, "timeout", 4, 10},
		{"generic automatic trigger", definitionHeader + "triggers: [{uses: automatic}]\n" + bashStep, "triggers[0].uses", 4, 19},
		{"event configuration", definitionHeader + manualTrigger + "    config: {}\n" + bashStep, "triggers[0].config", 6, 13},
		{"duplicate event", definitionHeader + manualTrigger + "  - uses: manual\n" + bashStep, "triggers[1].uses", 6, 11},
		{"duplicate trigger ID", definitionHeader + "triggers:\n  - {id: same, uses: manual}\n  - {id: same, uses: task_enters_stage}\n" + bashStep, "triggers[1].id", 6, 10},
		{"invalid cron", definitionHeader + strings.Replace(schedule, "0 9 * * *", "0 99 * * *", 1) + bashStep, "triggers[0].config.cron", 7, 13},
		{"out of range offset", definitionHeader + schedule + "      timezone: \"14.25\"\n" + bashStep, "triggers[0].config.timezone", 8, 17},
		{"nonfinite offset", definitionHeader + schedule + "      timezone: .nan\n" + bashStep, "triggers[0].config.timezone", 8, 17},
		{"blank bash", definitionHeader + manualTrigger + strings.Replace(bashStep, "git status --short", "\"  \"", 1), "steps[0].bash", 8, 11},
		{"two step actions", definitionHeader + manualTrigger + bashStep + "    prompt: Summarize changes\n", "steps[0].prompt", 9, 13},
		{"secrets on prompt", definitionHeader + manualTrigger + "steps:\n  - name: Inspect\n    prompt: Inspect\n    secrets: [TOKEN]\n", "steps[0].secrets", 9, 14},
		{"duplicate secrets", definitionHeader + manualTrigger + bashStep + "    secrets: [TOKEN, TOKEN]\n", "steps[0].secrets[1]", 9, 22},
		{"Bash working directory", definitionHeader + manualTrigger + bashStep + "    working_directory: repo\n", "steps[0].working_directory", 9, 5},
		{"Prompt working directory", definitionHeader + manualTrigger + bashStep + "  - name: Review\n    prompt: Inspect repo/\n    working_directory: repo\n", "steps[1].working_directory", 11, 5},
		{"name on subscription", definitionHeader + manualTrigger + bashStep + "agent: {harness: codex, credentials: {source: subscription, name: shared}}\n", "agent.credentials.name", 9, 67},
		{"named integration", definitionHeader + manualTrigger + bashStep + "agent: {harness: codex, credentials: {source: integration, name: team}}\n", "agent.credentials.source", 9, 47},
		{"hosted credentials override", definitionHeader + manualTrigger + bashStep + "agent: {harness: superplane, credentials: {source: hosted}}\n", "agent.credentials", 9, 43},
		{"extra document", definitionHeader + manualTrigger + bashStep + "---\nname: extra\n", "$", 9, 1},
		{"webhook without ID", definitionHeader + "triggers:\n  - uses: webhook\n    config: {cron: \"0 9 * * *\"}\n" + bashStep, "triggers[0].config.webhook_id", 6, 13},
		{"invalid webhook ID", definitionHeader + "triggers:\n  - uses: webhook\n    config: {webhook_id: jira}\n" + bashStep, "triggers[0].config.webhook_id", 6, 26},
		{"automation context", definitionHeader + "run_context: task\n" + manualTrigger + bashStep, "run_context", 4, 1},
		{"scalar trigger context", definitionHeader + manualTrigger + "    run_context: task\n" + bashStep, "triggers[0].run_context", 6, 18},
		{"empty trigger contexts", definitionHeader + manualTrigger + "    run_context: []\n" + bashStep, "triggers[0].run_context", 6, 18},
		{"null trigger contexts", definitionHeader + manualTrigger + "    run_context: null\n" + bashStep, "triggers[0].run_context", 6, 18},
		{"duplicate trigger context", definitionHeader + manualTrigger + "    run_context: [task, task]\n" + bashStep, "triggers[0].run_context[1]", 6, 25},
		{"unknown trigger context", definitionHeader + manualTrigger + "    run_context: [both]\n" + bashStep, "triggers[0].run_context[0]", 6, 19},
		{"task schedule context", definitionHeader + "triggers:\n  - uses: schedule\n    run_context: [task]\n    config: {cron: '0 9 * * *'}\n" + bashStep, "triggers[0].run_context[0]", 6, 19},
		{"workspace task event context", definitionHeader + "triggers:\n  - uses: task_enters_stage\n    run_context: [workspace]\n" + bashStep, "triggers[0].run_context[0]", 6, 19},
		{"workspace task exit context", definitionHeader + "triggers:\n  - uses: task_leaves_stage\n    run_context: [workspace]\n" + bashStep, "triggers[0].run_context[0]", 6, 19},
		{"workspace PR context", definitionHeader + "triggers:\n  - uses: pull_request_updated\n    run_context: [workspace]\n" + bashStep, "triggers[0].run_context[0]", 6, 19},
		{"task PR opened context", definitionHeader + "triggers:\n  - uses: pull_request_opened\n    run_context: [task]\n" + bashStep, "triggers[0].run_context[0]", 6, 19},
		{"task webhook context", definitionHeader + "triggers:\n  - uses: webhook\n    run_context: [task]\n    config: {webhook_id: 1f0c3c55-4a8f-4a8e-9a43-2a7d8f6b6f10}\n" + bashStep, "triggers[0].run_context[0]", 6, 19},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			document, err := automationspec.Parse(test.source)
			var diagnostic *automationspec.Diagnostic
			if document != nil || !errors.As(err, &diagnostic) {
				t.Fatalf("expected a diagnostic, got document=%+v, err=%v", document, err)
			}
			if diagnostic.Path != test.path || diagnostic.Line != test.line || diagnostic.Column != test.column ||
				diagnostic.Message == "" {
				t.Fatalf("expected %s at %d:%d, got %+v", test.path, test.line, test.column, diagnostic)
			}
		})
	}
}

func TestMalformedSourceReturnsADocumentDiagnostic(t *testing.T) {
	source := definitionHeader + manualTrigger + bashStep + "  - name: [unclosed\n"
	_, err := automationspec.Parse(source)
	var diagnostic *automationspec.Diagnostic
	if !errors.As(err, &diagnostic) || diagnostic.Path != "$" || diagnostic.Line < 1 ||
		diagnostic.Column < 1 || !strings.Contains(diagnostic.Message, "YAML syntax") {
		t.Fatalf("unexpected YAML syntax diagnostic: %v", err)
	}
}

func TestValidateStagePointsAtTheTriggerType(t *testing.T) {
	for _, test := range []struct {
		use          string
		validStage   automationspec.Stage
		invalidStage automationspec.Stage
	}{
		{"task_enters_stage", automationspec.Backlog, automationspec.Verify},
	} {
		t.Run(test.use, func(t *testing.T) {
			source := definitionHeader + "triggers:\n  - uses: " + test.use + "\n" + bashStep
			document, err := automationspec.Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			if err := automationspec.ValidateStage(document, test.validStage); err != nil {
				t.Fatal(err)
			}
			err = automationspec.ValidateStage(document, test.invalidStage)
			var diagnostic *automationspec.Diagnostic
			if !errors.As(err, &diagnostic) || diagnostic.Path != "triggers[0].uses" ||
				diagnostic.Line != 5 || diagnostic.Column != 11 || !strings.Contains(diagnostic.Message, "Verify") {
				t.Fatalf("unexpected diagnostic: %v", err)
			}
		})
	}
}

func TestParsePortableExecutionSettings(t *testing.T) {
	for _, value := range []struct {
		text    string
		seconds int
	}{{"2h", 7200}, {"90m", 5400}, {"30s", 30}, {"0s", 3600}} {
		t.Run(value.text, func(t *testing.T) {
			document, err := automationspec.Parse(definitionHeader + "timeout: " + value.text + "\nagent: {skip_setup_commands: false, skip_repository_checkout: true}\n" + manualTrigger + bashStep)
			if err != nil {
				t.Fatal(err)
			}
			if document.TimeoutSeconds != value.seconds || document.Agent.SkipSetupCommands == nil || *document.Agent.SkipSetupCommands || document.Agent.SkipRepositoryCheckout == nil || !*document.Agent.SkipRepositoryCheckout {
				t.Fatalf("execution settings changed: %+v", document.Definition)
			}
			encoded, err := automationspec.Encode(document.Definition)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(encoded, "skip_setup_commands: false") || strings.Contains(encoded, "icon:") {
				t.Fatalf("unexpected generated defaults: %s", encoded)
			}
		})
	}
	t.Run("agent timeout scope", func(t *testing.T) {
		document, err := automationspec.Parse(definitionHeader + "agent: {timeout: 120m}\n" + manualTrigger + bashStep)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := automationspec.Encode(document.Definition)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(encoded, "timeout:") != 1 {
			t.Fatalf("agent timeout duplicated into automation scope: %s", encoded)
		}
		reparsed, err := automationspec.Parse(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if reparsed.Timeout != "" || reparsed.Agent.Timeout != "2h" || reparsed.TimeoutSeconds != 7200 {
			t.Fatalf("timeout scope changed: %+v", reparsed.Definition)
		}
	})
	for _, value := range []string{"-1s", "0.5s", "1ns", "25h", "900", "999999999999999999999h"} {
		t.Run(value, func(t *testing.T) {
			_, err := automationspec.Parse(definitionHeader + "timeout: " + value + "\n" + manualTrigger + bashStep)
			var diagnostic *automationspec.Diagnostic
			if !errors.As(err, &diagnostic) || diagnostic.Path != "timeout" {
				t.Fatalf("expected timeout diagnostic, got %v", err)
			}
		})
	}
}

func TestParseRejectsReplacedFields(t *testing.T) {
	for _, test := range []struct{ source, path, replacement string }{
		{definitionHeader + "timeout_seconds: 30\n" + manualTrigger + bashStep, "timeout_seconds", "timeout"},
		{definitionHeader + "runs_on_task: true\n" + manualTrigger + bashStep, "runs_on_task", "run_context"},
		{definitionHeader + "skip_setup_commands: false\n" + manualTrigger + bashStep, "skip_setup_commands", "agent.skip_setup_commands"},
		{definitionHeader + "triggers: [{use: manual}]\n" + bashStep, "triggers[0].use", "uses"},
		{definitionHeader + "triggers: [{uses: schedule, config: {cron: '0 9 * * *', utc_offset: 1}}]\n" + bashStep, "triggers[0].config.utc_offset", "timezone"},
	} {
		t.Run(test.path, func(t *testing.T) {
			_, err := automationspec.Parse(test.source)
			var diagnostic *automationspec.Diagnostic
			if !errors.As(err, &diagnostic) || diagnostic.Path != test.path || !strings.Contains(diagnostic.Message, test.replacement) || diagnostic.Line < 1 || diagnostic.Column < 1 {
				t.Fatalf("expected replacement at %s, got %v", test.path, err)
			}
		})
	}
}

func TestParseResolvesExecutionContext(t *testing.T) {
	webhook := "{uses: webhook, config: {webhook_id: 1f0c3c55-4a8f-4a8e-9a43-2a7d8f6b6f10}}"
	for _, test := range []struct {
		name, triggers string
		resolved       [][]string
	}{
		{"manual default", "[{uses: manual}]", [][]string{{"task"}}},
		{"schedule and manual defaults", "[{uses: schedule, config: {cron: '0 9 * * *', timezone: '-3.5'}}, {uses: manual}]", [][]string{{"workspace"}, {"task"}}},
		{"schedule and task entry", "[{uses: task_enters_stage}, {uses: schedule, config: {cron: '0 9 * * *'}}]", [][]string{{"task"}, {"workspace"}}},
		{"schedule and task exit", "[{uses: schedule, config: {cron: '0 9 * * *'}}, {uses: task_leaves_stage}]", [][]string{{"workspace"}, {"task"}}},
		{"schedule and PR update", "[{uses: schedule, run_context: [workspace], config: {cron: '0 9 * * *'}}, {uses: pull_request_updated, run_context: [task]}]", [][]string{{"workspace"}, {"task"}}},
		{"PR opened and updated", "[{uses: pull_request_opened, config: {include_drafts: false}}, {uses: pull_request_updated}]", [][]string{{"workspace"}, {"task"}}},
		{"webhook default", "[" + webhook + "]", [][]string{{"workspace"}}},
		{"webhook and task event", "[" + webhook + ", {uses: task_enters_stage}]", [][]string{{"workspace"}, {"task"}}},
		{"webhook and manual", "[" + webhook + ", {uses: manual}]", [][]string{{"workspace"}, {"task"}}},
		{"manual task", "[{uses: manual, run_context: [task]}]", [][]string{{"task"}}},
		{"manual workspace", "[{uses: manual, run_context: [workspace]}]", [][]string{{"workspace"}}},
		{"manual both contexts", "[{uses: manual, run_context: [task, workspace]}]", [][]string{{"task", "workspace"}}},
		{"manual reversed contexts", "[{uses: manual, run_context: [workspace, task]}]", [][]string{{"task", "workspace"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			document, err := automationspec.Parse(definitionHeader + "triggers: " + test.triggers + "\n" + bashStep)
			if err != nil {
				t.Fatal(err)
			}
			var resolved [][]string
			for _, trigger := range document.Triggers {
				resolved = append(resolved, trigger.ResolvedRunContext())
			}
			if !reflect.DeepEqual(resolved, test.resolved) {
				t.Fatalf("execution contexts = %v, want %v", resolved, test.resolved)
			}
		})
	}
}

func TestTriggerRoundTripPreservesAuthoredFields(t *testing.T) {
	source := definitionHeader + `triggers:
  - id: scheduled
    uses: schedule
    config: {cron: '0 9 * * *'}
  - id: selected-task
    uses: manual
    run_context: [workspace, task]
  - id: task-exits
    uses: task_leaves_stage
steps:
  - name: Inspect
    prompt: Inspect the repository.
`
	document, err := automationspec.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := automationspec.Encode(document.Definition)
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := automationspec.Parse(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reparsed.Triggers, document.Triggers) || reparsed.Triggers[0].RunContext != nil || reparsed.Triggers[2].RunContext != nil || strings.Contains(encoded, "timezone:") {
		t.Fatalf("trigger fields changed during round trip: %s", encoded)
	}
}

func TestParseOnlyOrgMembers(t *testing.T) {
	for _, tc := range []struct {
		uses, value string
		want        *bool
	}{
		{"pull_request_opened", "true", new(true)},
		{"pull_request_opened", "false", new(false)},
		{"pull_request_opened", "'true'", nil},
		{"pull_request_updated", "true", nil},
		{"manual", "false", nil},
	} {
		t.Run(tc.uses+"/"+tc.value, func(t *testing.T) {
			doc, err := automationspec.Parse(definitionHeader + "triggers:\n  - uses: " + tc.uses + "\n    config:\n      only_org_members: " + tc.value + "\n" + bashStep)
			if tc.want == nil {
				if err == nil {
					t.Fatal("invalid membership filter reached the parsed document")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(doc.Triggers[0].Config.OnlyOrgMembers, tc.want) {
				t.Fatalf("only_org_members did not retain %s", tc.value)
			}
		})
	}
}

func TestParsePROpenedRepositories(t *testing.T) {
	for _, list := range []string{"[]", "[app]", "['']", "[acme/app, ACME/App]"} {
		t.Run(list, func(t *testing.T) {
			_, err := automationspec.Parse(definitionHeader + "triggers:\n  - uses: pull_request_opened\n    config:\n      repositories: " + list + "\n" + bashStep)
			if err == nil {
				t.Fatal("invalid repository selection reached the parsed document")
			}
		})
	}

	t.Run("importer keeps both filters", func(t *testing.T) {
		source, err := os.ReadFile("../../.superplane/automations/import-pull-requests.yaml")
		if err != nil {
			t.Fatal(err)
		}
		withSelection := strings.Replace(string(source), "      only_org_members: true", "      only_org_members: true\n      repositories: [acme/app]", 1)
		doc, err := automationspec.Parse(withSelection)
		if err != nil {
			t.Fatal(err)
		}
		config := doc.Triggers[0].Config
		if !reflect.DeepEqual(config.Repositories, []string{"acme/app"}) || config.IncludeDrafts == nil || !*config.IncludeDrafts || config.OnlyOrgMembers == nil || !*config.OnlyOrgMembers {
			t.Fatalf("expected the importer to retain its repository selection and both PR filters: %+v", config)
		}
	})
}

func TestValidateStageKeepsTriggerRestrictions(t *testing.T) {
	for _, test := range []struct {
		name, triggers, path string
		stage                automationspec.Stage
	}{
		{"Backlog board manual", "[{uses: manual, run_context: [workspace]}]", "", automationspec.Backlog},
		{"Verify dual manual", "[{uses: manual, run_context: [task, workspace]}]", "", automationspec.Verify},
		{"Implement board manual", "[{uses: manual, run_context: [workspace]}]", "", automationspec.Implement},
		{"Done dual manual", "[{uses: manual, run_context: [task, workspace]}]", "triggers[0].run_context", automationspec.Done},
		{"mixed Backlog schedule and entry", "[{uses: schedule, config: {cron: '0 9 * * *'}}, {uses: task_enters_stage}]", "", automationspec.Backlog},
		{"mixed Verify schedule and PR", "[{uses: schedule, config: {cron: '0 9 * * *'}}, {uses: pull_request_updated}]", "", automationspec.Verify},
		{"custom stage manual", "[{uses: manual}]", "", "custom-checks"},
		{"custom stage entry and webhook", "[{uses: task_enters_stage}, {uses: webhook, config: {webhook_id: 1f0c3c55-4a8f-4a8e-9a43-2a7d8f6b6f10}}]", "", "custom-checks"},
		{"custom stage workspace manual", "[{uses: manual, run_context: [workspace]}]", "", "custom-checks"},
		{"custom stage dual manual", "[{uses: manual, run_context: [task, workspace]}]", "", "custom-checks"},
		{"custom stage schedule", "[{uses: schedule, config: {cron: '0 9 * * *'}}]", "triggers[0].uses", "custom-checks"},
		{"custom stage exit", "[{uses: task_leaves_stage}]", "triggers[0].uses", "custom-checks"},
	} {
		t.Run(test.name, func(t *testing.T) {
			document, err := automationspec.Parse(definitionHeader + "triggers: " + test.triggers + "\n" + bashStep)
			if err != nil {
				t.Fatal(err)
			}
			err = automationspec.ValidateStage(document, test.stage)
			if test.path == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var diagnostic *automationspec.Diagnostic
			if !errors.As(err, &diagnostic) || diagnostic.Path != test.path {
				t.Fatalf("expected stage diagnostic at %s, got %v", test.path, err)
			}
		})
	}
}

func TestValidateDispatchRequiresOneTaskManualTrigger(t *testing.T) {
	for _, test := range []struct{ triggers, path string }{
		{"[{uses: manual}]", ""},
		{"[{uses: manual, run_context: [task]}]", ""},
		{"[{uses: manual, run_context: [workspace]}]", "triggers[0].run_context"},
		{"[{uses: manual, run_context: [task, workspace]}]", "triggers[0].run_context"},
		{"[{uses: manual}, {uses: task_enters_stage}]", "triggers"},
		{"[{uses: task_enters_stage}]", "triggers"},
	} {
		t.Run(test.triggers, func(t *testing.T) {
			document, err := automationspec.Parse(definitionHeader + "triggers: " + test.triggers + "\n" + bashStep)
			if err != nil {
				t.Fatal(err)
			}
			err = automationspec.ValidateDispatch(document)
			if test.path == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var diagnostic *automationspec.Diagnostic
			if !errors.As(err, &diagnostic) || diagnostic.Path != test.path {
				t.Fatalf("expected dispatch diagnostic at %s, got %v", test.path, err)
			}
		})
	}
}

func TestIntegrationBindingsRoundTrip(t *testing.T) {
	source := definitionHeader + "integrations:\n  github:\n    uses: engineering-github\n  jira:\n    uses: engineering-jira\n  slack:\n    uses: engineering-slack\n  gitlab:\n    uses: engineering-gitlab\n" + manualTrigger + bashStep
	document, err := automationspec.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := automationspec.Encode(document.Definition)
	if err != nil {
		t.Fatal(err)
	}
	again, err := automationspec.Parse(encoded)
	if err != nil || !reflect.DeepEqual(document.Definition, again.Definition) {
		t.Fatalf("bindings changed: %s (%v)", encoded, err)
	}
	for _, invalid := range []string{"integrations: {github: {uses: ''}}\n", "integrations: {unknown: {uses: connection}}\n", "integrations: {discord: {uses: connection}}\n", "integrations: {slack: {id: connection}}\n", "integrations:\n  slack: {uses: first}\n  slack: {uses: second}\n"} {
		if _, err := automationspec.Parse(definitionHeader + invalid + manualTrigger + bashStep); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
