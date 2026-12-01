import type { MeVcsProviderRepository } from "@/api-client";
import type { FactoryConfigurationSourceState } from "../../lib/factoryConfigurationSource";

export type GitHubSyncSelection = {
  repositoryId: number;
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
  repositoriesLoading?: boolean;
  repositoriesUnavailable?: boolean;
  repositoriesError?: string;
  refreshingRepositories?: boolean;
  onRefreshRepositories: () => void;
  canUpdate: boolean;
  configurationAvailable?: boolean;
  saving?: boolean;
  syncing?: boolean;
  disabling?: boolean;
  onConfigure: (selection: GitHubSyncSelection) => Promise<unknown>;
  onSync: () => Promise<unknown>;
  onDisable: () => Promise<unknown>;
  repositoriesHref: string;
  connectionsHref: string;
};
