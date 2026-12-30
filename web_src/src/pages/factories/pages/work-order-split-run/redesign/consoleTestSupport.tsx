/* eslint-disable react-refresh/only-export-components -- shared test renderer and telemetry fixture */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { TooltipProvider } from "@/ui/tooltip";
import { LiveHeaderSpendProvider, useReportLiveHeaderSpend } from "../liveHeaderSpendContext";
import type { SPLIT_RUN_RUNNING } from "../splitRunMocks";
import { AutomationsConsoleVariant } from "./AutomationsConsoleVariant";

type ConsoleProps = Parameters<typeof AutomationsConsoleVariant>[0];

export function renderConsole(
  fixture: typeof SPLIT_RUN_RUNNING,
  extra: Partial<ConsoleProps> = {},
  liveSpend?: [string, number, number],
  entry = "/org-1/workspaces/sp/tasks/1?lineId=line-1",
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const ui = (next: typeof fixture) => (
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[entry]}>
        <ThemeProvider>
          <TooltipProvider>
            <LiveHeaderSpendProvider>
              {liveSpend ? <ReportFooterSpend spend={liveSpend} /> : null}
              <Routes>
                <Route
                  path="/:organizationId/workspaces/:factoryKey/*"
                  element={<AutomationsConsoleVariant fixture={next} source={next.source} {...extra} />}
                />
              </Routes>
            </LiveHeaderSpendProvider>
          </TooltipProvider>
        </ThemeProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
  const view = render(ui(fixture));
  return { ...view, client, rerenderConsole: (next: typeof fixture) => view.rerender(ui(next)) };
}

function ReportFooterSpend({ spend }: { spend: [string, number, number] }) {
  useReportLiveHeaderSpend(...spend);
  return null;
}
