import type { OrganizationsOrganization } from "@/api-client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "bun:test";

const { useOrganizationIdMock } = vi.hoisted(() => ({
  useOrganizationIdMock: vi.fn(),
}));

vi.mock("./useOrganizationId", () => ({
  useOrganizationId: useOrganizationIdMock,
}));

import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { useComponents } from "@/hooks/useComponentData";
import { FEATURE_CURSOR_AGENT } from "@/lib/experimentalFeatures";
import * as experimentalFeaturesModule from "@/hooks/useExperimentalFeatures";
import {
  experimentalFeaturesKeys,
  type ExperimentalFeature,
  type ExperimentalFeaturesRegistry,
} from "@/hooks/useExperimentalFeatures";
import { organizationKeys } from "@/hooks/useOrganizationData";
import * as apiClient from "@/api-client/sdk.gen";

const ORG_ID = "org-1";

function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

function createWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return createElement(QueryClientProvider, { client: queryClient }, children);
  };
}

function makeFeature(overrides: Partial<ExperimentalFeature> & { id: string }): ExperimentalFeature {
  return {
    label: overrides.id,
    description: "",
    released: false,
    ...overrides,
  };
}

function seedQueries(
  queryClient: QueryClient,
  {
    organization,
    registry,
    orgId = ORG_ID,
  }: {
    organization?: OrganizationsOrganization | null;
    registry?: ExperimentalFeaturesRegistry;
    orgId?: string;
  },
) {
  if (organization !== undefined) {
    queryClient.setQueryData(organizationKeys.details(orgId), organization);
  }
  if (registry !== undefined) {
    queryClient.setQueryData(experimentalFeaturesKeys.registry(), registry);
  }
}

beforeEach(() => {
  useOrganizationIdMock.mockReturnValue(ORG_ID);
});

describe("useExperimentalFeature", () => {
  it("returns has function and enabledExperimentalFeatures array", () => {
    const queryClient = createQueryClient();

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(Object.keys(result.current).sort()).toEqual([
      "enabledExperimentalFeatures",
      "has",
      "isLoading",
      "lookupFailed",
      "organizationReady",
      "retryOrganization",
    ]);
    expect(result.current.has).toEqual(expect.any(Function));
    expect(result.current.enabledExperimentalFeatures).toEqual(expect.any(Array));
  });

  it("returns false when the feature is not in the registry, even if the org has opted in", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: ["ghost"] },
      } as OrganizationsOrganization,
      registry: { features: [makeFeature({ id: "alpha" })] },
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.has("ghost")).toBe(false);
  });

  it("returns true when the feature is marked released, regardless of org opt-in", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: [] },
      } as OrganizationsOrganization,
      registry: {
        features: [makeFeature({ id: "alpha", released: true })],
      },
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.has("alpha")).toBe(true);
  });

  it("returns true when the feature exists and the organization has opted in", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: ["alpha"] },
      } as OrganizationsOrganization,
      registry: {
        features: [makeFeature({ id: "alpha" })],
      },
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.has("alpha")).toBe(true);
  });

  it("returns false when the feature exists but the organization has not opted in", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: [] },
      } as OrganizationsOrganization,
      registry: {
        features: [makeFeature({ id: "alpha" })],
      },
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.has("alpha")).toBe(false);
  });

  it("returns false when enabledExperimentalFeatures is undefined on the organization", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: { spec: {} } as OrganizationsOrganization,
      registry: {
        features: [makeFeature({ id: "alpha" })],
      },
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.has("alpha")).toBe(false);
  });

  it("returns false when no organization id is available", () => {
    useOrganizationIdMock.mockReturnValue(null);
    const queryClient = createQueryClient();

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.has("alpha")).toBe(false);
  });

  it("returns false while the registry has not loaded yet", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: ["alpha"] },
      } as OrganizationsOrganization,
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.isLoading).toBe(true);
    expect(result.current.has("alpha")).toBe(false);
  });

  it("returns true for isLoading while the organization has not loaded yet", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      registry: {
        features: [makeFeature({ id: "alpha" })],
      },
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.isLoading).toBe(true);
    expect(result.current.has("alpha")).toBe(false);
  });

  it("returns false for isLoading once organization and registry are loaded", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: ["alpha"] },
      } as OrganizationsOrganization,
      registry: {
        features: [makeFeature({ id: "alpha" })],
      },
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.isLoading).toBe(false);
    expect(result.current.organizationReady).toBe(true);
    expect(result.current.has("alpha")).toBe(true);
  });

  it("lists released features and features the organization opted into", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: ["beta"] },
      } as OrganizationsOrganization,
      registry: {
        features: [
          makeFeature({ id: "alpha", released: true }),
          makeFeature({ id: "beta" }),
          makeFeature({ id: "gamma" }),
        ],
      },
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.enabledExperimentalFeatures).toEqual(["alpha", "beta"]);
  });

  it("refreshes a mounted action catalog when the organization enables Cursor", async () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: { spec: { enabledExperimentalFeatures: [] } },
      registry: { features: [makeFeature({ id: FEATURE_CURSOR_AGENT })] },
    });
    const http = { request: new Request("http://localhost/api/v1/actions"), response: new Response() };
    const codex = { name: "runnerCodex" };
    const cursor = { name: "runnerCursor" };
    const list = vi
      .spyOn(apiClient, "actionsListActions")
      .mockResolvedValueOnce({ ...http, data: { actions: [codex] } })
      .mockResolvedValueOnce({ ...http, data: { actions: [codex, cursor] } });
    try {
      const { result } = renderHook(() => useComponents(ORG_ID), { wrapper: createWrapper(queryClient) });
      await waitFor(() => expect(result.current.data).toEqual([codex]));
      act(() =>
        seedQueries(queryClient, { organization: { spec: { enabledExperimentalFeatures: [FEATURE_CURSOR_AGENT] } } }),
      );
      await waitFor(() => expect(result.current.data).toEqual([codex, cursor]));
      expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ headers: { "x-organization-id": ORG_ID } }));
    } finally {
      list.mockRestore();
    }
  });

  it("returns organization-enabled features when the registry lookup fails", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: ["organization_byok"] },
      } as OrganizationsOrganization,
    });
    const registrySpy = vi.spyOn(experimentalFeaturesModule, "useExperimentalFeaturesRegistry").mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
    } as ReturnType<typeof experimentalFeaturesModule.useExperimentalFeaturesRegistry>);

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.lookupFailed).toBe(true);
    expect(result.current.has("organization_byok")).toBe(true);
    expect(result.current.enabledExperimentalFeatures).toEqual(["organization_byok"]);
    registrySpy.mockRestore();
  });

  it("returns an empty list while the registry has not loaded yet", () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, {
      organization: {
        spec: { enabledExperimentalFeatures: ["alpha"] },
      } as OrganizationsOrganization,
    });

    const { result } = renderHook(() => useExperimentalFeature(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current.enabledExperimentalFeatures).toEqual([]);
  });

  it("allows retry without marking a failed organization lookup ready", async () => {
    const queryClient = createQueryClient();
    seedQueries(queryClient, { registry: { features: [makeFeature({ id: "preview" })] } });
    const request = vi
      .spyOn(apiClient, "organizationsDescribeOrganization")
      .mockRejectedValueOnce(new Error("Organization unavailable"))
      .mockResolvedValue({
        data: { organization: { spec: { enabledExperimentalFeatures: ["preview"] } } },
        request: new Request("http://localhost/api/v1/organizations/org-1"),
        response: new Response(),
      });
    try {
      const { result } = renderHook(() => useExperimentalFeature(), { wrapper: createWrapper(queryClient) });
      await waitFor(() => expect(result.current.isLoading).toBe(false));
      expect(result.current.organizationReady).toBe(false);
      expect(result.current.has("preview")).toBe(false);
      act(() => result.current.retryOrganization?.());
      await waitFor(() => expect(result.current.organizationReady).toBe(true));
      expect(result.current.has("preview")).toBe(true);
    } finally {
      request.mockRestore();
    }
  });
});
