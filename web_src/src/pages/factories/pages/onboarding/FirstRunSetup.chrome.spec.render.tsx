import { render } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { FirstRunSetup } from "./FirstRunSetup";
import { withFirstRunQuery } from "./firstRunTestQuery";
import type { OnboardingPageModel } from "./useFirstRunSetupFlow";

export function renderSetup(model: OnboardingPageModel, path = "/org-1/workspaces/PAY/setup?step=issues") {
  return render(
    withFirstRunQuery(
      <MemoryRouter initialEntries={[path]}>
        <FirstRunSetup model={model} />
      </MemoryRouter>,
    ),
  );
}
