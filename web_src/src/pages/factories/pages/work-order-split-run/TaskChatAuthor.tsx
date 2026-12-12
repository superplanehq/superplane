import { createContext, useContext, type ReactNode } from "react";

import type { FactoriesTaskChatMessage } from "@/api-client";
import SuperplaneLogo from "@/assets/superplane.svg";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import type { OrgUserDisplayLookup } from "@/lib/orgUserDisplay";
import { getNameInitials } from "@/lib/nameInitials";

import { taskChatQuestionCard } from "./taskChatModel";

const AuthorLookupContext = createContext<OrgUserDisplayLookup | null>(null);

export function TaskChatAuthorProvider({
  resolveUser,
  children,
}: {
  resolveUser?: OrgUserDisplayLookup;
  children: ReactNode;
}) {
  return <AuthorLookupContext.Provider value={resolveUser ?? null}>{children}</AuthorLookupContext.Provider>;
}

type Author = { name: string; initials: string; avatarUrl?: string; system: boolean };

/** People write user and answer messages. SuperPlane writes the rest. */
function messageAuthor(message: FactoriesTaskChatMessage, resolveUser: OrgUserDisplayLookup | null): Author {
  const byPerson = (message.kind === "user" || message.kind === "answer") && message.authorUserId;
  if (byPerson) {
    const user = resolveUser?.(message.authorUserId);
    const name = user?.name || "A team member";
    return { name, initials: user?.initials || getNameInitials(name), avatarUrl: user?.avatarUrl, system: false };
  }
  const automation = taskChatQuestionCard(message)?.automationName;
  return { name: automation ? `SuperPlane · ${automation}` : "SuperPlane", initials: "SP", system: true };
}

/** The author's avatar. Hover or focus it to see the name. */
export function TaskChatAuthorAvatar({ message }: { message: FactoriesTaskChatMessage }) {
  const author = messageAuthor(message, useContext(AuthorLookupContext));
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span
          tabIndex={0}
          role="img"
          aria-label={author.name}
          data-testid="task-chat-author"
          className="mt-5 flex size-7 shrink-0 items-center justify-center overflow-hidden rounded-full border bg-background text-[11px] font-medium text-muted-foreground"
        >
          {author.system ? (
            <img src={SuperplaneLogo} alt="" className="size-4" />
          ) : author.avatarUrl ? (
            <img src={author.avatarUrl} alt="" className="size-full object-cover" />
          ) : (
            author.initials
          )}
        </span>
      </TooltipTrigger>
      <TooltipContent side="top" sideOffset={4}>
        {author.name}
      </TooltipContent>
    </Tooltip>
  );
}
