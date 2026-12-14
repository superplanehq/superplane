import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { MemoryRouter } from "react-router";
import { Link } from "@/components/Link/link";
import { WorkspaceStatusBadge, workspaceStatusLinkClassName } from "./WorkspaceStatusBadge";

const meta = {
  title: "Factories/Components/WorkspaceStatusBadge",
  component: WorkspaceStatusBadge,
  parameters: { layout: "padded" },
  decorators: [
    (Story) => (
      <MemoryRouter>
        <Story />
      </MemoryRouter>
    ),
  ],
  args: {
    icon: "github",
    label: "GitHub sync",
    children: (
      <>
        <p className="text-muted-foreground">Edit automation YAML files in the source repository.</p>
        <Link href="/acme/workspaces/platform/agent#github-sync" className={workspaceStatusLinkClassName}>
          Open sync settings
        </Link>
      </>
    ),
  },
} satisfies Meta<typeof WorkspaceStatusBadge>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Closed: Story = {};

export const HoverOpen: Story = {
  play: async ({ args, canvasElement }) => {
    await userEvent.hover(within(canvasElement).getByRole("button", { name: args.label }));
  },
};

export const ClickOpen: Story = {
  args: { icon: "bitbucket", label: "Bitbucket sync" },
  play: async ({ args, canvasElement }) => {
    await userEvent.click(within(canvasElement).getByRole("button", { name: args.label }));
  },
};
