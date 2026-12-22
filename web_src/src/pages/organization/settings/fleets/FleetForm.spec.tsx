import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "bun:test";
import { client } from "@/api-client/client.gen";
import { FleetForm } from "./FleetForm";

const originalConfig = client.getConfig();

afterEach(() => {
  cleanup();
  client.setConfig(originalConfig);
});

it("shows the reserved ID error and keeps the configuration when the user retries", async () => {
  const message = "This fleet ID uses a prefix reserved for installation fleets. Choose a different fleet ID.";
  const bodies: Record<string, unknown>[] = [];
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: async (request) => {
      bodies.push(await (request as Request).json());
      if (bodies.length === 1) return Response.json({ code: 3, message }, { status: 400 });
      return Response.json({ fleet: { id: "builds" } });
    },
  });
  const onSaved = vi.fn();
  render(<FleetForm organizationId="org-1" onSaved={onSaved} onCancel={vi.fn()} refresh={vi.fn()} />);
  expect(screen.getByLabelText("Fleet ID")).toHaveAccessibleDescription(/installation fleets/);
  fireEvent.change(screen.getByLabelText("Fleet ID"), { target: { value: "g2-builds" } });
  fireEvent.click(screen.getByRole("button", { name: "Next" }));
  fireEvent.change(screen.getByLabelText("Runner version"), { target: { value: "v2" } });
  fireEvent.click(screen.getByRole("button", { name: "Next" }));
  fireEvent.click(screen.getByRole("button", { name: "Next" }));
  fireEvent.change(screen.getByLabelText("Memory MB"), { target: { value: "4096" } });
  fireEvent.click(screen.getByRole("button", { name: "Create fleet" }));

  expect(await screen.findByRole("alert")).toHaveTextContent(message);
  expect(onSaved).not.toHaveBeenCalled();
  for (let step = 0; step < 3; step++) fireEvent.click(screen.getByRole("button", { name: "Back" }));
  expect(screen.getByLabelText("Fleet ID")).toHaveValue("g2-builds");
  fireEvent.change(screen.getByLabelText("Fleet ID"), { target: { value: "builds" } });
  for (let step = 0; step < 3; step++) fireEvent.click(screen.getByRole("button", { name: "Next" }));
  fireEvent.click(screen.getByRole("button", { name: "Create fleet" }));

  await waitFor(() => expect(onSaved).toHaveBeenCalledWith("builds"));
  expect(bodies[1]).toMatchObject({ fleetId: "builds", runnerVersion: "v2", spec: { memoryMb: 4096 } });
});
