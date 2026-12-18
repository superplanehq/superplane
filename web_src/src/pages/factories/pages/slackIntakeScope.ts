export interface SlackIntakeBinding {
  integrationId: string;
  allChannels: boolean;
  channelIds: string[];
}

const ALL_CHANNELS = "*";

export function slackBindingFromResource(integrationId = "", resourceId = ""): SlackIntakeBinding {
  const allChannels = resourceId.trim() === ALL_CHANNELS;
  return {
    integrationId,
    allChannels,
    channelIds: allChannels ? [] : normalizeChannelIds(resourceId.split(",")),
  };
}

export function slackBindingResource(binding: SlackIntakeBinding): string {
  return binding.allChannels ? ALL_CHANNELS : normalizeChannelIds(binding.channelIds).join(",");
}

export function slackBindingMissing(binding: SlackIntakeBinding): boolean {
  return !binding.integrationId || !slackBindingResource(binding);
}

function normalizeChannelIds(ids: string[]): string[] {
  return [...new Set(ids.map((id) => id.trim()).filter(Boolean))].sort();
}
