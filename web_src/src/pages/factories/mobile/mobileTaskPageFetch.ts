const defaultLineModels = {
  models: [
    { id: "claude-opus-4-6", name: "claude-opus-4-6" },
    { id: "long-model", name: "Anthropic Claude Opus 4.6 with extended context" },
  ],
};

export function taskPageFetch(
  original: typeof fetch,
  lineModels?: (url: URL) => { models: { id: string; name: string }[] },
) {
  return async (input: RequestInfo | URL, init?: RequestInit) => {
    const request = input instanceof Request ? input : new Request(input, init);
    const url = new URL(request.url, "http://localhost");
    if (url.pathname.includes("/task-chat")) {
      return Response.json({ chat: { state: "idle", messages: [], actionsEnabled: true, readOnly: false } });
    }
    if (url.pathname.endsWith("/line-runner-models")) {
      return Response.json(lineModels?.(url) ?? defaultLineModels);
    }
    return original(input, init);
  };
}
