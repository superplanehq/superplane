# Roll out Amazon Bedrock for workspace agents

Amazon Bedrock uses an API key from each organization. The API verifies the key against the public endpoint for the saved AWS Region. Runners use that same endpoint for inference. Workers check access before they dispatch an agent. No process needs a shared AWS key, AWS Region, or AWS role for this feature.

1. Apply the database migration. Deploy the API, workers, and compatible runner images before enabling the feature. The runner image must have the pinned OpenCode runtime with native Bedrock bearer authentication.
2. For self-hosted Helm, deploy the chart with the installation markers on the API and workers: `SUPERPLANE_INSTALLATION_TYPE` and `SUPERPLANE_SELF_HOSTED=yes`. Single-host Compose uses `SUPERPLANE_INSTALLATION_TYPE=single-host`. Keep Cloud API and workers in Cloud mode with `SUPERPLANE_BILLING_ENABLED` enabled.
3. Ask the owners of `superplanehq/helm-chart` and `superplanehq/launchpad` to confirm the deployed Cloud settings and network policy. The Bedrock path adds no deployment Secret keys. Confirm outbound HTTPS from the staging API and runners to `bedrock-runtime.<region>.amazonaws.com` for the Region on the test connection. Check the self-hosted API and runners too.
4. Enable the `organization_bedrock` feature for the staging test organization and grant the gated `bedrock` product feature. On self-hosted, enable only `organization_bedrock` for the test organization. Use an approved Region, target, and key from an authorized nonproduction AWS account.
5. Verify that the staging API can save the connection. Run planning and a representative automation on a Cloud staging runner and a self-hosted runner. Check the exact target in the usage ledger. Confirm that Bedrock usage is BYOK and that machine charges are unchanged. Record results without credentials.
6. After these checks pass, assign the `bedrock` entitlement to approved Enterprise plans or organizations. Enable `organization_bedrock` for the Cloud organizations in the rollout.

Live staging and self-hosted AWS checks are pending. Keep production Cloud activation gated until an operator records success.
