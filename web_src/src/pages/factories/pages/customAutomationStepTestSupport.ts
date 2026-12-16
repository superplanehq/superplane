import { fireEvent, screen, within } from "@testing-library/react";

export function flowRows() {
  return screen.getAllByTestId("custom-automation-step-row");
}

export function startStepDrag(position: number) {
  flowRows().forEach((row, index) => {
    row.getBoundingClientRect = () => new DOMRect(0, index * 100, 300, 100);
  });
  fireEvent.mouseDown(within(flowRows()[position]).getByRole("button", { name: /Reorder/ }), { button: 0 });
}
