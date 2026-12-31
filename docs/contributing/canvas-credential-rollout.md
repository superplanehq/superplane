# Roll out canvas credential references

Canvas credentials use the existing organization secret store. Canvas records keep the secret name and key. Workers use the existing organization-scoped lookup, so they need no new service endpoint, environment variable, or secret key. This avoids introducing a second encryption format for canvas records.

## Reader and writer paths

| Path | Credential behavior |
| --- | --- |
| Queue and execution | The configuration builder evaluates expressions and stores the result in the execution snapshot. Only the five affected actions resolve secret references when they build provider requests. |
| Triggers, webhooks, and hooks | These paths do not use the affected credentials. Cloud SQL polling uses execution metadata and the GCP integration. |
| Publication and setup | Setup validates configuration without fetching organization secret values. Commit reads its baseline from the locked draft. |
| Canvas files and direct import | Draft saves and direct creation validate incoming values. File reads mask saved literals and expression source. |
| Generated canvases and workspace templates | Canvas creation checks the new graph. Generated updates compare it with the installed version. |
| Execution history | The public API masks saved credentials. Raw history can contain old typed values and evaluated expressions. |

## Deploy and roll back

1. Upgrade all workers before enabling API writers that accept references for these fields.
2. Stop old API writers before you switch writes to the new API release.
3. After the switch, use a compatible build or roll forward. Earlier workers cannot use these references.

Do not convert references back to typed values to roll back. There is no migration or backfill. Old versions, execution history, and backups can still contain plaintext. Keep existing access and retention controls. Replace old credentials with newly issued credentials in organization secrets. Schedule revocation after in-flight consumers no longer need the old credentials.
