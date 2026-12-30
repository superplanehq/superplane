import { describe, expect, it } from "bun:test";

import { formatDurationHours } from "./factoryVelocityFlow";

describe("formatDurationHours", () => {
  it("formats sub-hour values in minutes", () => {
    expect(formatDurationHours(0.2)).toBe("12m");
    expect(formatDurationHours(1 / 60)).toBe("1m");
  });

  it("treats genuine zero and defensive inputs as 0h", () => {
    expect(formatDurationHours(0)).toBe("0h");
    expect(formatDurationHours(-5)).toBe("0h");
    expect(formatDurationHours(NaN)).toBe("0h");
  });

  it("guards the minute rollover so a value just under 1h renders as 1h, not 60m", () => {
    expect(formatDurationHours(0.999)).toBe("1h");
  });

  it("formats in-range hours as whole hours", () => {
    expect(formatDurationHours(1)).toBe("1h");
    expect(formatDurationHours(5)).toBe("5h");
  });

  it("formats multi-day durations in days", () => {
    expect(formatDurationHours(48)).toBe("2d");
    expect(formatDurationHours(60)).toBe("2.5d");
  });
});
