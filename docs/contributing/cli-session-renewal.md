# CLI session renewal protocol

The CLI sends `{"refresh":true}` to `POST /api/v1/cli/device`. Only an approved request with this option receives renewable credentials. Same-origin checks and browser approval still apply. The browser session must be valid for approval. Its deadline does not limit the issued CLI session.

## Rotation and recovery

Before each exchange, the CLI generates two independent 32-byte random secrets. It saves them with the current pair in one private record before it sends the request. It sends `refresh_token`, `next_access_token`, and `next_refresh_token` in the JSON body of `POST /api/v1/cli/session/refresh`. The current refresh token authorizes the exchange. The next tokens also prove that a retry belongs to the same exchange.

The server locks the account before the device session. It validates the account and reserves the replacement hashes before it commits the new pair. It retains consumed hashes through their original refresh deadline, or through the ten-minute recovery window if that ends later. A replacement cannot reuse a reserved hash. No cleartext token is stored on the server.

An exact retry within ten minutes can recover only the current successor. The response confirms the pair supplied by the CLI and reports the remaining lifetimes. The server does not rotate again or extend the deadlines. A late or superseded exact retry returns no credentials. A still-unexpired consumed refresh token with different successor proof revokes the device session. A copy of the complete pending credential record cannot be distinguished from the original client.

The CLI can send the pending exchange to `POST /api/v1/cli/session/revoke` to revoke either the original pair or its committed successor. This operation never issues tokens. `DELETE /api/v1/cli/session` accepts the current access token even after its access deadline.

## Release order

Apply the migration first. Update all API replicas and node request cleanup workers before releasing a CLI that requests renewal. An older worker can delete a renewable session when its access token expires. Publish the CLI guide with the compatible release. No new service configuration is required.
