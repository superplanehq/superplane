import type { Meta, StoryObj } from "@storybook/react-vite";
import { delay, http, HttpResponse } from "msw";
import { userEvent, within } from "storybook/test";
import type { FactoriesWorkspaceTemplate } from "@/api-client/types.gen";
import { WorkspaceTemplates } from "./WorkspaceTemplates";

const endpoint = "/admin/api/installation/workspace-templates";
const withdrawEndpoint = `${endpoint}/:owner/:repository`;
const repository = "acme/workspace-templates";
const sha = "2e9dbba08f742d1f00c48941b168badb83ee9e6c";
const templates: FactoriesWorkspaceTemplate[] = [
  {
    repository,
    sha,
    handle: "@acme/service-maintenance",
    manifestPath: "templates/service-maintenance.yml",
    description: "Track service maintenance and check changes before release.",
  },
  {
    repository,
    sha,
    handle: "@acme/docs-review",
    manifestPath: "templates/docs-review.yml",
    description: "Review and publish documentation changes.",
  },
];

const emptyList = http.get(endpoint, () => HttpResponse.json({ templates: [] }));
const registeredList = http.get(endpoint, () => HttpResponse.json({ templates }));

const meta = {
  title: "Admin/Workspace templates",
  component: WorkspaceTemplates,
  parameters: {
    msw: {
      handlers: {
        list: emptyList,
        register: http.post<never, { repository: string; sha: string }>(endpoint, async ({ request }) => {
          const { repository, sha } = await request.json();
          return HttpResponse.json({ templates: templates.map((template) => ({ ...template, repository, sha })) });
        }),
        withdraw: http.delete(withdrawEndpoint, () => HttpResponse.json({})),
      },
    },
  },
} satisfies Meta<typeof WorkspaceTemplates>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Loading: Story = {
  parameters: {
    msw: {
      handlers: {
        list: http.get(endpoint, async () => {
          await delay("infinite");
          return HttpResponse.json({ templates: [] });
        }),
      },
    },
  },
};

export const Empty: Story = {};

export const RegisteredRepositories: Story = {
  parameters: { msw: { handlers: { list: registeredList } } },
};

export const LoadFailure: Story = {
  parameters: {
    msw: {
      handlers: { list: [http.get(endpoint, () => HttpResponse.json({}, { status: 503 }), { once: true }), emptyList] },
    },
  },
};

export const RegistrationFailure: Story = {
  parameters: {
    msw: {
      handlers: {
        register: http.post(endpoint, () =>
          HttpResponse.json(
            { message: "GitHub could not find this commit. Check the SHA and try again." },
            { status: 404 },
          ),
        ),
      },
    },
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.type(canvas.getByLabelText("GitHub repository"), repository);
    await userEvent.type(canvas.getByLabelText("Reviewed commit SHA"), sha);
    await userEvent.click(canvas.getByRole("button", { name: "Register repository" }));
    await canvas.findByRole("alert");
  },
};

export const WithdrawalFailure: Story = {
  parameters: {
    msw: {
      handlers: {
        list: registeredList,
        withdraw: http.delete(withdrawEndpoint, () => HttpResponse.json({}, { status: 503 })),
      },
    },
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(await canvas.findByRole("button", { name: "Withdraw repository" }));
    await canvas.findByRole("alert");
  },
};
