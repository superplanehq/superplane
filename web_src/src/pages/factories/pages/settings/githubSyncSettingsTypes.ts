import type { MeVcsProviderRepository } from "@/api-client";
import type { FactoryConfigurationSourceState } from "../../lib/factoryConfigurationSource";

export type GitHubSyncSelection = {
  repositoryId: number;
  provider?: string;
  repository?: string;
  branch: string;
  manifestPath: string;
};

export type GitHubSyncSettingsProps = {
  organizationId: string;
  factoryId: string;
  source?: FactoryConfigurationSourceState;
  loading?: boolean;
  statusError?: string;
  onRefreshStatus: () => void;
  repositories: MeVcsProviderRepository[];
  provider?: "github" | "bitbucket";
  onProviderChange?: (provider: "github" | "bitbucket") => void;
  repositoriesLoading?: boolean;
  repositoriesUnavailable?: boolean;
  repositoriesError?: string;
  refreshingRepositories?: boolean;
  onRefreshRepositories: () => void;
  canUpdate: boolean;
  canCreateTask?: boolean;
  saving?: boolean;
  syncing?: boolean;
  disabling?: boolean;
  fixing?: boolean;
  onConfigure: (selection: GitHubSyncSelection) => Promise<unknown>;
  onSync: () => Promise<unknown>;
  onDisable: () => Promise<unknown>;
  onFix?: () => Promise<unknown>;
  connectionsHref: string;
};
