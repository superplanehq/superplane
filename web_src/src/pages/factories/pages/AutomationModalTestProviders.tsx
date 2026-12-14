import { useState, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { vi } from "bun:test";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";

export function AutomationModalProviders({
  children,
  queryClient,
  yamlManaged = false,
  vcsProvider,
}: {
  children: ReactNode;
  queryClient?: QueryClient;
  yamlManaged?: boolean;
  vcsProvider?: string;
}) {
  const [client] = useState(() => queryClient ?? new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return (
    <FactoriesLayoutContext.Provider
      value={{
        organizationId: "org",
        factoryId: "factory",
        factoryKey: "sp",
        factory: vcsProvider ? { onboarding: { vcsProvider } } : null,
        configurationSource: { enabled: yamlManaged },
        factories: [],
        openCreateWorkOrder: vi.fn(),
      }}
    >
      <QueryClientProvider client={client}>
        <ThemeProvider>{children}</ThemeProvider>
      </QueryClientProvider>
    </FactoriesLayoutContext.Provider>
  );
}
