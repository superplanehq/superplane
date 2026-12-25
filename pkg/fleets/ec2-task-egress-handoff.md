# Roll out EC2 runner task isolation

The December 22 Strix retest obtained an IMDSv2 token from a staging Bash task.
It did not read instance-profile credentials. The task also reached the public staging API.
The Docker finding comes from review of the default bridge configuration. The retest did not identify a separate Docker run.
Source: Strix run `0ab9808a-01bb-4298-b686-8be654851d5f`, execution `e2688bb6-cc9d-4790-b8e4-dc4da89fd329`, canvas `310d95b1-81d4-447c-8d6c-24cc69d534f9`.

## Configure the fleet

Set `fleets[].aws.taskEgress` in Fleet Manager. All tasks in a fleet use
the same policy. Task definitions cannot change it.

| Mode | Task access |
| --- | --- |
| `offline` | No outbound proxy. |
| `allowlist` | HTTP and CONNECT to the exact public DNS names and ports in `destinations`. |
| `public` | HTTP forwarding on port 80 and CONNECT tunnels on ports 80 and 443 to public DNS names. |

Omit `mode` to retain the previous behavior. A nonempty list selects
`allowlist`. An empty list disables internet access. Only `allowlist` accepts
a nonempty list. An empty policy also disables Docker images.

For public access, use a runner with an EC2 public IPv4 address and no inbound
security group rules. Use a dedicated VPC with only VPC-local and internet
routes. Do not enable public mode on fleets with private routes outside the VPC,
such as peering, transit gateways, or VPN routes. The runner does not discover
those routes. Replace the runners after changes to VPC address ranges.

The runner reads its public address and VPC address ranges through IMDSv2 before
registration. The proxy rejects the entire DNS result if any address is in a VPC
range, is private or special-purpose, or belongs to the runner. It dials only
the addresses it checked. Tasks have no direct route or general DNS access.
Clients must support the proxy.

Public mode uses Cloudflare DNS over HTTPS at `https://1.1.1.1/dns-query`. Permit
outbound TCP port 443 to `1.1.1.1` from the runner. Keep the system CA trust store
available. The proxy does not fall back to the host resolver. Allowlist mode
continues to use the host resolver.

CONNECT permits opaque TCP tunnels on both ports. The proxy does not inspect TLS. A task can send any credential
it can read to a public service. Limit the secrets and permissions available
to untrusted code. Use a separate restricted fleet when required.

The public proxy permits 128 concurrent requests or tunnels per task and
50 new requests per second with a burst of 100. Check runner logs for
`Task egress request failed` and the task ID. The proxy reports policy
denials (403), limits (429), DNS or upstream failures (502), and timeouts
(504). Upstream services can also return these codes.

The `images` list is independent of network mode. Use fully qualified image
references with SHA-256 digests. The trusted runner pulls approved images
before registration. Docker tasks use `--pull=never`. Configure registry,
authentication, redirect, and storage access for the daemon separately.

## Enable public access on existing isolated fleets

1. Publish runner and Fleet Manager releases with mode support. Keep the existing policy while upgrading both components.
2. Verify the runner version, EC2 public address, IMDSv2 access, and all attached security groups. Confirm the subnet route tables and access to the public DNS endpoint.
3. Set `taskEgress: {mode: public, images: []}` in staging. Drain and replace workers because policy changes apply at bootstrap.
4. Verify an unlisted public API and a PR repair. Use the disposable fixture below for protected destinations.
5. Replace one production fleet. Check proxy errors, connection limits, and task completion before replacing the other fleets.
6. To roll back, restore the previous destination list and omit `mode`. Replace workers before downgrading either component. Keep task isolation enabled.

Host tasks use Bubblewrap with a fresh network and PID namespace, a limited filesystem, UID/GID `65534`, no supplementary groups, and no new privileges. The runner uses a separate, trusted root service to configure those namespaces. Other providers keep their existing installer identity. Docker tasks use the daemon's built-in seccomp profile and UID/GID `65534`. In both modes, the only network interface inside the sandbox is loopback. The optional relay can connect only to runner-owned Unix sockets. Claude and Cursor use separate fixed-purpose handlers for authorized host tasks.

The installer writes the trusted `RUNNER_EC2_TASK_POLICY` into `/etc/default/superplane-runner`. It requires `bubblewrap` and `setpriv` on the AMI. The runner uses the local Docker daemon if the policy names Docker images. Trusted metadata tag discovery, registration, CloudWatch, and Session Manager run outside the task namespace. No new secret or server configuration is required. Keep IMDSv2 required. The IMDS response hop limit is not the task boundary.

## Replace legacy staging workers

1. Disable tenant dispatch to the affected fleets. Cancel or drain running tenant work, then remove the old workers. A disabled fleet does not stop busy runners. Compare pending, idle, and busy runner records with EC2 instances and confirm that no old worker can receive or continue tenant work.
2. Publish the runner release through `.semaphore/prepare-runner-release.yml` and `.semaphore/publish-runner-release.yml`. Record the published `runner/vX.Y.Z` and source commit. Verify the selected release source serves the architecture bundle and matching `checksums.txt` before changing bootstrap. Publish a Fleet Manager image that includes this change and record its version and digest. Build a new AWS runner AMI with the updated Packer template and record the regional AMI ID.
3. Update hosted configuration through the infrastructure owner. Launchpad revision `a8cfa5e36b65b2f90d9ab85d6ab67b2b96141e6b` declares Fleet Manager `v0.2.0`, AMI `ami-0995fd5ada13a92ad`, and the versioned GitHub release URL for staging fleet `e1-large-amd64`. Those values are source observations, not live deployment evidence. Update the ECS `FLEET_MANAGER_CONFIG` renderer in `terraform/modules/aws/fleet-manager` to pass the immutable `runnerVersion` and approved `aws.taskEgress` for each affected fleet. Update staging values in `terraform/environments/runners-aws-staging`. Record the effective `runnerVersion` in SuperPlane and the effective `aws.iamInstanceProfile` on EC2. Its declared name is `superplane-runners-staging-instance`. Keep the existing Fleet Manager installation token source.
4. For Helm deployments, use `fleets[].aws.taskEgress` and `fleets[].runnerVersion` in `release/fleet-manager-chart`. The SuperPlane chart's `componentReleases` values advertise versions for setup; they do not set EC2 task policy. Confirm the live hosted `superplanehq/helm-chart` and Launchpad configuration before activation. The public Fleet Manager installation guide and `superplanehq/terraform` example describe manager permissions only.
5. On restricted staging workers, perform deny-only checks from both task modes. Verify approved workload destinations, task credentials, log delivery, cancellation, and trusted metadata tag discovery. Do not request live metadata tokens or credentials from a task. Apply the reviewed IAM reduction and confirm prior instance-profile sessions were revoked or had expired. Record the checks and outcome without credential values.
6. Enable tenant dispatch only after the replacement and validation. Keep dispatch disabled if a rollback restores unrestricted workers. Older runners remain protocol-compatible but do not enforce this boundary.

## Reduce instance-role permissions

Review the [Launchpad runner role source](https://github.com/superplanehq/launchpad/blob/a8cfa5e36b65b2f90d9ab85d6ab67b2b96141e6b/terraform/modules/aws/runner/main.tf) against the live role. That source declares CloudWatch writes to two groups, unscoped log-group discovery, and five Session Manager actions. The candidate below narrows stream writes. If the fleet does not need Session Manager, omit all session-related statements and disable its agent. Trusted IMDS tag discovery and SuperPlane registration do not require instance-role API permissions.

Use the following candidate for CloudWatch system logs. Substitute the actual account, partition, region, and configured group in `RUNNER_GROUP_ARN`. The staging source declares `/superplane/staging/runners/v2`. If CloudWatch is disabled, omit these statements too.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "DiscoverLogGroups",
      "Effect": "Allow",
      "Action": "logs:DescribeLogGroups",
      "Resource": "*"
    },
    {
      "Sid": "ListRunnerStreams",
      "Effect": "Allow",
      "Action": "logs:DescribeLogStreams",
      "Resource": "RUNNER_GROUP_ARN:*"
    },
    {
      "Sid": "WriteRunnerStreams",
      "Effect": "Allow",
      "Action": ["logs:CreateLogStream", "logs:PutLogEvents"],
      "Resource": [
        "RUNNER_GROUP_ARN:log-stream:i-?????????????????",
        "RUNNER_GROUP_ARN:log-stream:i-?????????????????/system",
        "RUNNER_GROUP_ARN:log-stream:i-?????????????????/cloud-init",
        "RUNNER_GROUP_ARN:log-stream:i-?????????????????/cloud-init-output"
      ]
    }
  ]
}
```

`DescribeLogGroups` has no resource-level scope. Remove it if agent verification shows it is unnecessary. `DescribeLogStreams` uses the log group ARN format accepted by CloudWatch Logs. The shared role needs stream wildcards because AWS allocates instance IDs at launch. The pattern matches 17-character EC2 IDs and the four configured stream forms. Verify it against the staging IDs. If the log group is shared with other systems, dedicate a group to the fleet before granting this access.

If operators require Session Manager, retain `ssm:UpdateInstanceInformation` and only the four `ssmmessages` channel actions in the Launchpad source. Verify whether `UpdateInstanceInformation` can use the staging managed-instance resources and ownership conditions for this agent version. The channel actions require `Resource: "*"`. Permit session log writes only to the configured `/superplane/staging/runners/sessions` group and the session stream names observed on a disposable instance. Leave KMS log encryption with CloudWatch Logs. Add no instance KMS access unless a separate reviewed session feature requires it. Keep `ssm:StartSession`, `ssm:ResumeSession`, and `ssm:TerminateSession` with operator identities. Keep EC2 launch, tag, describe, terminate, and `iam:PassRole` with the Fleet Manager identity.

Resolve the profile to its current role with `iam get-instance-profile`. Use `iam get-role` for the trust policy and permission boundary. List attached policy ARNs and retrieve each default policy version. List and retrieve every inline policy. Compare those documents, organization SCPs, the permissions boundary, and relevant resource policies with the candidate. Check for grants outside logging and required session functions. Use IAM simulation and a canary with real platform services before replacing the effective policy.

Coordinate revocation with the incident owner. Revoke any still-valid role sessions issued before the incident cutoff, or record evidence that they expired. Replace affected instances so new sessions use the reviewed role configuration. Use CloudTrail to review activity associated with the role and record the time range, findings, and remediation status without credential values.

## Verify on disposable Linux

Use a disposable Linux host with systemd 254 or later, cgroup v2, Bubblewrap, Docker, `iproute2`, OpenSSL, and Python 3.
The fixture forces a memory kill inside a 64 MiB task cgroup. It checks that the runner can still upload logs, return results, and process a cancellation.
Install Git and Node.js where the host task sandbox can run them with `PATH=/usr/sbin:/usr/bin:/sbin:/bin`.
Use Node.js 22.21 or later in the 22.x series, or Node.js 24 or later.
The online check needs `fetch` support for `NODE_USE_ENV_PROXY`.
The fixture checks both tools in the sandbox before it pulls the Docker image.

Build the static runner and the Linux agent test binary. Then run the fixture.

```bash
CGO_ENABLED=0 go build -o tmp/ec2-fixture-runner ./cmd/runner
go test -c -o tmp/ec2-isolation.test ./pkg/runners/agent
bash release/runner/test-ec2-isolation.sh tmp/ec2-fixture-runner tmp/ec2-isolation.test
```

The fixture uses local IPv4 and IPv6 stand-ins in a separate network namespace. It uses a real Docker daemon and does not use AWS credentials.
