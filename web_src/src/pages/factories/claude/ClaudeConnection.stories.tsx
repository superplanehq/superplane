import type { MeClaudeConnection } from "@/api-client";
import { Button } from "@/components/ui/button";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { useState } from "react";
import { fn, within } from "storybook/test";
import { ClaudeConnectionDialog } from "./ClaudeConnectionDialog";
import { ClaudeSignIn } from "./ClaudeSignIn";
import { useClaudeConnection } from "./useClaudeConnection";

const disconnected: MeClaudeConnection = { eligible: true, status: "disconnected" };
const starting: MeClaudeConnection = { eligible: true, status: "pending", activeTaskId: "claude-login" };
const enteringCode: MeClaudeConnection = {
  ...starting,
  authorizeUrl: "https://claude.ai/oauth/authorize?state=storybook",
};
const verifying: MeClaudeConnection = { ...enteringCode, codeSubmitted: true };
const connected: MeClaudeConnection = { eligible: true, status: "ready", accountLabel: "Claude Max" };

function signInScenario(initial: MeClaudeConnection, rejectCodeOnce = false) {
  const endpoint = "*/api/v1/me/claude-connection";
  let connection = initial;
  let nextStatusAt = 0;
  const update = (next: MeClaudeConnection, updateAfterMs = 0) => {
    connection = next;
    nextStatusAt = updateAfterMs ? Date.now() + updateAfterMs : 0;
    return HttpResponse.json({ connection });
  };
  return {
    msw: {
      handlers: [
        http.get(endpoint, () => {
          if (nextStatusAt && Date.now() >= nextStatusAt) {
            return update(connection.codeSubmitted ? connected : enteringCode);
          }
          return HttpResponse.json({ connection });
        }),
        http.post(endpoint, () => update(starting, 1500)),
        http.post(`${endpoint}:submit-code`, () => {
          if (rejectCodeOnce) {
            rejectCodeOnce = false;
            return HttpResponse.json({ message: "SuperPlane could not send the code. Try again." }, { status: 503 });
          }
          return update(verifying, 1500);
        }),
        http.post(`${endpoint}:cancel`, () => update(disconnected)),
      ],
    },
  };
}

function Preview({ inDialog, onConnected }: { inDialog: boolean; onConnected: () => void }) {
  const claude = useClaudeConnection("storybook");
  const [open, setOpen] = useState(true);
  if (!inDialog) return <ClaudeSignIn claude={claude} />;

  return (
    <>
      <Button onClick={() => setOpen(true)}>Connect Claude Code</Button>
      <ClaudeConnectionDialog claude={claude} open={open} onOpenChange={setOpen} onConnected={onConnected} />
    </>
  );
}

const meta = {
  title: "Pages/Factories/Settings/Account/Claude connection",
  component: Preview,
  args: { inDialog: false, onConnected: fn() },
  decorators: [
    function WithQueryClient(Story) {
      const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
      return (
        <QueryClientProvider client={client}>
          <div className="max-w-md">
            <Story />
          </div>
        </QueryClientProvider>
      );
    },
  ],
} satisfies Meta<typeof Preview>;

export default meta;
type Story = StoryObj<typeof meta>;

export const StartSignIn: Story = { parameters: signInScenario(disconnected) };
export const Starting: Story = { parameters: signInScenario(starting) };
export const EnterCode: Story = { parameters: signInScenario(enteringCode) };
export const Verifying: Story = { args: { inDialog: true }, parameters: signInScenario(verifying) };
export const Connected: Story = { args: { inDialog: true }, parameters: signInScenario(connected) };
export const FailedRequest: Story = {
  args: { inDialog: true },
  parameters: signInScenario(enteringCode, true),
  play: async ({ canvasElement, userEvent }) => {
    const signIn = within(canvasElement.ownerDocument.body);
    await userEvent.type(await signIn.findByRole("textbox", { name: "Code from Claude" }), "example-code");
    await userEvent.click(signIn.getByRole("button", { name: "Submit code" }));
    await signIn.findByRole("alert");
  },
};
