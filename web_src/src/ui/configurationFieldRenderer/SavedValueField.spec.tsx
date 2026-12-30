import { describe, expect, it } from "bun:test";
import { render, screen, fireEvent } from "@testing-library/react";
import { useState } from "react";
import { ConfigurationFieldRenderer } from ".";

describe("saved sensitive node value", () => {
  it("keeps, replaces and clears the saved value without displaying the marker", () => {
    const saved = { "$superplane.keep": "field:opaque" };
    const changes: unknown[] = [];
    function Editor() {
      const [value, setValue] = useState<unknown>(saved);
      return (
        <ConfigurationFieldRenderer
          field={{ name: "password", label: "Password", type: "string", sensitive: true }}
          value={value}
          onChange={(next) => {
            changes.push(next);
            setValue(next);
          }}
        />
      );
    }
    render(<Editor />);
    const input = screen.getByLabelText<HTMLInputElement>("Password");
    expect(input.value).toBe("");
    expect(input.type).toBe("password");
    expect(changes).toEqual([]);

    fireEvent.change(input, { target: { value: "replacement" } });
    fireEvent.click(screen.getByRole("button", { name: "Keep saved value" }));
    fireEvent.click(screen.getByRole("button", { name: "Clear value" }));

    expect(changes).toEqual(["replacement", saved, null]);
    expect(input.value).toBe("");
  });
});
