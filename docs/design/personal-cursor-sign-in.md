# Personal Cursor sign-in

The `cursor` organization feature is off by default. It admits new personal
sign-ins. Later workspace switching and run admission must call
`models.RequireCursorAdmission` with this same feature. This change does not
select a workspace source or change the Cursor Cloud Agents integration.

## Personal API

All operations require an active human member and an active, unblocked account.
Support sessions, scoped tokens, API keys, and managed service identities cannot
use these operations. Organization and member IDs come from authentication.
The gateway follows the existing self-scoped personal Codex route policy.

| Method | Route | Result |
| --- | --- | --- |
| GET | `/api/v1/me/cursor-connection` | Describe the caller's connection |
| POST | `/api/v1/me/cursor-connection` | Start sign-in or reuse the active attempt |
| POST | `/api/v1/me/cursor-connection:cancel` | Invalidate pending sign-in |
| DELETE | `/api/v1/me/cursor-connection` | Invalidate sign-in and clear the credential |

Status is `disconnected`, `pending`, `ready`, or `reconnect_required`.
`available` indicates whether the organization and API runtime permit new
sign-ins. It does not indicate credential validity. Responses include the
pending browser URL and separate attempt and credential expiry times.
They never include a credential, ciphertext, or provider error.

Status, cancel, and disconnect remain available when the feature is off.
Cancel preserves a completed credential. Disconnect clears it. Both cleanup
operations are idempotent. An expired credential requires another sign-in.

## Durable lifecycle and credential custody

One connection row exists per organization and member. Membership locking
serializes starts, including the first insert. Duplicate starts share the same
attempt and invoke one SDK process. A valid connection does not start another
SDK process.

Every provider write compares the saved attempt ID and its deadline. Completion
also rechecks the organization feature, account, and membership in a transaction.
Member removal clears the attempt and credential in the deletion transaction.
Restoring membership cannot restore the old credential or attempt.

Cancellation on another replica invalidates completion immediately. The process
that owns the SDK observes persisted invalidation and terminates the subprocess.
After an API crash, the persisted deadline permits another attempt without
sticky sessions, process recovery, or manual row deletion.

| Bound | Limit |
| --- | --- |
| Attempt lifetime | Five minutes |
| Initial browser URL | Ten seconds |
| Concurrent SDK processes | Eight per API process |
| Invalidation observation | Once per second, with a three-second database deadline |
| Private result pipe | 64 KiB |
| Browser URL and credential length | 8 KiB each |

The bridge uses `@cursor/sdk@1.5.3` with a committed npm lockfile. Its published
types require Node.js 22.13 or later. It calls `Cursor.auth.login` with
`openBrowser: false`, `store: null`, and `onLoginUrl`. Cursor supplies the HTTPS
browser URL, polling flow, credential, and credential expiry.

The subprocess receives no credentials in arguments or environment variables.
It uses an isolated temporary home. A private file descriptor carries structured
results. Standard output and standard error are discarded. Failures return a
fixed client message. The API encrypts the credential with its injected
application encryptor, bound to the completion transaction and connection ID.
The encryption inventory includes this store for audit and key migration.

The API runtime includes Node.js and the SDK through a shared Docker stage.
Normal builds, prebuilt artifact builds, the demo image, and the development
`dev` target use that stage. Native execution helpers are omitted from this
login package. Runner execution packaging remains a separate task.

## Rollout and recovery

1. Apply the additive migration before API or encryption-worker rollout.
2. Keep matching `ENCRYPTION_MASTER_KEYS` on API replicas and encryption workers.
3. Verify provider network access from the API runtime.
4. Qualify the target fleet before enabling the organization feature.

The bundled Helm chart already references the encryption Secret on API and
worker processes. Reads of `superplanehq/helm-chart` and
`superplanehq/launchpad` through `gh api` returned HTTP 404 during implementation.
Their deployment configuration remains unverified. Hosted activation remains
outside this change.

To roll back, disable `cursor` and deploy the previous API. Retain the table,
encrypted rows, and encryption keys. Do not downgrade the schema or delete
credentials for deployment rollback. An old API ignores this additive table. Disconnect removes the local
credential; provider-side API key revocation remains available in Cursor.

## Qualification evidence

The implementation check passed all 1,571 tests in the requested `me`, models,
encryption, authorization, and gRPC suites. The SDK fixture tests execute the
real Node bridge and PostgreSQL lifecycle. They cover duplicate starts,
invalidation, stale success and failure, isolation, identity denial, bounded
provider failures, encryption binding, and key migration.

Both `make image.build` and the prebuilt `make image.package` path succeeded.
Both runtime images loaded SDK 1.5.3 as UID 65534 with Node.js 24.22.3.
Two independent containers served status, cancel, and disconnect against the
migrated development database. A killed and restarted API retained a completed
encrypted connection. With the flag off, the previous main API served the member
while the new encrypted row remained present.

A second crash left a pending attempt with a persisted deadline of
`2026-12-02T20:12:22.200994Z`. After that deadline, a new attempt completed at
`2026-12-02T20:12:29.987503Z`. This check used real elapsed time and no attempt-row
edits. Actual HTTP requests also confirmed that all four operations reject
scoped tokens, API keys, and support sessions.

The actual packaged SDK issued its browser URL through the Docker API.
Playwright reached `/loginDeepControl` and the visible **Sign in to Cursor**
heading. **Continue to sign in** redirected to `authenticator.cursor.sh`, where
Cloudflare returned HTTP 403 and **Performing security verification**.
No eligible Cursor account was supplied. Real credential issuance and expiry
remain unverified and require human authorization before merge. The attempt
was disconnected after this check.

The task evidence records the reviewed commit, final commands, crash-timeout
recovery, baseline comparison, and five Merge confidence assessments.
