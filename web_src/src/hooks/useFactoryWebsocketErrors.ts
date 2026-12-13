export function isBrowserTransportError(error: unknown): boolean {
  if (!(error instanceof TypeError) || ("status" in error && error.status != null)) {
    return false;
  }
  const response = "response" in error ? error.response : undefined;
  if (response && typeof response === "object" && "status" in response && response.status != null) {
    return false;
  }

  const message = error.message.trim().toLowerCase();
  return (
    message === "load failed" ||
    message === "failed to fetch" ||
    message === "network request failed" ||
    message === "networkerror when attempting to fetch resource."
  );
}
