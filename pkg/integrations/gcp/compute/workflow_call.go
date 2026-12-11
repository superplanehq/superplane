package compute

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

type operationStep struct {
	Method, Path, Operations string
	Body                     any
	IgnoreMissing            bool
}

type computeWorkflow struct {
	ID        uuid.UUID
	Deadline  time.Time `json:"deadline"`
	Action    string
	Owner     core.ActionCallExecution
	Steps     []operationStep
	Next      int
	Operation string
	Claimed   bool
	Failed    bool
	ErrorCode string `json:"errorCode,omitempty"`
}

func workflowDefinition(description string, readOnly bool) core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: description, ReadOnly: readOnly, RequiresExecutionDeadline: true, OutputSchema: core.ObjectCallSchema("GCPComputeWorkflow", map[string]any{
		"workflowId": map[string]any{"type": "string"},
		"state":      map[string]any{"type": "string", "enum": []string{"pending", "ready", "completed", "failed", "unconfirmed"}},
		"operation":  core.ObjectCallSchema("", map[string]any{"name": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}}),
		"errorCode":  map[string]any{"type": "string"},
		"failedStep": map[string]any{"type": "number", "description": "The one-based index of the failed step."},
	}, "workflowId", "state")}
}

type GetWorkflow struct{}
type AdvanceWorkflow struct{ GetWorkflow }

func (*GetWorkflow) Name() string { return "gcp.compute.getWorkflow" }
func (*GetWorkflow) Description() string {
	return "Read the current Compute Engine operation and workflow state."
}
func (*GetWorkflow) Configuration() []configuration.Field {
	return []configuration.Field{{Name: "workflowId", Type: configuration.FieldTypeString, Required: true}}
}
func (a *GetWorkflow) CallDefinition() core.ActionCallDefinition {
	return workflowDefinition(a.Description(), true)
}
func (*AdvanceWorkflow) Name() string { return "gcp.compute.advanceWorkflow" }
func (*AdvanceWorkflow) Description() string {
	return "Start the next step only after the previous operation succeeds."
}
func (a *AdvanceWorkflow) CallDefinition() core.ActionCallDefinition {
	return workflowDefinition(a.Description(), false)
}

func computeWorkflowStore(ctx core.ActionCallContext) (core.PublicationStore, error) {
	integration, ok := ctx.Integration.(core.PublicationIntegration)
	if !ok || ctx.Execution == nil || ctx.Execution.ID == uuid.Nil {
		return nil, fmt.Errorf("compute workflow storage is unavailable")
	}
	return integration.Publications(), nil
}

func (w computeWorkflow) key() string { return "gcp-runner-workflow:" + w.ID.String() }

func (w computeWorkflow) save(record *core.OrderedPublication) error {
	payload, err := json.Marshal(w)
	if err == nil {
		record.Payload = payload
	}
	return err
}

func startComputeWorkflow(ctx core.ActionCallContext, client *common.Client, action string, steps []operationStep) (any, error) {
	store, err := computeWorkflowStore(ctx)
	if err != nil {
		return nil, err
	}
	w := computeWorkflow{ID: uuid.New(), Owner: *ctx.Execution, Deadline: ctx.Execution.Deadline, Action: action, Steps: steps}
	if err := store.Update(w.key(), w.save); err != nil {
		return nil, err
	}
	return w.advance(ctx, store, client)
}

func readComputeWorkflow(ctx core.ActionCallContext) (computeWorkflow, core.PublicationStore, error) {
	store, err := computeWorkflowStore(ctx)
	if err != nil {
		return computeWorkflow{}, nil, err
	}
	value, _ := ctx.Configuration.(map[string]any)["workflowId"].(string)
	id, err := uuid.Parse(value)
	if err != nil {
		return computeWorkflow{}, nil, &core.ActionInputError{Err: fmt.Errorf("enter a valid workflowId")}
	}
	w := computeWorkflow{ID: id}
	record, err := store.Get(w.key())
	if err != nil {
		return w, nil, err
	}
	if record == nil || json.Unmarshal(record.Payload, &w) != nil || w.Owner.ID != ctx.Execution.ID || w.Owner.RunID != ctx.Execution.RunID || w.Owner.RunnerTaskID != ctx.Execution.RunnerTaskID || !time.Now().Before(w.Deadline) {
		return w, nil, &common.GCPAPIError{StatusCode: http.StatusNotFound, Message: "workflow not found"}
	}
	if ctx.IsActionEnabled == nil || !ctx.IsActionEnabled(w.Action) {
		return w, nil, &common.GCPAPIError{StatusCode: http.StatusForbidden, Message: "workflow action unavailable"}
	}
	return w, store, nil
}

func (*GetWorkflow) Call(ctx core.ActionCallContext) (any, error) {
	w, _, err := readComputeWorkflow(ctx)
	if err != nil {
		return nil, err
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	return w.status(ctx, client)
}

func (*AdvanceWorkflow) Call(ctx core.ActionCallContext) (any, error) {
	w, store, err := readComputeWorkflow(ctx)
	if err != nil {
		return nil, err
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	return w.advance(ctx, store, client)
}

func (w computeWorkflow) status(ctx core.ActionCallContext, client *common.Client) (map[string]any, error) {
	result := map[string]any{"workflowId": w.ID, "state": "ready"}
	if w.Failed {
		result["state"] = "failed"
		result["failedStep"] = w.Next + 1
		if w.ErrorCode != "" {
			result["errorCode"] = w.ErrorCode
		}
		return result, nil
	}
	if w.Claimed {
		result["state"] = "unconfirmed"
		return result, nil
	}
	if w.Next == len(w.Steps) {
		result["state"] = "completed"
	}
	if w.Operation == "" {
		return result, nil
	}
	body, err := client.Get(ctx.Context, w.Steps[w.Next-1].Operations+"/"+w.Operation)
	if err != nil {
		return nil, err
	}
	op, err := common.DecodeObject(body)
	if err != nil {
		return nil, err
	}
	operationStatus, _ := op["status"].(string)
	result["operation"] = map[string]any{"name": w.Operation, "status": operationStatus}
	if operationStatus != "DONE" {
		result["state"] = "pending"
	} else if op["error"] != nil || op["httpErrorStatusCode"] != nil {
		result["state"] = "failed"
		result["failedStep"] = w.Next
		result["errorCode"] = "operation_failed"
	}
	return result, nil
}

func (w computeWorkflow) advance(ctx core.ActionCallContext, store core.PublicationStore, client *common.Client) (any, error) {
	status, err := w.status(ctx, client)
	if err != nil || status["state"] != "ready" {
		return status, err
	}
	step := w.Steps[w.Next]
	// Claim before any provider write. An uncertain response must not replay the step.
	err = store.Update(w.key(), func(record *core.OrderedPublication) error {
		var current computeWorkflow
		if err := json.Unmarshal(record.Payload, &current); err != nil {
			return err
		}
		if current.Claimed || current.Failed || current.Next != w.Next || current.Operation != w.Operation {
			return &common.GCPAPIError{StatusCode: http.StatusConflict, Message: "workflow already advanced"}
		}
		w.Claimed = true
		return w.save(record)
	})
	if err != nil {
		return nil, err
	}
	var body []byte
	if step.Method == http.MethodDelete {
		body, err = client.Delete(ctx.Context, step.Path)
	} else {
		body, err = client.Post(ctx.Context, step.Path, step.Body)
	}
	name := ""
	if err == nil {
		name, err = operationNameFromResponse(body, "compute workflow step")
		if err == nil {
			err = common.ValidateResourceSegments(name)
		}
	}
	if err != nil && !(step.IgnoreMissing && common.IsNotFoundError(err)) {
		var response *common.GCPAPIError
		if errors.As(err, &response) && response.StatusCode >= 400 && response.StatusCode < 500 {
			w.Claimed, w.Failed = false, true
			w.ErrorCode = fmt.Sprintf("http_%d", response.StatusCode)
			if err := store.Update(w.key(), w.save); err != nil {
				return nil, err
			}
			return w.status(ctx, client)
		}
		return map[string]any{"workflowId": w.ID, "state": "unconfirmed"}, nil
	}
	w.Next++
	w.Operation, w.Claimed = name, false
	if err := store.Update(w.key(), w.save); err != nil {
		return nil, err
	}
	state := "pending"
	if name == "" {
		state = "ready"
		if w.Next == len(w.Steps) {
			state = "completed"
		}
	}
	return map[string]any{"workflowId": w.ID, "state": state}, nil
}

func boundComputeResource(project, specifiedProject string, parts ...string) error {
	if specifiedProject != "" && specifiedProject != project {
		return &core.ActionInputError{Err: fmt.Errorf("resource must belong to the connected project")}
	}
	return common.ValidateResourceSegments(append(parts, project)...)
}

func jsonDecodeCall(ctx core.ActionCallContext, spec any) error {
	if err := mapstructure.Decode(ctx.Configuration, spec); err != nil {
		return &core.ActionInputError{Err: err}
	}
	return nil
}

func zoneOperationSteps(project, zone, instance string) (string, string) {
	parent := fmt.Sprintf("projects/%s/zones/%s", project, zone)
	return parent + "/instances/" + instance, parent + "/operations"
}

func (*UpdateVMInstanceType) CallDefinition() core.ActionCallDefinition {
	return workflowDefinition("Start a VM type change. Use getWorkflow and advanceWorkflow to stop, resize, and optionally restart the VM.", false)
}

func (a *UpdateVMInstanceType) Call(ctx core.ActionCallContext) (any, error) {
	var spec UpdateVMInstanceTypeSpec
	if err := jsonDecodeCall(ctx, &spec); err != nil {
		return nil, err
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	project, zone, name, err := instanceCallTarget(client, spec.Instance)
	if err != nil {
		return nil, err
	}
	machine := lastSegment(spec.MachineType)
	if err := common.ValidateResourceSegments(machine); err != nil {
		return nil, err
	}
	path, operations := zoneOperationSteps(project, zone, name)
	body, err := client.Get(ctx.Context, path)
	if err != nil {
		return nil, err
	}
	instance, err := common.DecodeObject(body)
	if err != nil {
		return nil, err
	}
	var steps []operationStep
	if instance["status"] != "TERMINATED" {
		steps = append(steps, operationStep{Method: http.MethodPost, Path: path + "/stop", Operations: operations})
	}
	steps = append(steps, operationStep{Method: http.MethodPost, Path: path + "/setMachineType", Operations: operations, Body: map[string]any{"machineType": fmt.Sprintf("zones/%s/machineTypes/%s", zone, machine)}})
	if spec.RestartAfterUpdate == nil || *spec.RestartAfterUpdate {
		steps = append(steps, operationStep{Method: http.MethodPost, Path: path + "/start", Operations: operations})
	}
	return startComputeWorkflow(ctx, client, a.Name(), steps)
}

func instanceCallTarget(client *common.Client, input string) (string, string, string, error) {
	specifiedProject, zone, name, err := parseInstancePath(input)
	if err != nil {
		return "", "", "", &core.ActionInputError{Err: err}
	}
	project := client.ProjectID()
	return project, zone, name, boundComputeResource(project, specifiedProject, zone, name)
}

func (*UpdateImage) CallDefinition() core.ActionCallDefinition {
	definition := workflowDefinition("Start an image update. Use getWorkflow and advanceWorkflow to complete each change.", false)
	definition.PartialUpdate = true
	return definition
}

func (a *UpdateImage) Call(ctx core.ActionCallContext) (any, error) {
	var spec UpdateImageSpec
	if err := jsonDecodeCall(ctx, &spec); err != nil {
		return nil, err
	}
	if err := validateDeprecationState(spec.DeprecationState); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	specified, name, err := parseImagePath(spec.Image)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	project := client.ProjectID()
	if err := boundComputeResource(project, specified, name); err != nil {
		return nil, err
	}
	parent := "projects/" + project + "/global"
	path, operations := parent+"/images/"+name, parent+"/operations"
	var steps []operationStep
	if _, supplied := ctx.Configuration.(map[string]any)["labels"]; supplied {
		body, err := client.Get(ctx.Context, path)
		if err != nil {
			return nil, err
		}
		var image imageGetResp
		if err := json.Unmarshal(body, &image); err != nil {
			return nil, err
		}
		labels := map[string]string{}
		if len(spec.Labels) > 0 {
			labels = mergeImageLabels(image.Labels, imageLabelsFromEntries(spec.Labels))
		}
		steps = append(steps, operationStep{Method: http.MethodPost, Path: path + "/setLabels", Operations: operations, Body: map[string]any{"labels": labels, "labelFingerprint": image.LabelFingerprint}})
	}
	if state := desiredDeprecationState(spec.DeprecationState); state != "" {
		body := map[string]any{"state": state}
		if replacement := strings.TrimSpace(spec.Replacement); replacement != "" && state != ImageStateActive {
			body["replacement"] = resolveImageURL(project, replacement)
		}
		steps = append(steps, operationStep{Method: http.MethodPost, Path: path + "/deprecate", Operations: operations, Body: body})
	}
	if len(steps) == 0 {
		return nil, &core.ActionInputError{Err: fmt.Errorf("no changes to apply")}
	}
	return startComputeWorkflow(ctx, client, a.Name(), steps)
}
