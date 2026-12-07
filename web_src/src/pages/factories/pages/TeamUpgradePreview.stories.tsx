import type { Meta, StoryObj } from "@storybook/react-vite";
import { GitPullRequest, KeyRound, UsersRound } from "lucide-react";
import { useId, useState, type ComponentProps } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { TeamUpgradeDialog } from "@/pages/organization/settings/TeamUpgradeDialog";
import { formatUsdCents } from "../lib/workOrderUsage";

const seatPriceCents = 2000;

const scenarios = {
  invite: {
    page: "Members",
    icon: UsersRound,
    item: "10 of 10 members",
    description: "Your organization uses all the member slots included in Pay-as-you-go.",
    action: "Invite member",
    title: "Invite another member with Team",
    benefit: "Choose enough seats for your 10 members and the person you want to invite.",
    seats: 11,
    form: {
      heading: "Invite member",
      fields: <PreviewInput label="Email address" type="email" defaultValue="morgan@example.com" />,
      submit: "Send invitation",
      confirmation: "Invitation sent in this preview.",
    },
  },
  provider: {
    page: "Model providers",
    icon: KeyRound,
    item: "OpenAI",
    description: "Connect an organization API key to run agents with OpenAI.",
    action: "Connect API key",
    title: "Connect your OpenAI key with Team",
    benefit: "Use your organization's API key for model usage. Your organization has 3 members.",
    seats: 3,
    form: {
      heading: "Connect OpenAI",
      fields: <PreviewInput label="Test API key" type="password" defaultValue="storybook-example" />,
      submit: "Connect provider",
      confirmation: "OpenAI connected in this preview.",
    },
  },
  queue: {
    page: "Task queue",
    icon: GitPullRequest,
    item: "Verify payment changes",
    description: "Queued for planning. All 5 task slots are in use. Planning starts when a slot opens.",
    action: "Increase task capacity",
    title: "Run more tasks at once with Team",
    benefit: "Team removes this plan's five-task limit. Your organization has 3 members.",
    seats: 3,
  },
};

type Scenario = keyof typeof scenarios;

function TeamUpgradePreview({ scenario }: { scenario: Scenario }) {
  const context = scenarios[scenario];
  const [stage, setStage] = useState<"action" | "offer" | "checkout" | "upgraded" | "completed">("action");
  const [seats, setSeats] = useState(context.seats);
  const total = formatUsdCents(seats * seatPriceCents);
  const onTeam = stage === "upgraded" || stage === "completed";
  const Icon = context.icon;

  return (
    <main className="min-h-screen bg-background px-6 py-12 text-foreground sm:px-12">
      <div className="mx-auto max-w-2xl">
        <header className="mb-5 flex items-baseline justify-between gap-4">
          <h1 className="text-2xl font-semibold tracking-tight">{context.page}</h1>
          <span className="text-sm text-muted-foreground">{onTeam ? "Team" : "Pay-as-you-go"}</span>
        </header>
        <section className="rounded-lg border bg-card p-5 text-card-foreground">
          {onTeam ? (
            <ResumedAction
              scenario={scenario}
              complete={stage === "completed"}
              onComplete={() => setStage("completed")}
            />
          ) : (
            <div className="flex flex-wrap items-start gap-4">
              <Icon className="mt-0.5 size-5 text-muted-foreground" aria-hidden />
              <div className="min-w-48 flex-1">
                <h2 className="text-sm font-semibold">{context.item}</h2>
                <p className="mt-1 text-sm text-muted-foreground">{context.description}</p>
              </div>
              <Button onClick={() => setStage("offer")}>{context.action}</Button>
            </div>
          )}
        </section>
      </div>
      {stage === "offer" && (
        <TeamUpgradeDialog
          title={context.title}
          description={context.benefit}
          plan={{ name: "Team", priceCents: String(seatPriceCents) }}
          occupied={scenario === "invite" ? context.seats - 1 : context.seats}
          pending={0}
          minimumSeats={context.seats}
          onClose={() => setStage("action")}
          onCheckout={(count) => {
            setSeats(count);
            setStage("checkout");
          }}
        />
      )}
      <Dialog
        open={stage === "checkout"}
        onOpenChange={(open) => {
          if (!open) setStage("action");
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>Confirm Team subscription</DialogTitle>
            <DialogDescription>This preview simulates payment confirmation. No charge will be made.</DialogDescription>
          </DialogHeader>
          <div className="space-y-4">
            <div className="flex items-center justify-between text-sm">
              <span>Team</span>
              <span className="font-medium">$20/seat</span>
            </div>
            <div className="flex items-center justify-between gap-4">
              <span className="text-sm">Seats</span>
              <span className="text-sm tabular-nums">{seats}</span>
            </div>
            <div className="flex items-center justify-between border-t pt-4">
              <span className="text-sm font-medium">Monthly subtotal</span>
              <strong className="text-xl tabular-nums">{total}</strong>
            </div>
            <p className="text-xs text-muted-foreground">Usage and taxes are additional.</p>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setStage("action")}>
              Cancel
            </Button>
            <Button onClick={() => setStage("upgraded")}>Confirm simulated upgrade</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </main>
  );
}

function ResumedAction({
  scenario,
  complete,
  onComplete,
}: {
  scenario: Scenario;
  complete: boolean;
  onComplete: () => void;
}) {
  if (scenario === "queue")
    return (
      <div role="status">
        <h2 className="text-sm font-semibold">{scenarios.queue.item}</h2>
        <p className="mt-1 text-sm text-muted-foreground">
          Queued for planning. Your task can start when a runner is available.
        </p>
      </div>
    );
  const form = scenarios[scenario].form;
  if (complete)
    return (
      <p role="status" className="text-sm">
        {form.confirmation}
      </p>
    );
  return (
    <form
      className="space-y-4"
      onSubmit={(event) => {
        event.preventDefault();
        onComplete();
      }}
    >
      <h2 className="font-semibold">{form.heading}</h2>
      {form.fields}
      <Button type="submit">{form.submit}</Button>
    </form>
  );
}

function PreviewInput({ label, ...props }: ComponentProps<typeof Input> & { label: string }) {
  const id = useId();
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{label}</Label>
      <Input id={id} required {...props} />
    </div>
  );
}

const meta = {
  title: "Factories/Pages/Team upgrade preview",
  parameters: { layout: "fullscreen" },
} satisfies Meta;
export default meta;
type Story = StoryObj<typeof meta>;

export const InviteEleventhMember: Story = { render: () => <TeamUpgradePreview scenario="invite" /> };
export const ConnectProviderKey: Story = { render: () => <TeamUpgradePreview scenario="provider" /> };
export const QueuedTask: Story = { render: () => <TeamUpgradePreview scenario="queue" /> };
