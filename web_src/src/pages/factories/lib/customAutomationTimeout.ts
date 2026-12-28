export function automationTimeoutSeconds(value: string | undefined, path: string): number | undefined {
  if (value === undefined) return undefined;
  const units: Record<string, number> = {
    ns: 1,
    us: 1000,
    µs: 1000,
    μs: 1000,
    ms: 1000000,
    s: 1000000000,
    m: 60000000000,
    h: 3600000000000,
  };
  let remaining = value.replace(/^[+]/, "");
  if (remaining === "0") return 0;
  if (!remaining) problem(path, "Enter a duration such as 2h or 30s.");
  let nanoseconds = 0;
  while (remaining) {
    const part = remaining.match(/^((?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+))(ns|us|µs|μs|ms|s|m|h)/);
    if (!part) problem(path, "Use a duration from 0s through 24h in whole seconds, such as 2h or 30s.");
    nanoseconds += Math.trunc(Number(part[1]) * units[part[2]]!);
    remaining = remaining.slice(part[0].length);
  }
  const seconds = nanoseconds / 1000000000;
  if (!Number.isSafeInteger(nanoseconds) || !Number.isInteger(seconds) || seconds < 0 || seconds > 86400) {
    problem(path, "Use a duration from 0s through 24h in whole seconds, such as 2h or 30s.");
  }
  return seconds;
}

export function automationTimeout(seconds: number): string {
  if (seconds !== 0 && seconds % 3600 === 0) return `${seconds / 3600}h`;
  if (seconds !== 0 && seconds % 60 === 0) return `${seconds / 60}m`;
  return `${seconds}s`;
}

function problem(path: string, reason: string): never {
  throw new Error(`${path} · ${reason}`);
}
