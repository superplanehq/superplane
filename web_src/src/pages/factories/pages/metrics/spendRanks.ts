export type TaskGroup = "People" | "Sources" | "Labels";

type Group = { id: string; name: string; avatarUrl?: string };

function bySpend(a: { spend: number; name: string }, b: { spend: number; name: string }) {
  return b.spend - a.spend || a.name.localeCompare(b.name);
}

type SpendRow = Group & { spend: number };

export function modelShares(models: SpendRow[], modelSpend: number, earlier: Map<string, number>) {
  return models
    .map((row) => ({
      ...row,
      share: modelSpend ? (row.spend * 100) / modelSpend : 0,
      previous: earlier.get(row.id) ?? null,
    }))
    .sort(bySpend);
}

export type SpendRankings = {
  Models: ReturnType<typeof modelShares>;
} & Record<TaskGroup, (SpendRow & { taskCount: number; average: number | null })[]>;
