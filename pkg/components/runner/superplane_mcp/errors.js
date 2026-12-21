"use strict";

class SuperPlaneError extends Error {
  constructor(code, message, { status, cause } = {}) {
    super(message, { cause });
    this.name = "SuperPlaneError";
    this.code = code;
    this.retryable = ["rate_limited", "unavailable", "timeout"].includes(code);
    if (status !== undefined) this.status = status;
  }
}

function httpError(status, message) {
  const code =
    {
      401: "unauthorized",
      403: "forbidden",
      404: "not_found",
      408: "timeout",
      409: "conflict",
      429: "rate_limited",
      502: "provider_error",
      504: "timeout",
    }[status] || (status >= 500 ? "unavailable" : "invalid_input");
  return new SuperPlaneError(code, message, { status });
}

module.exports = { SuperPlaneError, httpError };
