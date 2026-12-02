import { describe, expect, it } from "bun:test";
import { getBackgroundColorClass, getColorClass, resolveNodeIconColorClass } from "@/lib/colors";

describe("colors", () => {
  it("returns the mapped text color class", () => {
    expect(getColorClass("emerald")).toBe("text-emerald-600 dark:text-emerald-400");
  });

  it("maps black to a light icon color in dark mode", () => {
    expect(getColorClass("black")).toBe("text-gray-900 dark:text-gray-300");
  });

  it("maps zinc to gray text classes", () => {
    expect(getColorClass("zinc")).toBe("text-gray-500 dark:text-gray-400");
  });

  it("preserves white text in both themes", () => {
    expect(getColorClass("white")).toBe("text-white dark:text-white");
  });

  it("falls back to gray text classes when the color is omitted", () => {
    expect(getColorClass()).toBe("text-gray-500 dark:text-gray-400");
  });

  it.each(["constructor", "toString", "__proto__"])("falls back to gray text classes for prototype key %s", (color) => {
    expect(getColorClass(color)).toBe("text-gray-500 dark:text-gray-400");
  });

  it("falls back to gray text classes for unknown colors", () => {
    expect(getColorClass("unknown")).toBe("text-gray-500 dark:text-gray-400");
  });

  it("adds dark mode classes for legacy icon colors", () => {
    expect(resolveNodeIconColorClass("text-gray-800")).toBe("text-gray-800 dark:text-gray-400");
    expect(resolveNodeIconColorClass("text-green-700")).toBe("text-green-700 dark:text-green-400");
    expect(resolveNodeIconColorClass("text-green-500")).toBe("text-green-500 dark:text-green-300");
  });

  it("preserves icon colors that already include dark mode classes", () => {
    expect(resolveNodeIconColorClass(getColorClass("black"))).toBe(getColorClass("black"));
  });

  it("returns the mapped background color class", () => {
    expect(getBackgroundColorClass("violet")).toBe("bg-violet-100");
  });

  it("falls back to gray background classes for unknown colors", () => {
    expect(getBackgroundColorClass("unknown")).toBe("bg-gray-100");
  });
});
