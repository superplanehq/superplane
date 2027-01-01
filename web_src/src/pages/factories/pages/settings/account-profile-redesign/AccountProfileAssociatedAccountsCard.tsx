import { useState } from "react";
import { Github } from "lucide-react";

import bitbucketIcon from "@/assets/icons/integrations/bitbucket.svg";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

import { FactorySettingsCard } from "../FactorySettingsCard";
import { SettingsActionRow } from "./accountProfileRedesignParts";

export function AccountProfileAssociatedAccountsCard({
  githubAccounts,
  bitbucketAccounts = [],
  onLinkGithub,
  onRemoveGithub,
  onLinkBitbucket,
  onRemoveBitbucket = () => undefined,
}: {
  githubAccounts: Array<{ providerId: string; username: string }>;
  bitbucketAccounts?: Array<{ providerId: string; username: string }>;
  // Omit a link handler when SuperPlane cannot start that provider's connect flow.
  onLinkGithub?: () => void;
  onRemoveGithub: (providerId: string) => void;
  onLinkBitbucket?: () => void;
  onRemoveBitbucket?: (providerId: string) => void;
}) {
  const [accountToRemove, setAccountToRemove] = useState<{ providerId: string; username: string } | null>(null);
  const [bitbucketToRemove, setBitbucketToRemove] = useState<{ providerId: string; username: string } | null>(null);

  const hasLinkedAccounts = githubAccounts.length > 0 || bitbucketAccounts.length > 0;
  if (!hasLinkedAccounts && !onLinkGithub && !onLinkBitbucket) return null;

  return (
    <>
      <FactorySettingsCard title="Associated accounts" data-testid="account-redesign-associated-accounts">
        <p className="text-[12px] text-muted-foreground">
          Link accounts from other services. Each account has its own use. This does not change how you log in.
        </p>
        <ul className="mt-4 space-y-4 empty:hidden">
          {githubAccounts.map((account, index) => (
            <li key={account.providerId}>
              <SettingsActionRow
                title={
                  <span className="inline-flex items-center gap-2">
                    <Github className="size-4" aria-hidden />
                    GitHub
                  </span>
                }
                description={`Linked as ${account.username}. SuperPlane uses this account to identify your pull requests.`}
                testId={
                  index === 0
                    ? "account-redesign-associated-github"
                    : `account-redesign-associated-github-${account.providerId}`
                }
                action={
                  <Button type="button" size="sm" variant="ghost" onClick={() => setAccountToRemove(account)}>
                    Remove
                  </Button>
                }
              />
            </li>
          ))}
          {githubAccounts.length === 0 && onLinkGithub ? (
            <li>
              <SettingsActionRow
                title={
                  <span className="inline-flex items-center gap-2">
                    <Github className="size-4" aria-hidden />
                    GitHub
                  </span>
                }
                description="SuperPlane uses your GitHub account to identify your pull requests."
                testId="account-redesign-associated-github"
                action={
                  <Button type="button" size="sm" variant="outline" onClick={onLinkGithub}>
                    Link GitHub
                  </Button>
                }
              />
            </li>
          ) : null}
        </ul>
        <BitbucketAssociatedAccounts
          accounts={bitbucketAccounts}
          onLink={onLinkBitbucket}
          onRemove={setBitbucketToRemove}
        />
      </FactorySettingsCard>
      <RemoveAssociatedGithubDialog
        username={accountToRemove?.username ?? ""}
        open={accountToRemove !== null}
        onOpenChange={(open) => {
          if (!open) setAccountToRemove(null);
        }}
        onConfirm={() => {
          if (accountToRemove) onRemoveGithub(accountToRemove.providerId);
          setAccountToRemove(null);
        }}
      />
      <RemoveAssociatedBitbucketDialog
        username={bitbucketToRemove?.username ?? ""}
        open={bitbucketToRemove !== null}
        onOpenChange={(open) => {
          if (!open) setBitbucketToRemove(null);
        }}
        onConfirm={() => {
          if (bitbucketToRemove) onRemoveBitbucket(bitbucketToRemove.providerId);
          setBitbucketToRemove(null);
        }}
      />
    </>
  );
}

function BitbucketAssociatedAccounts({
  accounts,
  onLink,
  onRemove,
}: {
  accounts: Array<{ providerId: string; username: string }>;
  onLink?: () => void;
  onRemove: (account: { providerId: string; username: string }) => void;
}) {
  if (accounts.length === 0 && !onLink) return null;

  return (
    <ul className="mt-4 space-y-4">
      {accounts.map((account, index) => (
        <li key={account.providerId}>
          <SettingsActionRow
            title={<BitbucketTitle />}
            description={`Linked as ${account.username}. SuperPlane uses this account to identify your pull requests.`}
            testId={
              index === 0
                ? "account-redesign-associated-bitbucket"
                : `account-redesign-associated-bitbucket-${account.providerId}`
            }
            action={
              <Button type="button" size="sm" variant="ghost" onClick={() => onRemove(account)}>
                Remove
              </Button>
            }
          />
        </li>
      ))}
      {accounts.length === 0 && onLink ? (
        <li>
          <SettingsActionRow
            title={<BitbucketTitle />}
            description="SuperPlane uses your Bitbucket account to identify your pull requests."
            testId="account-redesign-associated-bitbucket"
            action={
              <Button type="button" size="sm" variant="outline" onClick={onLink}>
                Link Bitbucket
              </Button>
            }
          />
        </li>
      ) : null}
    </ul>
  );
}

function BitbucketTitle() {
  return (
    <span className="inline-flex items-center gap-2">
      <img src={bitbucketIcon} alt="" className="size-4" />
      Bitbucket
    </span>
  );
}

function RemoveAssociatedBitbucketDialog({
  username,
  open,
  onOpenChange,
  onConfirm,
}: {
  username: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Remove {username}?</DialogTitle>
          <DialogDescription>
            SuperPlane will no longer credit you for pull requests from this Bitbucket account. Your login methods do
            not change.
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
            Keep account
          </Button>
          <Button type="button" variant="destructive" onClick={onConfirm}>
            Remove account
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function RemoveAssociatedGithubDialog({
  username,
  open,
  onOpenChange,
  onConfirm,
}: {
  username: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Remove {username}?</DialogTitle>
          <DialogDescription>
            SuperPlane will no longer credit you for pull requests from this GitHub account. Your login methods do not
            change.
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
            Keep account
          </Button>
          <Button type="button" variant="destructive" onClick={onConfirm}>
            Remove account
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
