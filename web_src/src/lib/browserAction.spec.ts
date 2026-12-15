import { afterEach, describe, expect, it, mock, spyOn } from "bun:test";

import { followBrowserAction } from "./browserAction";

describe("followBrowserAction", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("returns false when the action has no URL", () => {
    expect(followBrowserAction(undefined)).toBe(false);
    expect(followBrowserAction({})).toBe(false);
  });

  it("assigns the location for a GET action", () => {
    const assign = mock();
    const previousAssign = window.location.assign.bind(window.location);
    window.location.assign = assign;

    expect(
      followBrowserAction({
        method: "GET",
        url: "https://github.com/apps/superplane/installations/new?state=abc",
      }),
    ).toBe(true);
    expect(assign).toHaveBeenCalledWith("https://github.com/apps/superplane/installations/new?state=abc");

    window.location.assign = previousAssign;
  });

  it("opens a manual GET action in a new tab", () => {
    const url = "https://api.slack.com/apps";
    const open = spyOn(window, "open").mockReturnValue(null);
    const assign = spyOn(window.location, "assign").mockImplementation(() => {});
    try {
      expect(followBrowserAction({ method: "GET", url, openInNewTab: true })).toBe(true);
      expect(open).toHaveBeenCalledWith(url, "_blank", "noopener,noreferrer");
      expect(assign).not.toHaveBeenCalled();
    } finally {
      assign.mockRestore();
      open.mockRestore();
    }
  });

  it("submits a form for a POST action in the current tab", () => {
    const submit = mock();
    const previousSubmit = HTMLFormElement.prototype.submit;
    HTMLFormElement.prototype.submit = submit;

    expect(
      followBrowserAction({
        method: "POST",
        url: "https://github.com/settings/apps/new",
        formFields: { manifest: "{}", state: "abc" },
      }),
    ).toBe(true);

    const form = document.querySelector("form");
    expect(form?.getAttribute("method")).toMatch(/post/i);
    expect(form?.action).toContain("https://github.com/settings/apps/new");
    expect(form?.target).toBe("");
    expect(submit).toHaveBeenCalled();

    HTMLFormElement.prototype.submit = previousSubmit;
  });
});
