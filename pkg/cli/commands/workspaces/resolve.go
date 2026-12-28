package workspaces

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func ResolveWorkspaceID(ctx core.CommandContext, workspaceFlag string) (string, error) {
	if ctx.Workspace != "" {
		return ctx.Workspace, nil
	}
	trimmed := strings.TrimSpace(workspaceFlag)
	if trimmed == "" {
		if ctx.Config == nil {
			return "", errWorkspaceRequired()
		}
		trimmed = strings.TrimSpace(ctx.Config.GetActiveWorkspace())
	}
	if trimmed == "" {
		return "", errWorkspaceRequired()
	}
	return trimmed, nil
}

func LocalRepository(ctx context.Context) (string, string) {
	output, err := exec.CommandContext(ctx, "git", "remote", "get-url", "origin").Output()
	if err != nil {
		return "", ""
	}
	return workspaceRepositoryReference(string(output), "github.com")
}

// ScopedWorkspaceRef uses the active workspace only when --workspace was omitted.
func ScopedWorkspaceRef(ctx core.CommandContext, workspace string) (string, error) {
	if ctx.Cmd.Flags().Changed("workspace") && strings.TrimSpace(workspace) == "" {
		return "", errWorkspaceRequired()
	}
	return ResolveWorkspaceID(ctx, workspace)
}

func DescribeWorkspace(ctx core.CommandContext, ref string) (openapi_client.FactoriesFactory, error) {
	response, _, err := ctx.API.FactoryAPI.FactoriesDescribeFactory(ctx.Context, ref).Execute()
	if err != nil {
		return openapi_client.FactoriesFactory{}, err
	}
	factory := response.GetFactory()
	if factory.GetId() == "" {
		return factory, fmt.Errorf("workspace %q is missing an id", ref)
	}
	return factory, nil
}

func errWorkspaceRequired() error {
	return fmt.Errorf("workspace is required; pass --workspace or set one with \"superplane workspace active\"")
}

func FindWorkspaceID(ctx core.CommandContext, nameOrID string) (string, error) {
	trimmed := strings.TrimSpace(nameOrID)
	if trimmed == "" {
		return "", fmt.Errorf("workspace key or id is required")
	}
	if _, err := uuid.Parse(trimmed); err == nil {
		return trimmed, nil
	}

	factory, err := DescribeWorkspace(ctx, trimmed)
	if err != nil {
		return "", err
	}
	return factory.GetId(), nil
}
