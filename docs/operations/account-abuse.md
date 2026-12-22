# Account abuse controls

Apply the database migration before you deploy the new API and WebSocket processes.
Set `ACCOUNT_ABUSE_RULES` to a JSON object on both processes. Use `{}` for
the defaults. An empty environment variable disables automatic detection.
Existing suspensions and bans remain in effect. Set
`DISCORD_ACCOUNT_ABUSE_WEBHOOK_URL` on the API only. Use a private Discord channel.

In Helm, set `accountAbuse.enabled` to true. Set `accountAbuse.secretName` to
the name of a Secret with the webhook key. Set overrides in `accountAbuse.rules`.
Keep these settings consistent across replicas. Workers and runners need no changes.

## Rules

| JSON key | Default | Effect |
| --- | ---: | --- |
| requests | 300 | Limit writes above this count for one API or CLI credential. |
| failedEndpoints | 50 | Restrict the account at this many distinct failed paths. |
| adminAttempts | 3 | Flag denied requests to installation admin routes for investigation. |
| internalAttempts | 3 | Temporarily suspend the account after this many network policy denials. |
| windowSeconds | 60 | Use this rolling window for the four counts. |
| throttleSeconds | 300 | Return HTTP 429 with Retry-After for writes with the same credential. |
| restrictSeconds | 3600 | Return HTTP 429 with Retry-After for one hour. |
| suspendSeconds | 3600 | Allow a new login after one hour. |
| signals | 2 | Suspend pending review after this many independent signals. |
| signalSeconds | 86400 | Keep signals for one day. |
| confirmedIncidents | 2 | Permanently ban the account after this many separate administrator confirmations. |

Counts apply across organizations and replicas. The volume rule counts only
POST, PUT, PATCH, and DELETE requests with a verified API or CLI bearer
credential. SuperPlane stores a hash of the credential. It does not count
browser sessions, reads, or MCP calls. MCP uses POST for reads too.
When one credential exceeds the limit, browser sessions, reads, and writes
with other credentials continue to work. Volume cannot combine with another
signal to suspend the account. The three independent signals are distinct
failures, denied admin access, and internal network denials. A legacy setting
of four signals disables automatic suspension for combined signals.

During an upgrade, older replicas still count all traffic. Wait for the
last old replica to stop before you enable detection. New replicas ignore
old volume limits and retain scan restrictions and suspensions.

SuperPlane attributes requests to verified accounts. This includes personal
tokens, CLI sessions, and MCP access.
Shared organization keys and anonymous traffic do not identify a human.
The network rule counts denied HTTP and TCP destinations in request context,
including integration setup and private MCP or model URLs. Background jobs
without an authenticated request do not count against an account.

The scan rule counts HTTP 4xx responses except 429 on unknown API paths
and on API routes with a verified bearer credential. It ignores errors on
known browser routes, including errors for different IDs. Query parameters do not
change the path. SuperPlane stores hashes of the paths in the rolling window.
Admin and network denials count under their own rule. They do not also
increase the distinct path count. An active limit does not extend on retry.

## Review an incident

Use a private channel. Discord shows the account name and email, the
environment, the action, the time, and the reason. Select **View account**
to open that account in the admin page. The hosted environments also link
to logs for this account within five minutes of the event. The API uses
`BASE_URL` to identify production and staging. Other installations show
the host name and omit the hosted log link.
The API retries failed deliveries after one minute. Use the incident ID to
identify duplicate deliveries. Review the account's events in PostgreSQL.

```sql
SELECT id, created_at, action, evidence, confirmed_by, confirmed_at, notify_after
FROM account_abuse_events
WHERE account_id = :account_id
ORDER BY created_at DESC;
```

Use the existing installation admin account controls to block or unblock an
account. A normal block does not confirm abuse. To confirm a detected incident,
send an authenticated administrator request to
`POST /admin/api/accounts/{accountId}/block` with the
`X-SuperPlane-Confirm-Abuse` header set to its incident ID.
Confirmation keeps the account blocked. Only a new incident after the last
confirmation can increase the count. A permanent ban rejects the unblock operation.

Suspension preserves account data and memberships. It revokes sessions,
personal tokens, and SuperPlane MCP OAuth codes and grants. It also revokes
organization keys that the account or its other keys created. Open
authenticated WebSockets recheck access every ten seconds.
An unblock does not restore credentials.
