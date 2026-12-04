import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse } from "msw";

import { ComponentStoryShell } from "./__fixtures__/ComponentStoryShell";
import { WorkOrderArtifactInline } from "./WorkOrderArtifactInline";

const reportPath = "/storybook/artifacts/run-report.svg";
const tallPath = "/storybook/artifacts/mobile-report.svg";
const recoveryPath = "/storybook/artifacts/retry-report.svg";

function reportImage(width: number, height: number) {
  return new HttpResponse(
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}">
      <rect width="100%" height="100%" fill="#f1f5f9"/>
      <rect x="5%" y="5%" width="90%" height="12%" rx="12" fill="#1e293b"/>
      <text x="10%" y="12%" fill="white" font-size="32" font-family="sans-serif">Run report</text>
      <rect x="5%" y="22%" width="90%" height="73%" rx="12" fill="white"/>
      <rect x="15%" y="60%" width="16%" height="25%" fill="#0284c7"/>
      <rect x="42%" y="46%" width="16%" height="39%" fill="#0284c7"/>
      <rect x="69%" y="32%" width="16%" height="53%" fill="#0284c7"/>
    </svg>`,
    { headers: { "Content-Type": "image/svg+xml", "Cache-Control": "no-store" } },
  );
}

function imageArtifact(title: string, path: string) {
  return { type: "TYPE_FILE", data: { title, contentType: "image/svg+xml", url: `${window.location.origin}${path}` } };
}

const meta = {
  title: "Factories/Components/WorkOrderImageArtifactDialog",
  component: WorkOrderArtifactInline,
  parameters: { layout: "padded" },
  decorators: [
    (Story) => (
      <ComponentStoryShell className="min-h-96 bg-white p-4 dark:bg-gray-900">
        <Story />
      </ComponentStoryShell>
    ),
  ],
} satisfies Meta<typeof WorkOrderArtifactInline>;

export default meta;

type Story = StoryObj<typeof meta>;

export const NormalImage: Story = {
  args: { artifact: imageArtifact("Run report", reportPath) },
  parameters: { msw: { handlers: [http.get(reportPath, () => reportImage(1440, 900))] } },
};

export const TallImage: Story = {
  args: { artifact: imageArtifact("Mobile run report", tallPath) },
  parameters: { msw: { handlers: [http.get(tallPath, () => reportImage(640, 1920))] } },
};

export const LoadErrorWithRetry: Story = {
  args: { artifact: imageArtifact("Run report with load error", recoveryPath) },
  parameters: {
    msw: {
      handlers: [
        http.get(recoveryPath, () => HttpResponse.error(), { once: true }),
        http.get(recoveryPath, () => reportImage(1440, 900)),
      ],
    },
  },
};
