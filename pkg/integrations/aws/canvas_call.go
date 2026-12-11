package aws

import (
	"fmt"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/aws/common"
)

// canvasCall reuses the execution body without running canvas setup, writing
// canvas state, or dispatching its hooks. Actions that require those services
// must provide their own callable entry point.
type canvasCall struct {
	core.Action
	definition core.ActionCallDefinition
	pending    func(any) any
	project    func(any) any
}

func (a canvasCall) CallDefinition() core.ActionCallDefinition { return a.definition }

func (a canvasCall) Call(ctx core.ActionCallContext) (any, error) {
	ctx = common.ProtectRunnerCall(ctx)
	state := &callOutput{}
	metadata := &callMetadata{}
	requests := &callRequests{allow: a.pending != nil}
	err := a.Execute(core.ExecutionContext{
		Configuration: ctx.Configuration, Integration: ctx.Integration, HTTP: ctx.HTTP, Logger: ctx.Logger,
		Metadata: metadata, Requests: requests, ExecutionState: state,
	})
	if err != nil {
		return nil, err
	}
	if state.emitted {
		if a.project != nil {
			return a.project(state.result), nil
		}
		return state.result, nil
	}
	if a.pending != nil && metadata.value != nil {
		return a.pending(metadata.value), nil
	}
	return nil, fmt.Errorf("AWS action returned no result")
}

type callMetadata struct{ value any }

func (m *callMetadata) Get() any            { return m.value }
func (m *callMetadata) Set(value any) error { m.value = value; return nil }

type callRequests struct{ allow bool }

func (r *callRequests) ScheduleActionCall(string, map[string]any, time.Duration) error {
	if !r.allow {
		return fmt.Errorf("AWS action attempted to schedule an unsupported follow-up")
	}
	return nil
}

type callOutput struct {
	emitted bool
	result  any
}

func (o *callOutput) IsFinished() bool                  { return o.emitted }
func (*callOutput) IsCancelling() bool                  { return false }
func (*callOutput) SetKV(string, string) error          { return nil }
func (*callOutput) GetKV(string) (string, error)        { return "", core.ErrExecutionKVNotFound }
func (*callOutput) Pass() error                         { return fmt.Errorf("AWS action passed without a result") }
func (*callOutput) Cancel() error                       { return fmt.Errorf("AWS action was canceled") }
func (*callOutput) Fail(_ string, message string) error { return fmt.Errorf("%s", message) }

func (o *callOutput) Emit(channel, _ string, payloads []any) error {
	if channel != core.DefaultOutputChannel.Name || len(payloads) != 1 || o.emitted {
		return fmt.Errorf("AWS action returned an unexpected result")
	}
	o.result, o.emitted = payloads[0], true
	return nil
}

func (*callOutput) EmitAndContinue(string, string, []any) error {
	return fmt.Errorf("AWS action returned an unexpected intermediate result")
}

type callFields struct {
	strings  []string
	numbers  []string
	booleans []string
}

func (f callFields) schema() map[string]any {
	properties := map[string]any{}
	for _, name := range f.strings {
		properties[name] = map[string]any{"type": "string"}
	}
	for _, name := range f.numbers {
		properties[name] = map[string]any{"type": "number"}
	}
	for _, name := range f.booleans {
		properties[name] = map[string]any{"type": "boolean"}
	}
	return map[string]any{"type": "object", "properties": properties}
}
