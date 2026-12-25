package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/grpc/codes"
)

type Runtime struct {
	Auth   authorization.PermissionChecker
	Intake factories.IntakeDependencies
	// BaseURL is the installation's web app base URL. Task and workspace URLs are built from it.
	BaseURL string
}

func Tools(labelsEnabled bool) []Tool {
	tools := []Tool{
		{
			Name:        "list_workspaces",
			Annotations: &ToolAnnotations{Title: "List workspaces", ReadOnlyHint: true},
			Description: "List workspaces this connection can use. Each workspace has an ID, name, slug, and URL.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "list_task_labels",
			Annotations: &ToolAnnotations{Title: "List task labels", ReadOnlyHint: true},
			Description: "Search the workspace for reusable task labels by name. Returns up to 100 labels and the total match count.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"search": map[string]any{"type": "string"},
				"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"offset": map[string]any{"type": "integer", "minimum": 0},
			}},
		},
		{
			Name:        "update_task_labels",
			Annotations: &ToolAnnotations{Title: "Update task labels", DestructiveHint: true},
			Description: "Add or remove labels only when instructed. Reuse workspace names. Adding a new name creates it. Specify at least one name. Other labels stay on the task.",
			InputSchema: map[string]any{"type": "object", "required": []string{"task"}, "properties": map[string]any{
				"task":   map[string]any{"type": "string", "description": "Task ID, number, or key."},
				"add":    labelNamesSchema("Names to add."),
				"remove": labelNamesSchema("Names to remove from this task."),
			}},
		},
		{
			Name:        "list_tasks",
			Annotations: &ToolAnnotations{Title: "List tasks", ReadOnlyHint: true},
			Description: "List tasks in the workspace by state, creator or owner, or source issue URL. Draft means Backlog, open means in progress, and closed means finished. The list excludes archived tasks.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"labels": labelNamesSchema("Match any of these task label names."),
					"states": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string", "enum": []string{"draft", "open", "closed"}},
						"description": "Task states to include. Omit to list every state.",
					},
					"mine": map[string]any{
						"type":        "boolean",
						"description": "When true, return tasks assigned to you or created by you.",
					},
					"before_id": map[string]any{
						"type":        "string",
						"description": "Return the next page older than this task id.",
					},
					"source_url": map[string]any{
						"type":        "string",
						"description": "Full issue URL. GitHub matches the repository and issue number. Issue 12 does not match issue 123. Archived tasks stay hidden.",
					},
				},
			},
		},
		{
			Name:        "get_task_report",
			Annotations: &ToolAnnotations{Title: "Get task report", ReadOnlyHint: true},
			Description: "Return recorded usage, pull requests, line dispatches, and automation runs for one task, including archived tasks. Missing usage totals mean no usage is recorded. vm_duration_seconds measures runner time. Run counts cover all associated runs. The runs list is one page.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task": map[string]any{
						"type":        "string",
						"description": "Task id, number, or key.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Run page size. The default is 50. The maximum is 200.",
					},
					"before": map[string]any{
						"type":        "string",
						"description": "Run cursor from next_run_before. Omit it for the first page.",
					},
				},
				"required": []string{"task"},
			},
		},
		{
			Name:        "run_merge_confidence",
			Annotations: &ToolAnnotations{Title: "Run merge confidence", DestructiveHint: true, OpenWorldHint: true},
			Description: "Start new Merge confidence assessments for eligible tracked open pull requests on a task in Verify. A repeat call starts new assessments. The saved settings can publish results or update an earlier pull request comment. The call does not wait for completion.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"task": map[string]any{"type": "string", "description": "Task id, number, or key."}},
				"required":   []string{"task"},
			},
		},
		{
			Name:        "get_task",
			Annotations: &ToolAnnotations{Title: "Get task", ReadOnlyHint: true},
			Description: "Return one task by ID, number, or key. Archived tasks are not available.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"task": map[string]any{"type": "string", "description": "Task id, number, or key."}},
				"required":   []string{"task"},
			},
		},
		{
			Name:        "list_task_artifacts",
			Annotations: &ToolAnnotations{Title: "List task artifacts", ReadOnlyHint: true},
			Description: "List artifact details for a task. The response includes download URLs when available and does not include file contents.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"task": map[string]any{"type": "string", "description": "Task id, number, or key."}},
				"required":   []string{"task"},
			},
		},
		{
			Name:        "get_task_agent",
			Annotations: &ToolAnnotations{Title: "Get task agent", ReadOnlyHint: true},
			Description: "Return the refinement session state, messages, and any open survey for a task. If the task has no refinement session, the call returns an error.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"task": map[string]any{"type": "string", "description": "Task id, number, or key."}},
				"required":   []string{"task"},
			},
		},
		{
			Name:        "send_task_message",
			Annotations: &ToolAnnotations{Title: "Send task message", DestructiveHint: true, OpenWorldHint: true},
			Description: "Send a message to the refinement agent on a draft task. Each call stores another message and closes any open survey. It can restart refinement and add the sender as an owner. The call does not wait for a reply.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task":    map[string]any{"type": "string", "description": "Task id, number, or key."},
					"message": map[string]any{"type": "string", "description": "Message text for the agent."},
				},
				"required": []string{"task", "message"},
			},
		},
		{
			Name:        "create_task",
			Annotations: &ToolAnnotations{Title: "Create task", DestructiveHint: true, OpenWorldHint: true},
			Description: "Create a draft task. A repeat call can create another task. SuperPlane sets the default owner and can start refinement and automatic Backlog automations. It moves referenced workspace files to the new task, so a repeat call cannot reuse those files.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"labels":      labelNamesSchema("Only classify tasks when instructed. Reuse workspace names. New names create labels."),
					"title":       map[string]any{"type": "string", "description": "Short task title."},
					"description": map[string]any{"type": "string", "description": "Task description in markdown."},
				},
				"required": []string{"title"},
			},
		},
		{
			Name:        "hand_off_task",
			Annotations: &ToolAnnotations{Title: "Hand off task", DestructiveHint: true, OpenWorldHint: true},
			Description: "Create a task and store the plan as its spec. A repeat call can create another task. Referenced workspace files move to the new task. Implement starts the implementation stage. Verify starts checks and automations for open pull requests in workspace repositories. If member subscriptions are required and no owner is eligible, the task stays in Backlog with a pending handoff.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"labels":           labelNamesSchema("Only classify tasks when instructed. Reuse workspace names. New names create labels."),
					"title":            map[string]any{"type": "string", "description": "Short task title."},
					"description":      map[string]any{"type": "string", "description": "Task description in markdown."},
					"plan":             map[string]any{"type": "string", "description": "Implementation plan stored as the task spec."},
					"column":           map[string]any{"type": "string", "enum": []string{"implement", "verify"}, "description": "Board column to hand the task to."},
					"pull_request_url": map[string]any{"type": "string", "description": "Open pull request URL (GitHub or Bitbucket). Verify needs this value or pull_request_urls."},
					"pull_request_urls": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Open pull request URLs, one for each changed workspace repository. Use this when the change has more than one pull request.",
					},
					"line": map[string]any{"type": "string", "description": "Line name. Required when the workspace has more than one line."},
				},
				"required": []string{"title", "plan", "column"},
			},
		},
		{
			Name:        "archive_task",
			Description: "Archive a draft or open task and request cancellation of its runs. Archived tasks stay hidden from normal listings. Already archived tasks remain archived. Already closed tasks with another result cannot be archived.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"task": map[string]any{"type": "string", "description": "Task id, number, or key."}},
				"required":   []string{"task"},
			},
		},
		{
			Name:        "assign_task",
			Annotations: &ToolAnnotations{Title: "Assign task", DestructiveHint: true},
			Description: "Replace all current owners with one owner, or clear all owners with unassign. The two options are mutually exclusive. A repeat call with the same values leaves the owner list unchanged but updates the task timestamp.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task":     map[string]any{"type": "string", "description": "Task id, number, or key."},
					"assignee": map[string]any{"type": "string", "description": "Workspace member email, GitHub login, or user id."},
					"unassign": map[string]any{"type": "boolean", "description": "When true, clear every owner."},
				},
				"required": []string{"task"},
			},
		},
		{
			Name:        "list_members",
			Annotations: &ToolAnnotations{Title: "List members", ReadOnlyHint: true},
			Description: "List human members of this organization with their IDs, names, email addresses, and GitHub logins when available.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
	}
	if !labelsEnabled {
		tools = slices.DeleteFunc(tools, func(tool Tool) bool { return taskLabelTool(tool.Name) })
	}
	for i := range tools {
		if !labelsEnabled {
			properties, _ := tools[i].InputSchema["properties"].(map[string]any)
			delete(properties, "labels")
		}
		// Older clients use annotations.title instead of the top-level title.
		if tools[i].Annotations != nil {
			tools[i].Title = tools[i].Annotations.Title
		}
		if tools[i].Name == "list_members" || tools[i].Name == "list_workspaces" {
			continue
		}
		tools[i] = withWorkspaceArgument(tools[i])
	}
	return tools
}

func withWorkspaceArgument(tool Tool) Tool {
	if tool.InputSchema == nil {
		tool.InputSchema = map[string]any{"type": "object"}
	}
	properties, _ := tool.InputSchema["properties"].(map[string]any)
	if properties == nil {
		properties = map[string]any{}
		tool.InputSchema["properties"] = properties
	}
	properties["workspace"] = map[string]any{
		"type":        "string",
		"description": "Workspace id from list_workspaces. Required when this connection can use more than one workspace.",
	}
	return tool
}

func (rt *Runtime) CallTool(ctx context.Context, claims *AccessClaims, name string, args map[string]any) (result ToolResult, err error) {
	defer func() {
		outcome := "success"
		if err != nil || result.IsError {
			outcome = "failure"
		}
		logging.AddRequestLogFields(ctx, log.Fields{"outcome": outcome})
	}()
	if rt == nil || rt.Auth == nil || claims == nil {
		return ToolResult{}, ToolError("Not found")
	}
	logging.AddRequestLogFields(ctx, log.Fields{
		"action": name,
		"object": "task",
	})
	if (taskLabelTool(name) || args["labels"] != nil) && !TaskLabelsEnabled(claims.OrgID) {
		return ToolResult{}, ToolError("Not found")
	}
	switch name {
	case "list_workspaces":
		logging.AddRequestLogFields(ctx, log.Fields{"object": "workspace"})
		return rt.listWorkspaces(ctx, claims, args)
	case "list_task_labels":
		return rt.listTaskLabels(ctx, claims, args)
	case "update_task_labels":
		return rt.updateTaskLabels(ctx, claims, args)
	case "list_tasks":
		return rt.listTasks(ctx, claims, args)
	case "get_task":
		return rt.getTask(ctx, claims, args)
	case "run_merge_confidence":
		return rt.runMergeConfidence(ctx, claims, args)
	case "get_task_report":
		return rt.getTaskReport(ctx, claims, args)
	case "list_task_artifacts":
		return rt.listTaskArtifacts(ctx, claims, args)
	case "get_task_agent":
		return rt.getTaskAgent(ctx, claims, args)
	case "send_task_message":
		return rt.sendTaskMessage(ctx, claims, args)
	case "create_task":
		return rt.createTask(ctx, claims, args)
	case "hand_off_task":
		return rt.handOffTask(ctx, claims, args)
	case "assign_task":
		return rt.assignTask(ctx, claims, args)
	case "archive_task":
		return rt.archiveTask(ctx, claims, args)
	case "list_members":
		logging.AddRequestLogFields(ctx, log.Fields{"object": "member"})
		return rt.listMembers(ctx, claims, args)
	default:
		logging.AddRequestLogFields(ctx, log.Fields{
			"action": "unknown_mcp_tool",
			"object": "mcp",
		})
		return ToolResult{}, ToolError("Unknown tool: " + name)
	}
}

func (rt *Runtime) listWorkspaces(ctx context.Context, claims *AccessClaims, _ map[string]any) (ToolResult, error) {
	if err := rt.authorize(ctx, claims, scopeRead); err != nil {
		return ToolResult{}, err
	}
	if !OrganizationAllowsPublicMCP(claims.OrgID) || !organizationAllowsFactories(claims.OrgID) {
		return ToolResult{}, ToolError("Not found")
	}
	rows := make([]workspaceRow, 0, len(claims.WorkspaceIDs()))
	for _, factoryID := range claims.WorkspaceIDs() {
		factory, err := models.FindFactory(database.DB(ctx), claims.OrgID, factoryID)
		if err != nil {
			continue
		}
		if !OrganizationAllowsPublicMCP(factory.OrganizationID) || !organizationAllowsFactories(factory.OrganizationID) {
			return ToolResult{}, ToolError("Not found")
		}
		rows = append(rows, workspaceRow{
			ID:   factory.ID.String(),
			Name: factory.Name,
			Slug: factory.RouteSegment(),
			URL:  workspaceURL(rt.BaseURL, factory.OrganizationID, factory.RouteSegment()),
		})
	}
	return TextResult(mustJSON(map[string]any{"workspaces": rows})), nil
}

func (rt *Runtime) listTasks(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	factory, err := rt.beginWorkspaceCall(ctx, claims, args, scopeRead)
	if err != nil {
		return ToolResult{}, err
	}
	req := &pb.ListWorkOrdersRequest{FactoryId: factory.ID.String()}
	if mine, _ := args["mine"].(bool); mine {
		userID := claims.UserID.String()
		req.UserId = &userID
	}
	if beforeID, _ := args["before_id"].(string); strings.TrimSpace(beforeID) != "" {
		req.BeforeId = strings.TrimSpace(beforeID)
	}
	if raw, ok := args["source_url"]; ok && raw != nil {
		sourceURL, ok := raw.(string)
		if !ok {
			return ToolResult{}, ToolError("source_url must be an absolute http URL")
		}
		if sourceURL = strings.TrimSpace(sourceURL); sourceURL != "" {
			req.SourceUrl = sourceURL
		}
	}
	states, err := parseTaskStates(args["states"])
	if err != nil {
		return ToolResult{}, err
	}
	req.States = states
	req.LabelNames, err = optionalStringListArg(args, "labels")
	if err != nil {
		return ToolResult{}, err
	}

	resp, err := factories.ListWorkOrders(toolContext(ctx, claims), claims.OrgID.String(), req)
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	links := newTaskLinks(rt.BaseURL, factory)
	type taskRow struct {
		Labels    []*pb.TaskLabel `json:"labels,omitzero"`
		ID        string          `json:"id"`
		Key       string          `json:"key"`
		Title     string          `json:"title"`
		State     string          `json:"state"`
		Assignees []assigneeRef   `json:"assignees"`
		SourceURL string          `json:"source_url"`
		URL       string          `json:"url"`
	}
	rows := make([]taskRow, 0, len(resp.GetOrders()))
	for _, order := range resp.GetOrders() {
		sourceURL := ""
		if origin := order.GetOrigin(); origin != nil {
			sourceURL = origin.GetUrl()
		}
		rows = append(rows, taskRow{
			Labels:    order.GetLabels(),
			ID:        order.GetId(),
			Key:       order.GetKey(),
			Title:     order.GetTitle(),
			State:     protoStateName(order.GetState()),
			Assignees: assigneeRefs(order.GetAssignees()),
			SourceURL: sourceURL,
			URL:       links.url(order.GetNumber()),
		})
	}
	payload := map[string]any{"tasks": rows, "has_next_page": resp.GetHasNextPage()}
	if resp.GetHasNextPage() && len(rows) > 0 {
		payload["next_before_id"] = rows[len(rows)-1].ID
	}
	return TextResult(mustJSON(payload)), nil
}

func (rt *Runtime) getTask(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	factory, err := rt.beginWorkspaceCall(ctx, claims, args, scopeRead)
	if err != nil {
		return ToolResult{}, err
	}
	task, err := stringArg(args, "task")
	if err != nil {
		return ToolResult{}, err
	}
	resp, err := factories.DescribeWorkOrder(toolContext(ctx, claims), claims.OrgID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: factory.ID.String(),
		OrderId:   task,
	})
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	links := newTaskLinks(rt.BaseURL, factory)
	order := resp.GetOrder()
	logging.AddRequestLogFields(ctx, log.Fields{
		"object":    "task",
		"object_id": order.GetId(),
	})
	payload := map[string]any{
		"id":          order.GetId(),
		"key":         order.GetKey(),
		"title":       order.GetTitle(),
		"description": order.GetDescription(),
		"state":       protoStateName(order.GetState()),
		"assignees":   assigneeRefs(order.GetAssignees()),
		"url":         links.url(order.GetNumber()),
	}
	if order.Labels != nil {
		payload["labels"] = order.Labels
	}
	return TextResult(mustJSON(payload)), nil
}

func (rt *Runtime) listTaskArtifacts(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	factory, err := rt.beginWorkspaceCall(ctx, claims, args, scopeRead)
	if err != nil {
		return ToolResult{}, err
	}
	task, err := stringArg(args, "task")
	if err != nil {
		return ToolResult{}, err
	}
	resp, err := factories.ListWorkOrderArtifacts(toolContext(ctx, claims), claims.OrgID.String(), &pb.ListWorkOrderArtifactsRequest{
		FactoryId: factory.ID.String(),
		OrderId:   task,
	}, false)
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	logging.AddRequestLogFields(ctx, log.Fields{
		"object":    "task",
		"object_id": task,
	})
	artifacts := make([]map[string]any, 0, len(resp.GetArtifacts()))
	for _, artifact := range resp.GetArtifacts() {
		row := map[string]any{
			"id":   artifact.GetId(),
			"type": strings.ToLower(strings.TrimPrefix(artifact.GetType().String(), "TYPE_")),
		}
		if data := artifact.GetData(); data != nil {
			fields := data.AsMap()
			if url, _ := fields["url"].(string); url != "" {
				row["url"] = url
			}
			if title, _ := fields["title"].(string); title != "" {
				row["title"] = title
			}
			if filename, _ := fields["filename"].(string); filename != "" {
				row["filename"] = filename
			}
		}
		artifacts = append(artifacts, row)
	}
	return TextResult(mustJSON(map[string]any{"artifacts": artifacts})), nil
}

func (rt *Runtime) getTaskAgent(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	factory, err := rt.beginWorkspaceCall(ctx, claims, args, scopeRead)
	if err != nil {
		return ToolResult{}, err
	}
	task, err := stringArg(args, "task")
	if err != nil {
		return ToolResult{}, err
	}
	orderID, err := resolveTaskID(ctx, claims, factory.ID, task)
	if err != nil {
		return ToolResult{}, err
	}
	resp, err := factories.ReadPlanningSessionByWorkOrder(toolContext(ctx, claims), claims.OrgID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId:   factory.ID.String(),
		WorkOrderId: orderID,
	})
	if err != nil {
		if isNotFound(err) {
			return ToolResult{}, ToolError("This task has no agent session.")
		}
		return ToolResult{}, actionError(err)
	}
	return TextResult(mustJSON(sessionSummary(resp.GetSession()))), nil
}

func (rt *Runtime) sendTaskMessage(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	factory, err := rt.beginWorkspaceCall(ctx, claims, args, scopeUpdate)
	if err != nil {
		return ToolResult{}, err
	}
	task, err := stringArg(args, "task")
	if err != nil {
		return ToolResult{}, err
	}
	message, err := stringArg(args, "message")
	if err != nil {
		return ToolResult{}, err
	}
	orderID, err := resolveTaskID(ctx, claims, factory.ID, task)
	if err != nil {
		return ToolResult{}, err
	}
	found, err := factories.FindPlanningSessionByWorkOrder(toolContext(ctx, claims), claims.OrgID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId:   factory.ID.String(),
		WorkOrderId: orderID,
	})
	if err != nil {
		if isNotFound(err) {
			return ToolResult{}, ToolError("This task has no agent session.")
		}
		return ToolResult{}, actionError(err)
	}
	resp, err := factories.SendPlanningSessionMessage(toolContext(ctx, claims), claims.OrgID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factory.ID.String(),
		SessionId: found.GetSession().GetId(),
		Text:      message,
	})
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	return TextResult(mustJSON(map[string]any{
		"status":     "stored",
		"session_id": resp.GetSession().GetId(),
		"state":      resp.GetSession().GetState(),
		"note":       "The message is stored. get_task_agent returns the agent reply when available.",
	})), nil
}

func (rt *Runtime) createTask(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	factory, err := rt.beginWorkspaceCall(ctx, claims, args, scopeCreate)
	if err != nil {
		return ToolResult{}, err
	}
	title, err := stringArg(args, "title")
	if err != nil {
		return ToolResult{}, err
	}
	labels, err := optionalStringListArg(args, "labels")
	if err != nil {
		return ToolResult{}, err
	}
	description, _ := args["description"].(string)
	resp, err := factories.CreateWorkOrder(toolContext(ctx, claims), claims.OrgID.String(), &pb.CreateWorkOrderRequest{
		Labels:      labels,
		FactoryId:   factory.ID.String(),
		Title:       title,
		Description: strings.TrimSpace(description),
	})
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	links := newTaskLinks(rt.BaseURL, factory)
	order := resp.GetOrder()
	logging.AddRequestLogFields(ctx, log.Fields{
		"object":    "task",
		"object_id": order.GetId(),
	})
	payload := map[string]any{
		"id":    order.GetId(),
		"key":   order.GetKey(),
		"title": order.GetTitle(),
		"state": protoStateName(order.GetState()),
		"url":   links.url(order.GetNumber()),
	}
	if order.Labels != nil {
		payload["labels"] = order.Labels
	}
	return TextResult(mustJSON(payload)), nil
}

func (rt *Runtime) handOffTask(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	if err := rt.authorize(ctx, claims, scopeCreate); err != nil {
		return ToolResult{}, err
	}
	if err := rt.authorize(ctx, claims, scopeUpdate); err != nil {
		return ToolResult{}, err
	}
	factory, err := rt.resolveGrantedWorkspace(ctx, claims, args)
	if err != nil {
		return ToolResult{}, err
	}
	title, err := stringArg(args, "title")
	if err != nil {
		return ToolResult{}, err
	}
	plan, err := stringArg(args, "plan")
	if err != nil {
		return ToolResult{}, err
	}
	column, err := stringArg(args, "column")
	if err != nil {
		return ToolResult{}, err
	}
	labels, err := optionalStringListArg(args, "labels")
	if err != nil {
		return ToolResult{}, err
	}
	description, _ := args["description"].(string)
	pullRequestURL, _ := args["pull_request_url"].(string)
	pullRequestURLs, err := optionalStringListArg(args, "pull_request_urls")
	if err != nil {
		return ToolResult{}, err
	}
	for i, url := range pullRequestURLs {
		pullRequestURLs[i] = strings.TrimSpace(url)
	}
	line, _ := args["line"].(string)

	clientName := ClientDisplayName(database.DB(ctx), claims.ClientID)
	result, err := factories.HandOffWorkOrder(toolContext(ctx, claims), rt.Intake, claims.OrgID.String(), factories.HandOffWorkOrderRequest{
		Labels:          labels,
		FactoryID:       factory.ID.String(),
		Title:           title,
		Description:     strings.TrimSpace(description),
		Plan:            plan,
		Column:          column,
		PullRequestURL:  strings.TrimSpace(pullRequestURL),
		PullRequestURLs: pullRequestURLs,
		LineName:        strings.TrimSpace(line),
		MCPClientID:     claims.ClientID,
		MCPClientName:   clientName,
	})
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	links := newTaskLinks(rt.BaseURL, factory)
	order := result.Order
	logging.AddRequestLogFields(ctx, log.Fields{
		"object":    "task",
		"object_id": order.GetId(),
	})
	payload := map[string]any{
		"id":     order.GetId(),
		"key":    order.GetKey(),
		"state":  protoStateName(order.GetState()),
		"column": result.Column,
		"url":    links.url(order.GetNumber()),
	}
	if pending := order.GetPendingHandoff(); pending != nil {
		payload["pending_handoff"] = map[string]any{
			"line_id":           pending.GetLineId(),
			"column":            pending.GetColumn(),
			"pull_request_url":  pending.GetPullRequestUrl(),
			"pull_request_urls": pending.GetPullRequestUrls(),
		}
	}
	if result.PullRequestURL != "" {
		payload["pull_request_url"] = result.PullRequestURL
	}
	if len(result.PullRequestURLs) > 0 {
		payload["pull_request_urls"] = result.PullRequestURLs
	}
	if order.Labels != nil {
		payload["labels"] = order.Labels
	}
	return TextResult(mustJSON(payload)), nil
}

func (rt *Runtime) archiveTask(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	factory, err := rt.beginWorkspaceCall(ctx, claims, args, "work_orders:update")
	if err != nil {
		return ToolResult{}, err
	}
	task, err := stringArg(args, "task")
	if err != nil {
		return ToolResult{}, err
	}
	resp, err := factories.CloseWorkOrder(toolContext(ctx, claims), claims.OrgID.String(), &pb.CloseWorkOrderRequest{
		FactoryId: factory.ID.String(),
		OrderId:   task,
		Result:    pb.WorkOrder_RESULT_ARCHIVED,
	})
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	order := resp.GetOrder()
	logging.AddRequestLogFields(ctx, log.Fields{
		"object":    "task",
		"object_id": order.GetId(),
	})
	if order.GetState() != pb.WorkOrder_STATE_CLOSED || order.GetResult() != pb.WorkOrder_RESULT_ARCHIVED {
		return ToolResult{}, ToolError("This task remains closed with its existing result. It was not archived.")
	}
	links := newTaskLinks(rt.BaseURL, factory)
	return TextResult(mustJSON(map[string]any{
		"id":       order.GetId(),
		"key":      order.GetKey(),
		"title":    order.GetTitle(),
		"state":    protoStateName(order.GetState()),
		"result":   "archived",
		"archived": true,
		"url":      links.url(order.GetNumber()),
	})), nil
}

func (rt *Runtime) assignTask(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	factory, err := rt.beginWorkspaceCall(ctx, claims, args, scopeUpdate)
	if err != nil {
		return ToolResult{}, err
	}
	task, err := stringArg(args, "task")
	if err != nil {
		return ToolResult{}, err
	}
	assignee, unassign, err := assignmentArgs(args)
	if err != nil {
		return ToolResult{}, err
	}
	orderID, err := resolveTaskID(ctx, claims, factory.ID, task)
	if err != nil {
		return ToolResult{}, err
	}

	assigneeIDs := []string{}
	if !unassign {
		if err := rt.authorizeMembersRead(ctx, claims); err != nil {
			return ToolResult{}, err
		}
		member, err := rt.findAssignee(ctx, claims, assignee)
		if err != nil {
			return ToolResult{}, err
		}
		assigneeIDs = []string{member.UserID.String()}
	}

	resp, err := factories.UpdateWorkOrderAssignees(toolContext(ctx, claims), claims.OrgID.String(), &pb.UpdateWorkOrderAssigneesRequest{
		FactoryId:   factory.ID.String(),
		OrderId:     orderID,
		AssigneeIds: assigneeIDs,
	})
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	links := newTaskLinks(rt.BaseURL, factory)
	order := resp.GetOrder()
	logging.AddRequestLogFields(ctx, log.Fields{
		"object":    "task",
		"object_id": order.GetId(),
	})
	return TextResult(mustJSON(map[string]any{
		"id":        order.GetId(),
		"key":       order.GetKey(),
		"assignees": assigneeRefs(order.GetAssignees()),
		"url":       links.url(order.GetNumber()),
	})), nil
}

func (rt *Runtime) listMembers(ctx context.Context, claims *AccessClaims, _ map[string]any) (ToolResult, error) {
	if err := rt.authorize(ctx, claims, scopeRead); err != nil {
		return ToolResult{}, err
	}
	if err := rt.authorizeMembersRead(ctx, claims); err != nil {
		return ToolResult{}, err
	}

	members, err := models.ListFactoryVelocityMembers(database.DB(ctx), claims.OrgID)
	if err != nil {
		return ToolResult{}, ToolError("The request failed.")
	}
	slices.SortFunc(members, func(left, right models.FactoryVelocityMember) int {
		if name := cmp.Compare(left.Name, right.Name); name != 0 {
			return name
		}
		return cmp.Compare(left.UserID.String(), right.UserID.String())
	})

	rows := make([]memberRow, 0, len(members))
	for _, member := range members {
		rows = append(rows, memberRow{
			ID:          member.UserID.String(),
			Name:        member.Name,
			Email:       member.Email,
			GitHubLogin: member.GitHubLogin,
		})
	}
	return TextResult(mustJSON(map[string]any{"members": rows})), nil
}

func (rt *Runtime) findAssignee(ctx context.Context, claims *AccessClaims, assignee string) (models.FactoryVelocityMember, error) {
	members, err := models.ListFactoryVelocityMembers(database.DB(ctx), claims.OrgID)
	if err != nil {
		return models.FactoryVelocityMember{}, ToolError("The request failed.")
	}
	return resolveAssigneeMember(members, assignee)
}

type assigneeRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type memberRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	GitHubLogin string `json:"github_login"`
}

func assigneeRefs(users []*pb.UserRef) []assigneeRef {
	refs := make([]assigneeRef, 0, len(users))
	for _, user := range users {
		if user == nil {
			continue
		}
		refs = append(refs, assigneeRef{ID: user.GetId(), Name: user.GetName()})
	}
	return refs
}

func assignmentArgs(args map[string]any) (string, bool, error) {
	assignee, err := optionalStringArg(args, "assignee")
	if err != nil {
		return "", false, err
	}
	unassign, err := optionalBoolArg(args, "unassign")
	if err != nil {
		return "", false, err
	}
	if assignee != "" && unassign {
		return "", false, ToolError("Do not set assignee and unassign.")
	}
	if assignee == "" && !unassign {
		return "", false, ToolError("Set assignee or set unassign to true.")
	}
	return assignee, unassign, nil
}

func optionalStringArg(args map[string]any, name string) (string, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", ToolError(name + " must be text.")
	}
	return strings.TrimSpace(value), nil
}

func optionalStringListArg(args map[string]any, name string) ([]string, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, ToolError(name + " must be a list of text values.")
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		value, ok := item.(string)
		if !ok {
			return nil, ToolError(name + " must be a list of text values.")
		}
		values = append(values, value)
	}
	return values, nil
}

func optionalBoolArg(args map[string]any, name string) (bool, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return false, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, ToolError(name + " must be true or false.")
	}
	return value, nil
}

func resolveAssigneeMember(members []models.FactoryVelocityMember, assignee string) (models.FactoryVelocityMember, error) {
	query := strings.TrimSpace(assignee)
	if id, err := uuid.Parse(query); err == nil {
		for _, member := range members {
			if member.UserID == id {
				return member, nil
			}
		}
	}

	emailMatches := membersMatching(members, query, func(member models.FactoryVelocityMember) string {
		return member.Email
	})
	if len(emailMatches) > 1 {
		return models.FactoryVelocityMember{}, ambiguousMemberError()
	}
	if len(emailMatches) == 1 {
		return emailMatches[0], nil
	}

	loginMatches := membersMatching(members, query, func(member models.FactoryVelocityMember) string {
		return member.GitHubLogin
	})
	if len(loginMatches) > 1 {
		return models.FactoryVelocityMember{}, ambiguousMemberError()
	}
	if len(loginMatches) == 1 {
		return loginMatches[0], nil
	}
	return models.FactoryVelocityMember{}, ToolError("The member was not found.")
}

func membersMatching(members []models.FactoryVelocityMember, query string, field func(models.FactoryVelocityMember) string) []models.FactoryVelocityMember {
	folded := strings.ToLower(query)
	matches := make([]models.FactoryVelocityMember, 0)
	for _, member := range members {
		value := strings.ToLower(strings.TrimSpace(field(member)))
		if value == "" || value != folded {
			continue
		}
		matches = append(matches, member)
	}
	return matches
}

func ambiguousMemberError() error {
	return ToolError("More than one member matches. Use a user id.")
}

func (rt *Runtime) authorizeMembersRead(ctx context.Context, claims *AccessClaims) error {
	allowed, err := rt.Auth.CheckOrganizationPermission(ctx, claims.UserID.String(), claims.OrgID.String(), "members", "read")
	if err != nil || !allowed {
		return ToolError("Not found")
	}
	return nil
}

func (rt *Runtime) authorize(ctx context.Context, claims *AccessClaims, scope string) error {
	if !claims.HasScope(scope) {
		return ToolError("Not found")
	}
	if !OrganizationAllowsPublicMCP(claims.OrgID) || !organizationAllowsFactories(claims.OrgID) {
		return ToolError("Not found")
	}
	allowed, err := checkScopePermission(ctx, rt.Auth, claims.UserID, claims.OrgID, scope)
	if err != nil || !allowed {
		return ToolError("Not found")
	}
	return nil
}

func checkScopePermission(ctx context.Context, auth authorization.PermissionChecker, userID, orgID uuid.UUID, scope string) (bool, error) {
	resource, action, ok := strings.Cut(scope, ":")
	if !ok {
		return false, nil
	}
	return auth.CheckOrganizationPermission(ctx, userID.String(), orgID.String(), resource, action)
}

func toolContext(ctx context.Context, claims *AccessClaims) context.Context {
	ctx = authentication.SetUserIdInMetadata(ctx, claims.UserID.String())
	ctx = productanalytics.WithSource(ctx, productanalytics.SourceMCP)
	return context.WithValue(ctx, authorization.OrganizationContextKey, claims.OrgID.String())
}

func resolveTaskID(ctx context.Context, claims *AccessClaims, factoryID uuid.UUID, task string) (string, error) {
	resp, err := factories.DescribeWorkOrder(toolContext(ctx, claims), claims.OrgID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: factoryID.String(),
		OrderId:   task,
	})
	if err != nil {
		return "", actionError(err)
	}
	logging.AddRequestLogFields(ctx, log.Fields{
		"object":    "task",
		"object_id": resp.GetOrder().GetId(),
	})
	return resp.GetOrder().GetId(), nil
}

func parseTaskStates(raw any) ([]pb.WorkOrder_State, error) {
	if raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, ToolError("states must be an array of draft, open, or closed")
	}
	out := make([]pb.WorkOrder_State, 0, len(items))
	for _, item := range items {
		name, _ := item.(string)
		state := factories.WorkOrderStateToProto(strings.ToLower(strings.TrimSpace(name)))
		if state == pb.WorkOrder_STATE_UNSPECIFIED {
			return nil, ToolError("states must be draft, open, or closed")
		}
		out = append(out, state)
	}
	return out, nil
}

func protoStateName(state pb.WorkOrder_State) string {
	name, ok := factories.WorkOrderStateFromProto(state)
	if !ok {
		return "unspecified"
	}
	return name
}

func sessionSummary(session *pb.PlanningSession) map[string]any {
	if session == nil {
		return map[string]any{}
	}
	messages := make([]map[string]any, 0, len(session.GetMessages()))
	for _, message := range session.GetMessages() {
		messages = append(messages, map[string]any{
			"role": message.GetRole(),
			"text": message.GetText(),
		})
	}
	summary := map[string]any{
		"session_id": session.GetId(),
		"state":      session.GetState(),
		"messages":   messages,
	}
	if survey := session.GetSurvey(); survey != nil && survey.GetId() != "" {
		questions := make([]map[string]any, 0, len(survey.GetQuestions()))
		for _, question := range survey.GetQuestions() {
			questions = append(questions, map[string]any{
				"prompt":  question.GetPrompt(),
				"options": question.GetOptions(),
			})
		}
		summary["survey"] = map[string]any{"id": survey.GetId(), "questions": questions}
	}
	return summary
}

type workspaceRow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	URL  string `json:"url"`
}

func (rt *Runtime) beginWorkspaceCall(ctx context.Context, claims *AccessClaims, args map[string]any, scope string) (*models.Factory, error) {
	if err := rt.authorize(ctx, claims, scope); err != nil {
		return nil, err
	}
	return rt.resolveGrantedWorkspace(ctx, claims, args)
}

func (rt *Runtime) resolveGrantedWorkspace(ctx context.Context, claims *AccessClaims, args map[string]any) (*models.Factory, error) {
	requested, err := optionalStringArg(args, "workspace")
	if err != nil {
		return nil, err
	}
	granted := claims.WorkspaceIDs()
	var factoryID uuid.UUID
	switch {
	case requested == "" && len(granted) == 1:
		factoryID = granted[0]
	case requested == "" && len(granted) > 1:
		return nil, ToolError("This connection can use more than one workspace. Pass workspace.")
	default:
		parsed, parseErr := uuid.Parse(requested)
		if parseErr != nil || !slices.Contains(granted, parsed) {
			return nil, ToolError("Not found")
		}
		factoryID = parsed
	}
	if !OrganizationAllowsPublicMCP(claims.OrgID) || !organizationAllowsFactories(claims.OrgID) {
		return nil, ToolError("Not found")
	}
	factory, err := models.FindFactory(database.DB(ctx), claims.OrgID, factoryID)
	if err != nil || factory.OrganizationID != claims.OrgID {
		return nil, ToolError("Not found")
	}
	if !OrganizationAllowsPublicMCP(factory.OrganizationID) || !organizationAllowsFactories(factory.OrganizationID) {
		return nil, ToolError("Not found")
	}
	logging.AddRequestLogFields(ctx, log.Fields{"workspace_id": factory.ID.String()})
	return factory, nil
}

func stringArg(args map[string]any, name string) (string, error) {
	value, _ := args[name].(string)
	value = strings.TrimSpace(value)
	if value == "" {
		return "", ToolError(name + " is required")
	}
	return value, nil
}

func actionError(err error) error {
	if err == nil {
		return nil
	}
	if grpcerrors.Code(err) == codes.NotFound {
		return ToolError("Not found")
	}
	if message := strings.TrimSpace(grpcerrors.StatusMessage(err)); message != "" {
		return ToolError(message)
	}
	return ToolError("The request failed.")
}

func isNotFound(err error) bool {
	return grpcerrors.Code(err) == codes.NotFound
}

func mustJSON(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(raw)
}
