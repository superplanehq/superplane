import { describe, expect, it } from "bun:test";
import { getBackgroundColorClass, getColorClass, resolveNodeIconColorClass } from "@/lib/colors";

describe("colors", () => {
  it("returns the mapped text color class", () => {
    expect(getColorClass("emerald")).toBe("text-emerald-600 dark:text-emerald-400");
  });

  it("maps black to a light icon color in dark mode", () => {
    expect(getColorClass("black")).toBe("text-gray-900 dark:text-gray-300");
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

  it.each([
    ["slate", "bg-slate-100"],
    ["gray", "bg-gray-100"],
    ["zinc", "bg-gray-100"],
    ["neutral", "bg-neutral-100"],
    ["stone", "bg-stone-100"],
    ["red", "bg-red-100"],
    ["orange", "bg-orange-100"],
    ["amber", "bg-amber-100"],
    ["yellow", "bg-yellow-100"],
    ["lime", "bg-lime-100"],
    ["green", "bg-green-100"],
    ["emerald", "bg-emerald-100"],
    ["teal", "bg-teal-100"],
    ["cyan", "bg-cyan-100"],
    ["sky", "bg-sky-100"],
    ["blue", "bg-blue-100"],
    ["indigo", "bg-indigo-100"],
    ["violet", "bg-violet-100"],
    ["purple", "bg-purple-100"],
    ["fuchsia", "bg-fuchsia-100"],
    ["pink", "bg-pink-100"],
    ["rose", "bg-rose-100"],
    ["white", "bg-white"],
    ["black", "bg-black"],
  ])("returns the mapped background color class for %s", (color, expected) => {
    expect(getBackgroundColorClass(color)).toBe(expected);
  });

  it.each([undefined, "", "unknown", "constructor", "toString", "hasOwnProperty", "__proto__"])(
    "falls back to gray background classes for %s",
    (color) => {
      expect(getBackgroundColorClass(color)).toBe("bg-gray-100");
    },
  );

  it("falls back to gray background classes when no color is supplied", () => {
    expect(getBackgroundColorClass()).toBe("bg-gray-100");
  });
});
