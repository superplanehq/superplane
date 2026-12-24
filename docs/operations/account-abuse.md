# Account abuse controls

Apply the database migrations before you deploy the API and WebSocket processes.
Set `ACCOUNT_ABUSE_RULES` to a JSON object on both processes. Use `{}` for
the defaults. An empty environment variable disables automatic detection.
Existing suspensions and bans remain in effect. Set
`DISCORD_ACCOUNT_ABUSE_WEBHOOK_URL` on the API only. Use a private Discord channel.

In Helm, set `accountAbuse.enabled` to true. Set `accountAbuse.secretName` to
the name of a Secret with the webhook key. Set overrides in `accountAbuse.rules`.
Keep these settings consistent across replicas. Workers and runners need no changes.

## Hosted usage alerts

Set both thresholds in `accountAbuse.rules.hostedUsage`. Omit this object to
disable usage alerts. This example alerts when SuperPlane records $100 in
hosted AI charges or measures 1,200 hosted runner minutes in the last hour.

```yaml
hostedUsage:
  aiSpendCents: 10000
  runnerMinutes: 1200
```

Every five minutes the API checks the last hour for each organization.
Discord shows the organization, environment, hosted AI charges, token count,
runner minutes, and current running task count. Use **View organization** to
review the organization. The API queues at most one alert per organization
per hour. It retries failed deliveries after one minute.

- AI totals include charges and tokens recorded in the workspace usage
  ledger during the last hour. Runner agents report the full amount when
  tasks finish. A six-hour task that costs $120 adds $120 to the hour
  when it finishes. Its AI usage is absent while it runs. This alert
  cannot detect live spending by those agents. The totals exclude customer
  keys, subscriptions, and calls outside the ledger.
- Runner time includes only the part of each integrated task that ran
  during the hour on an installation fleet. Concurrent tasks contribute
  separately. Waiting tasks and organization fleets do not count.

High usage alone never changes access, starts an account investigation,
or stops a task. Check the plan and recent activity before you infer abuse.
The existing credit, budget, and parallel task limits still apply.

Before you enable these settings, replace every old API and WebSocket
replica. Older versions reject `hostedUsage` and can throttle normal traffic.
Disable detection before a rollback.

## Account security rules

| JSON key | Default | Effect |
| --- | ---: | --- |
| failedEndpoints | 50 | Restrict the account at this many distinct unknown API paths. |
| adminAttempts | 3 | Flag denied requests to installation admin routes for investigation. |
| internalAttempts | 3 | Temporarily suspend the account after this many network policy denials. |
| windowSeconds | 60 | Use this rolling window for the three counts. |
| restrictSeconds | 3600 | Return HTTP 429 with Retry-After for one hour. |
| suspendSeconds | 3600 | Allow a new login after one hour. |
| signals | 2 | Suspend pending review after this many independent signals. |
| signalSeconds | 86400 | Keep signals for one day. |
| confirmedIncidents | 2 | Permanently ban the account after this many separate administrator confirmations. |

The API accepts the legacy `requests` and `throttleSeconds` keys but ignores
them. Browser, API, and CLI traffic volume cannot trigger a restriction or
suspension. Old volume throttles no longer apply. Scan restrictions and
suspensions still apply. After an upgrade, only newly observed unknown API
paths count toward a new scan restriction or escalation.

Security signals include scans, denied admin access, and network denials.
The legacy setting of four signals disables combined automatic suspension.
Counts apply across organizations and replicas for the same verified account.

SuperPlane attributes requests to verified accounts. This includes personal
tokens, CLI sessions, and MCP access.
Shared organization keys and anonymous traffic do not identify a human.
The network rule counts denied HTTP and TCP destinations in request context,
including integration setup and private MCP or model URLs. Background jobs
without an authenticated request do not count against an account.

The scan rule counts HTTP 404 responses for unknown API routes only.
A missing resource on a known route does not count. Query parameters do not
change the path. SuperPlane stores hashes of the paths in the rolling window.
Admin and network denials count under their own rule. They do not also
increase the distinct path count. An active limit does not extend on retry.

## Review an incident

Use a private channel. Discord shows the account name and email, the
environment, the action, the time, and the reason. Select **View account**
to open that account in the admin page. The hosted environments also link
to requests and admin actions for this account within five minutes of the event. The API uses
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
confirmation can increase the count. Legacy scan and volume incidents remain
in the audit history, but you cannot confirm them or count them toward a ban.
A permanent ban rejects the unblock operation.

Suspension preserves account data and memberships. It revokes sessions,
personal tokens, and SuperPlane MCP OAuth codes and grants. It also revokes
organization keys that the account or its other keys created. Open
authenticated WebSockets recheck access every ten seconds.
An unblock does not restore credentials.
