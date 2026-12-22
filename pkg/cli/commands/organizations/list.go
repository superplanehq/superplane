package organizations

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"text/tabwriter"

	"github.com/superplanehq/superplane/pkg/cli/core"
)

type ListItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Slug    string `json:"slug"`
	Current bool   `json:"current"`
}

type listCommand struct {
	list func(context.Context) ([]ListItem, error)
}

func (c *listCommand) Execute(ctx core.CommandContext) error {
	items, err := c.list(ctx.Context)
	if err != nil {
		return err
	}
	slices.SortFunc(items, func(a, b ListItem) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Slug, b.Slug), cmp.Compare(a.ID, b.ID))
	})
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(items)
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		return renderOrganizationList(out, items)
	})
}

func renderOrganizationList(out io.Writer, items []ListItem) error {
	if len(items) == 0 {
		_, err := fmt.Fprintln(out, "No organizations. Run superplane workspace init to create one.")
		return err
	}
	writer := tabwriter.NewWriter(out, 0, 8, 2, ' ', 0)
	_, _ = fmt.Fprintln(writer, "NAME\tSLUG\tID")
	for _, item := range items {
		name := item.Name
		if item.Current {
			name += " *"
		}
		_, _ = fmt.Fprintf(writer, "%s\t%s\t%s\n", name, item.Slug, item.ID)
	}
	return writer.Flush()
}
