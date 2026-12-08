import { describe, expect, it } from "bun:test";

import { pullRequestReviewNote, pullRequestReviewTone, supportsPullRequestStatus } from "./splitRunPullRequestReview";

describe("pullRequestReviewNote", () => {
  it("recognizes a note whose call to action opens a GitHub pull request", () => {
    expect(
      pullRequestReviewNote({
        headline: "Waiting for user review",
        cta: { label: "Review PR #6812", href: "https://github.com/acme/payments/pull/6812" },
      }),
    ).toEqual({ href: "https://github.com/acme/payments/pull/6812", number: 6812 });
  });

  it("recognizes a note whose call to action opens a Bitbucket pull request", () => {
    expect(
      pullRequestReviewNote({
        headline: "Waiting for user review",
        cta: { label: "Review PR #7", href: "https://bitbucket.org/acme/payments/pull-requests/7" },
      }),
    ).toEqual({ href: "https://bitbucket.org/acme/payments/pull-requests/7", number: 7 });
  });

  it("accepts a Bitbucket pull request link with a trailing path", () => {
    expect(
      pullRequestReviewNote({
        headline: "Review",
        cta: { label: "Review", href: "https://bitbucket.org/acme/payments/pull-requests/7/diff" },
      }),
    ).toEqual({ href: "https://bitbucket.org/acme/payments/pull-requests/7/diff", number: 7 });
  });

  it("accepts a pull request link with a trailing path or query", () => {
    expect(
      pullRequestReviewNote({
        headline: "Review",
        cta: { label: "Review", href: "https://github.com/acme/payments/pull/12/files?diff=split" },
      }),
    ).toEqual({ href: "https://github.com/acme/payments/pull/12/files?diff=split", number: 12 });
  });

  it("ignores notes without a link", () => {
    expect(
      pullRequestReviewNote({ headline: "Implement did not pass", cta: { label: "View run details" } }),
    ).toBeUndefined();
    expect(pullRequestReviewNote({ headline: "No pull request" })).toBeUndefined();
  });

  it("ignores links that are not pull requests", () => {
    expect(
      pullRequestReviewNote({
        headline: "Review",
        cta: { label: "Open issue", href: "https://github.com/acme/payments/issues/6812" },
      }),
    ).toBeUndefined();
    expect(
      pullRequestReviewNote({
        headline: "View run details",
        cta: { label: "View run details", href: "/org/workspaces/key/apps/app-1/runs/run-1" },
      }),
    ).toBeUndefined();
  });
});

describe("supportsPullRequestStatus", () => {
  it("supports GitHub and Bitbucket pull requests", () => {
    expect(supportsPullRequestStatus({ provider: "PROVIDER_GITHUB" })).toBe(true);
    expect(supportsPullRequestStatus({ provider: "PROVIDER_BITBUCKET" })).toBe(true);
    expect(supportsPullRequestStatus(undefined)).toBe(true);
  });

  it("rejects other providers", () => {
    expect(supportsPullRequestStatus({ provider: "PROVIDER_UNSPECIFIED" })).toBe(false);
  });
});

describe("pullRequestReviewTone", () => {
  it("treats ready or unknown mergeability as ready", () => {
    expect(pullRequestReviewTone(undefined)).toBe("ready");
    expect(pullRequestReviewTone({})).toBe("ready");
    expect(pullRequestReviewTone({ canMerge: true })).toBe("ready");
  });

  it("treats failed checks and merge conflicts as failed", () => {
    expect(pullRequestReviewTone({ canMerge: false, blockedReason: "BLOCKED_REASON_CHECK_FAILED" })).toBe("failed");
    expect(pullRequestReviewTone({ canMerge: false, blockedReason: "BLOCKED_REASON_CONFLICTING" })).toBe("failed");
  });

  it("treats pending checks and other blockers as waiting", () => {
    expect(pullRequestReviewTone({ canMerge: false, blockedReason: "BLOCKED_REASON_CHECKS_UNFINISHED" })).toBe(
      "waiting",
    );
    expect(pullRequestReviewTone({ canMerge: false, blockedReason: "BLOCKED_REASON_UNAVAILABLE" })).toBe("waiting");
    expect(pullRequestReviewTone({ canMerge: false, blockedReason: "BLOCKED_REASON_DRAFT" })).toBe("waiting");
    expect(pullRequestReviewTone({ canMerge: false, blockedReason: "BLOCKED_REASON_ACTIVE_RUN" })).toBe("waiting");
    expect(pullRequestReviewTone({ canMerge: false, blockedReason: "BLOCKED_REASON_MISSING_INTEGRATION" })).toBe(
      "waiting",
    );
    expect(pullRequestReviewTone({ canMerge: false, blockedReason: "BLOCKED_REASON_UNSPECIFIED" })).toBe("waiting");
  });
});
