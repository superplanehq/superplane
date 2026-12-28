import { describe, expect, it } from "bun:test";
import { getBackgroundColorClass, getColorClass, resolveNodeIconColorClass } from "@/lib/colors";

describe("colors", () => {
  it.each([
    ["slate", "text-slate-600 dark:text-slate-400"],
    ["gray", "text-gray-500 dark:text-gray-400"],
    ["zinc", "text-gray-500 dark:text-gray-400"],
    ["neutral", "text-neutral-600 dark:text-neutral-400"],
    ["stone", "text-stone-600 dark:text-stone-400"],
    ["red", "text-red-600 dark:text-red-400"],
    ["orange", "text-orange-600 dark:text-orange-400"],
    ["amber", "text-amber-600 dark:text-amber-400"],
    ["yellow", "text-yellow-600 dark:text-yellow-400"],
    ["lime", "text-lime-600 dark:text-lime-400"],
    ["green", "text-green-600 dark:text-green-400"],
    ["emerald", "text-emerald-600 dark:text-emerald-400"],
    ["teal", "text-teal-600 dark:text-teal-400"],
    ["cyan", "text-cyan-600 dark:text-cyan-400"],
    ["sky", "text-sky-600 dark:text-sky-400"],
    ["blue", "text-blue-600 dark:text-blue-400"],
    ["indigo", "text-indigo-600 dark:text-indigo-400"],
    ["violet", "text-violet-600 dark:text-violet-400"],
    ["purple", "text-purple-600 dark:text-purple-400"],
    ["fuchsia", "text-fuchsia-600 dark:text-fuchsia-400"],
    ["pink", "text-pink-600 dark:text-pink-400"],
    ["rose", "text-rose-600 dark:text-rose-400"],
    ["white", "text-white dark:text-white"],
    ["black", "text-gray-900 dark:text-gray-300"],
  ])("returns the mapped text color class for %s", (color, expected) => {
    expect(getColorClass(color)).toBe(expected);
  });

  it.each([undefined, "unknown", "toString", "constructor", "__proto__"])(
    "falls back to gray text classes for %s",
    (color) => {
      expect(getColorClass(color)).toBe("text-gray-500 dark:text-gray-400");
    },
  );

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
