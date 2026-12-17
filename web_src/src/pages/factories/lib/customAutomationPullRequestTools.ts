export function parseGitHubPullRequestTools(value: unknown): string[] | undefined {
  if (value === undefined) return undefined;
  const allowed = [
    "list_pull_request_review_candidates",
    "ensure_pull_request_reviewers",
    "add_pull_request_comment",
    "close_pull_request",
    "merge_pull_request",
    "publish_merge_confidence",
  ];
  if (
    !Array.isArray(value) ||
    value.some((tool) => typeof tool !== "string" || !allowed.includes(tool)) ||
    new Set(value).size !== value.length
  ) {
    throw new Error("github_pull_request_tools · Select each supported GitHub pull request tool at most once.");
  }
  return value;
}
