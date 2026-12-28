package tasks

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type taskCreateCommand struct {
	labels      []string
	workspace   *string
	title       *string
	description *string
	file        *string
	assignees   *[]string
}

func (c *taskCreateCommand) Execute(ctx core.CommandContext) error {
	title := strings.TrimSpace(stringValue(c.title))
	if title == "" {
		return fmt.Errorf("--title is required")
	}

	description, err := c.resolveDescription(ctx)
	if err != nil {
		return err
	}

	workspaceID, err := resolveWorkspace(ctx, c.workspace)
	if err != nil {
		return err
	}

	assigneeIDs, err := c.resolveAssignees(ctx)
	if err != nil {
		return err
	}

	body := openapi_client.NewFactoriesCreateWorkOrderBody()
	if len(c.labels) > 0 {
		body.SetLabels(c.labels)
	}
	body.SetTitle(title)
	if description != "" {
		body.SetDescription(description)
	}
	if len(assigneeIDs) > 0 {
		body.SetAssigneeIds(assigneeIDs)
	}

	response, _, err := ctx.API.FactoryAPI.
		FactoriesCreateWorkOrder(ctx.Context, workspaceID).
		Body(*body).
		Execute()
	if err != nil {
		return err
	}

	task := response.GetOrder()
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(task)
	}

	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		_, err := fmt.Fprintf(
			stdout,
			"Task created: %s (state: %s)\nTitle: %s\nAssignees: %s\n",
			taskDisplayID(&task),
			formatTaskState(task.GetState()),
			task.GetTitle(),
			formatAssigneeList(task.GetAssignees()),
		)
		return err
	})
}

func (c *taskCreateCommand) resolveDescription(ctx core.CommandContext) (string, error) {
	inline := stringValue(c.description)
	filePath := stringValue(c.file)

	if inline != "" && filePath != "" {
		return "", fmt.Errorf("specify only one of --description or --file")
	}
	if inline != "" {
		return inline, nil
	}
	if filePath == "" {
		return "", nil
	}

	var (
		raw []byte
		err error
	)
	if filePath == "-" {
		raw, err = io.ReadAll(ctx.Cmd.InOrStdin())
	} else {
		raw, err = os.ReadFile(filePath) // #nosec G304 -- CLI user-provided path
	}
	if err != nil {
		return "", fmt.Errorf("read description file: %w", err)
	}
	return string(raw), nil
}

func (c *taskCreateCommand) resolveAssignees(ctx core.CommandContext) ([]string, error) {
	var raw []string
	if c.assignees != nil {
		raw = *c.assignees
	}

	trimmed := make([]string, 0, len(raw))
	for _, value := range raw {
		if v := strings.TrimSpace(value); v != "" {
			trimmed = append(trimmed, v)
		}
	}

	if len(trimmed) == 0 {
		id, err := currentTaskUserID(ctx)
		if err != nil {
			return nil, err
		}
		return []string{id}, nil
	}

	return resolveAssigneeIDs(ctx, trimmed)
}

func currentTaskUserID(ctx core.CommandContext) (string, error) {
	response, _, err := ctx.API.MeAPI.MeMe(ctx.Context).Execute()
	if err != nil {
		return "", err
	}
	user := response.GetUser()
	if id := user.GetId(); id != "" {
		return id, nil
	}
	return "", fmt.Errorf("could not determine current user id")
}
