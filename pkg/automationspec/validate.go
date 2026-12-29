package automationspec

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/triggers/schedule"
)

var fullRepositoryName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// InvalidPROpenedRepository returns the first malformed or duplicate entry.
func InvalidPROpenedRepository(repositories []string) (int, string) {
	seen := make(map[string]bool, len(repositories))
	for i, repository := range repositories {
		if !fullRepositoryName.MatchString(repository) {
			return i, "Enter a full repository name, such as acme/app."
		}
		canonical := models.CanonicalContextRepo(repository)
		if seen[canonical] {
			return i, "Select each repository once."
		}
		seen[canonical] = true
	}
	return -1, ""
}

func (d *Document) validateSemantics() error {
	if err := d.validateInputs(); err != nil {
		return err
	}
	d.Fleet = strings.TrimSpace(d.Fleet)
	if d.Timeout != "" {
		seconds, err := ParseDuration(d.Timeout)
		if err != nil {
			return d.Diagnostic("timeout", err.Error())
		}
		d.TimeoutSeconds = seconds
		d.Timeout = FormatDuration(seconds)
	}
	if d.Agent != nil && d.Agent.Timeout != "" {
		seconds, err := ParseDuration(d.Agent.Timeout)
		if err != nil {
			return d.Diagnostic("agent.timeout", err.Error())
		}
		if d.Timeout != "" && seconds != d.TimeoutSeconds {
			return d.Diagnostic("agent.timeout", "Use one timeout value for this automation.")
		}
		d.TimeoutSeconds = seconds
		d.Agent.Timeout = FormatDuration(seconds)
	}
	ids := make(map[string]bool)
	webhooks := make(map[string]bool)
	for index, trigger := range d.Triggers {
		triggerPath := itemPath("triggers", index)
		for contextIndex, context := range trigger.RunContext {
			if trigger.Uses != Manual && context != trigger.defaultRunContext() {
				return d.Diagnostic(itemPath(triggerPath+".run_context", contextIndex), "This trigger requires "+trigger.defaultRunContext()+" context.")
			}
		}
		if trigger.ID != "" {
			if ids[trigger.ID] {
				return d.Diagnostic(triggerPath+".id", "Give each trigger a unique ID.")
			}
			ids[trigger.ID] = true
		}
		if trigger.Uses == Webhook {
			var id uuid.UUID
			var err error
			if trigger.Config != nil {
				id, err = uuid.Parse(trigger.Config.WebhookID)
			}
			if trigger.Config == nil || err != nil {
				return d.Diagnostic(triggerPath+".config.webhook_id", "Enter the ID of a webhook from the workspace settings.")
			}
			if webhooks[id.String()] {
				return d.Diagnostic(triggerPath+".config.webhook_id", "Use each webhook once.")
			}
			webhooks[id.String()] = true
			continue
		}
		if trigger.Uses == GitHubPullRequest {
			trigger.Config.Repository = strings.TrimSpace(trigger.Config.Repository)
			continue
		}
		if trigger.Uses == PullRequestOpened && trigger.Config != nil {
			if i, message := InvalidPROpenedRepository(trigger.Config.Repositories); i >= 0 {
				return d.Diagnostic(itemPath(triggerPath+".config.repositories", i), message)
			}
		}
		if trigger.Uses == Scheduled && trigger.Config != nil {
			cron := strings.TrimSpace(trigger.Config.Cron)
			offset := trigger.Config.Timezone
			if offset == "" {
				offset = "0"
			}
			hours, err := strconv.ParseFloat(offset, 64)
			if err != nil || math.IsNaN(hours) || math.IsInf(hours, 0) || hours < -12 || hours > 14 {
				return d.Diagnostic(triggerPath+".config.timezone", "Use a UTC offset from -12 through 14, such as \"5.5\".")
			}
			config := schedule.Configuration{Type: schedule.TypeCron, CronExpression: &cron, Timezone: &offset}
			if _, err := schedule.NextTrigger(config, time.Now()); err != nil {
				return d.Diagnostic(triggerPath+".config.cron", err.Error())
			}
		}
	}

	return nil
}

func (d *Document) rejectReplacedFields() error {
	replacements := map[string]string{
		"timeout_seconds": "timeout", "execution_timeout_seconds": "timeout", "runs_on_task": "triggers[].run_context",
		"enable_reviewer":     "agent.enable_reviewer",
		"skip_setup_commands": "agent.skip_setup_commands", "skip_repository_checkout": "agent.skip_repository_checkout",
	}
	for index := 0; index < len(d.root.Content)-1; index += 2 {
		key := d.root.Content[index]
		if replacement := replacements[key.Value]; replacement != "" {
			return at(key.Value, key, "Use "+replacement+" instead of "+key.Value+".")
		}
	}
	if agent := mappingProperty(d.root, "agent").value; agent != nil {
		for old, replacement := range map[string]string{"instructions": "additional_instructions", "timeout_seconds": "timeout", "execution_timeout_seconds": "timeout"} {
			if field := mappingProperty(agent, old); field.key != nil {
				return at("agent."+old, field.key, "Use "+replacement+" instead of "+old+".")
			}
		}
	}
	triggers := mappingProperty(d.root, "triggers").value
	if triggers == nil {
		return nil
	}
	for index, trigger := range triggers.Content {
		prefix := itemPath("triggers", index)
		if field := mappingProperty(trigger, "use"); field.key != nil {
			return at(prefix+".use", field.key, "Use uses instead of use.")
		}
		if config := mappingProperty(trigger, "config").value; config != nil {
			if field := mappingProperty(config, "utc_offset"); field.key != nil {
				return at(prefix+".config.utc_offset", field.key, "Use timezone instead of utc_offset.")
			}
		}
	}
	return nil
}
