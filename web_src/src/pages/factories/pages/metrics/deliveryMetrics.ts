import { median, type MetricsPullRequest, type MetricsReport } from "./metricsReport";

export function deliveryMetrics(report: MetricsReport) {
  const inPeriod = (at?: string) => !!at && at >= report.start && at.slice(0, 10) <= report.end;
  const tasks = [...report.byId.values()];
  const reviewed = tasks.filter((task) => inPeriod(task.firstReview?.at));
  const accepted = reviewed.filter((task) => task.firstReview?.decision === "accepted").length;
  const reopened = tasks.filter((task) => inPeriod(task.previousCompletion?.reopenedAt)).length;
  const requests = report.pullRequests ?? [];
  const merged = requests.filter((pr) => inPeriod(pr.mergedAt));
  const reverted = merged.filter((pr) => inPeriod(pr.revertedAt)).length;

  function byOrigin(origin: MetricsPullRequest["origin"]) {
    const prs = requests.filter((pr) => pr.origin === origin);
    const reviewTimes = prs.flatMap((pr) => {
      if (!pr.firstHumanReviewAt || !inPeriod(pr.firstHumanReviewAt)) return [];
      const minutes = (Date.parse(pr.firstHumanReviewAt) - Date.parse(pr.openedAt)) / 60_000;
      return minutes >= 0 ? [Math.round(minutes)] : [];
    });
    return {
      opened: prs.filter((pr) => inPeriod(pr.openedAt)).length,
      reviewed: prs.filter((pr) => inPeriod(pr.reviewedByWorkspaceAt)).length,
      merged: merged.filter((pr) => pr.origin === origin).length,
      closed: prs.filter((pr) => inPeriod(pr.closedUnmergedAt)).length,
      medianReview: median(reviewTimes),
    };
  }

  return {
    reviewed: reviewed.length,
    accepted,
    changes: reviewed.length - accepted,
    reopened,
    merged: merged.length,
    reverted,
    workspace: byOrigin("workspace"),
    imported: byOrigin("imported"),
  };
}
