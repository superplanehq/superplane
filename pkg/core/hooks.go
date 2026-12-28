package core

import (
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/configuration"
)

// RetryTriggerHook asks the worker to keep the same pending request until RunAt.
type RetryTriggerHook struct {
	RunAt time.Time
}

func (e *RetryTriggerHook) Error() string {
	return "retry trigger hook at " + e.RunAt.String()
}

type HookType string

const (
	HookTypeInternal HookType = "internal"
	HookTypeUser     HookType = "user"
)

type Hook struct {
	Type       HookType
	Name       string
	Parameters []configuration.Field
}

/*
 * Context for executing a action hook.
 */
type ActionHookContext struct {
	Name           string
	Configuration  any
	Parameters     map[string]any
	Logger         *log.Entry
	HTTP           HTTPContext
	DialTCP        TCPDialer
	Metadata       MetadataWriter
	ExecutionState ExecutionStateContext
	Publications   PublicationContext
	Auth           AuthReader
	Requests       RequestContext
	Integration    IntegrationContext
	Secrets        SecretsContext
	Runs           RunExecutionContext
	Factory        FactoryContext
	Usage          UsageRecorder
	HostedLLM      HostedLLMContext
	RunnerTasks    RunnerTaskContext
}

/*
 * Context for executing a trigger hook.
 */
type TriggerHookContext struct {
	Name          string
	Parameters    map[string]any
	Configuration any
	Logger        *log.Entry
	HTTP          HTTPContext
	Metadata      MetadataWriter
	Requests      RequestContext
	Events        EventContext
	Webhook       NodeWebhookContext
	Integration   IntegrationContext
}

/*
 * Context for executing a integration hook.
 */
type IntegrationHookContext struct {
	Name            string
	Parameters      any
	Configuration   any
	WebhooksBaseURL string
	Logger          *log.Entry
	Requests        RequestContext
	Integration     IntegrationContext
	HTTP            HTTPContext
}
