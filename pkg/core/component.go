package core

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/oidc"
)

var (
	ErrSecretKeyNotFound   = errors.New("secret or key not found")
	ErrExecutionKVNotFound = errors.New("execution kv not found")
	ErrQueueItemDeferred   = errors.New("queue item deferred")
	// ErrEventPayloadTooLarge rejects an emission before any output is stored.
	ErrEventPayloadTooLarge = errors.New("event payload too large")
)

/*
 * ExecutionContext allows the component
 * to control the state and metadata of each execution of it.
 */
type ExecutionContext struct {
	ID                uuid.UUID
	RunID             uuid.UUID
	WorkflowID        string
	OrganizationID    string
	CanvasName        string
	NodeID            string
	NodeName          string
	SourceNodeID      string
	BaseURL           string
	Data              any
	Configuration     any
	Logger            *log.Entry
	HTTP              HTTPContext
	DialTCP           TCPDialer
	Metadata          MetadataWriter
	NodeMetadata      MetadataReader
	ExecutionState    ExecutionStateContext
	Requests          RequestContext
	Auth              AuthReader
	Integration       IntegrationContext
	Secrets           SecretsContext
	CanvasMemory      CanvasMemoryContext
	Webhook           NodeWebhookContext
	Expressions       ExpressionContext
	OIDC              oidc.Provider
	Apps              AppExecutionContext
	Publications      PublicationContext
	Runs              RunExecutionContext
	Factory           FactoryContext
	Usage             UsageRecorder
	HostedLLM         HostedLLMContext
	RunnerTasks       RunnerTaskContext
	CodexSubscription CodexSubscriptionContext
	// ClaudeSubscription is nil outside Factory canvases.
	ClaudeSubscription ClaudeSubscriptionContext
	// ResolvedEnvironment stays in this execution so startup does not resolve credentials twice.
	ResolvedEnvironment *ResolvedEnvironment
	// RunnerEnvironment is prepared by the trusted owner, never decoded from component configuration.
	RunnerEnvironment       map[string]string
	RunnerEnvironmentRemove []string
	// RunnerPlanningReadOnly marks a planning run without its own session token.
	RunnerPlanningReadOnly bool
	// RunnerFinitePlanning permits scoped task tools on a read-only Planning run.
	RunnerFinitePlanning bool
}

// CodexSubscriptionLease is one run using a factory ChatGPT connection.
type CodexSubscriptionLease struct {
	ConnectionID uuid.UUID
	FactoryID    uuid.UUID
	Generation   int64
}

// CodexSubscriptionContext reserves the factory ChatGPT connection before a task is created.
type CodexSubscriptionContext interface {
	Reserve(taskID uuid.UUID, model string) (CodexSubscriptionLease, error)
}

type ClaudeSubscriptionLease struct {
	ConnectionID      uuid.UUID
	CredentialVersion int64
}

// ClaudeSubscriptionContext reserves the run owner's connection for a task.
type ClaudeSubscriptionContext interface {
	Reserve(taskID uuid.UUID, model string) (ClaudeSubscriptionLease, error)
}

type AppExecutionContext interface {
	Broadcast(payload any) error
}

type ExpressionContext interface {
	Run(expression string) (any, error)
	RunWithExtraVariables(expression string, variables map[string]any) (any, error)
}

/*
 * Components / triggers / applications should always
 * use this context instead of the net/http directly for executing HTTP requests.
 *
 * This makes it easy for us to write unit tests for the implementations,
 * and also makes it easier to control HTTP timeouts for everything in one place.
 */
type HTTPContext interface {
	Do(*http.Request) (*http.Response, error)
}

/*
 * ExecutionContext allows the component
 * to control the state and metadata of each execution of it.
 */
type SetupContext struct {
	WorkflowID    string
	NodeID        string
	Logger        *log.Entry
	Configuration any
	HTTP          HTTPContext
	Metadata      MetadataWriter
	Requests      RequestContext
	Auth          AuthReader
	Integration   IntegrationContext
	Webhook       NodeWebhookContext
	Apps          AppContext
	// Factory is set only for apps that a factory owns.
	Factory FactoryContext
}

type CanvasMemoryContext interface {
	Add(namespace string, values any) error
	Find(namespace string, matches map[string]any) ([]any, error)
	FindFirst(namespace string, matches map[string]any) (any, error)
}

type CanvasMemoryRecord struct {
	ID     uuid.UUID
	Values any
}

/*
 * ExecutionStateContext allows components to control execution lifecycle.
 */
type ExecutionStateContext interface {
	IsFinished() bool
	IsCancelling() bool
	SetKV(key, value string) error
	GetKV(key string) (string, error)

	/*
	 * Pass the execution, emitting a payload to the specified channel.
	 * Returns ErrEventPayloadTooLarge without emitting if an event exceeds the size limit.
	 */
	Emit(channel, payloadType string, payloads []any) error

	/*
	 * Emit a payload but keep the execution active for further work.
	 */
	EmitAndContinue(channel, payloadType string, payloads []any) error

	/*
	 * Pass the execution, without emitting any payloads from it.
	 */
	Pass() error

	/*
	 * Fails the execution.
	 * No payloads are emitted.
	 */
	Fail(reason, message string) error

	/*
	 * Cancels the execution.
	 * No payloads are emitted.
	 */
	Cancel() error
}

/*
 * RequestContext allows the execution to schedule
 * work with the processing engine.
 */
type RequestContext interface {

	//
	// Allows the scheduling of a certain component action at a later time
	//
	ScheduleActionCall(actionName string, parameters map[string]any, interval time.Duration) error
}

/*
 * ProcessQueueContext is provided to components to process a node's queue item.
 * It mirrors the data the queue worker would otherwise use to create executions.
 */
type ProcessQueueContext struct {
	WorkflowID    string
	NodeID        string
	RootEventID   string
	EventID       string
	SourceNodeID  string
	Configuration any
	Input         any
	Expressions   ExpressionContext

	//
	// Deletes the queue item
	//
	DequeueItem func() error

	//
	// Defers the queue item by moving it to the back of the node queue.
	//
	DeferQueueItem func() error

	//
	// Updates the state of the node
	//
	UpdateNodeState func(state string) error

	//
	// Creates a pending execution for this queue item.
	//
	CreateExecution func() (*ExecutionContext, error)

	//
	// Finds an execution by a key-value pair.
	// Returns an ExecutionContext.
	//
	FindExecutionByKV func(key string, value string) (*ExecutionContext, error)

	//
	// MaxConcurrency is the node's effective concurrency max.
	// Self-managed components use it to gate how much concurrent work
	// they start, since the queue worker does not capacity-gate their
	// queue items.
	//
	MaxConcurrency int

	//
	// CountRunningExecutions returns how many executions of this node
	// currently occupy a concurrency slot: pending, started, or
	// cancelling. Pending counts so that items processed in the same
	// pass cannot all pass a limit check before any execution starts.
	//
	CountRunningExecutions func() (int64, error)

	//
	// DistinctIncomingSources returns the distinct upstream
	// source nodes connected to this node (ignoring multiple channels from the
	// same source)
	//
	DistinctIncomingSources func() ([]Node, error)
}

type SecretsContext interface {
	GetKey(secretName, keyName string) ([]byte, error)
	GetSecretKeys(secretName string) (map[string][]byte, error)
	GetIntegrationSecrets(installationName string) (IntegrationSecrets, error)
}

type User struct {
	ID    string `mapstructure:"id" json:"id"`
	Name  string `mapstructure:"name" json:"name"`
	Email string `mapstructure:"email" json:"email"`
}

type RoleRef struct {
	Name        string `mapstructure:"name" json:"name"`
	DisplayName string `mapstructure:"displayName" json:"displayName"`
}

type GroupRef struct {
	Name        string `mapstructure:"name" json:"name"`
	DisplayName string `mapstructure:"displayName" json:"displayName"`
}

type Node struct {
	ID string `mapstructure:"id" json:"id"`
}

// ExecutionOutput contains owner-prepared fields for one output channel.
type ExecutionOutput struct {
	Fields       map[string]any
	ErrorMessage string
}
