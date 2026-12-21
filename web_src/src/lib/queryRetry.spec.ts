import { describe, expect, it } from "bun:test";

import { queryRetry } from "./queryRetry";

describe("queryRetry", () => {
  it("never retries a 404", () => {
    const notFound = Object.assign(new Error("Task not found"), { status: 404 });

    expect(queryRetry(0, notFound)).toBe(false);
    expect(queryRetry(1, notFound)).toBe(false);
  });

  it("retries other failures at most once", () => {
    const serverError = Object.assign(new Error("Internal Server Error"), { status: 500 });

    expect(queryRetry(0, serverError)).toBe(true);
    expect(queryRetry(1, serverError)).toBe(false);
  });

  it("retries failures without a status at most once", () => {
    const networkError = new Error("Failed to fetch");

    expect(queryRetry(0, networkError)).toBe(true);
    expect(queryRetry(1, networkError)).toBe(false);
  });
});
