# RS0: the run-scope platform spike

Run by the owner on 2026-11-29 with `scripts/spike-run-scope.sh`, in project `fugaro-dev`, region
`us-east5`, one gen2 Cloud Run job from `mirror.gcr.io/library/debian:bookworm-slim` (kernel 6.18.60),
all set-up done at run time. Every probe held; the script exited 0. It settles U1, U2 and U3 of the
[reconciliation](reconciliation.md).

## What it found

| | Answer |
| --- | --- |
| **U1: cut the agent off from the metadata server** | Three ways work. Root can block one uid with an iptables owner rule (A1) or a per-uid route (A2). **A non-root user can do it with no capability**: `unshare -Urn` gives its child a user and network namespace with no route out (A3). |
| **U2: can the agent read the runner's environment** | A different uid cannot (B.other-uid). **The same uid can** (B.same-uid), so one user for runner and agent exposes the ticket. A PID namespace hides the runner's process entirely (B.pidns). |
| **U3: downscoped storage token** | A Credential Access Boundary token over `runs/`, `locks/`, `tokens/` and `cache2/` of one repository lists, reads and writes there and is refused (403) on another repository, on a sibling prefix (`repoA2/`), on the bucket root and on `runs/` itself. Listing needs the `objectListPrefix` condition. |
| **Today** | Any process of the job reaches the metadata server (A0.other: 200), so any process can take the job's token. |
| **At run time** | Everything above ran from a stock image with nothing baked in (C.runtime), as a non-root uid (C.unprivileged). |

## What RS3 and RS5 build on it

- **RS5 (the agent and every repository-controlled process lose the job's token):** run each such
  process in `unshare -Urnpf --mount-proc`: no metadata route (A3), and the runner's process and
  environment are not visible (B.pidns). No root, no image change.
- **The agent's gateway must be a unix socket.** The namespace has its own loopback: the runner's
  loopback gateway is unreachable from inside it (A3.gateway-loopback: 000) and a unix socket path
  reaches across (A3.gateway-socket: ok).
- **RS3 (the storage token):** mint with the metadata-server token of the credentials account through
  the security token service, one rule per bucket, condition
  `resource.name.startsWith('projects/_/buckets/<bucket>/objects/<prefix>/<repo>/')` or the same
  prefix on `objectListPrefix`, for each of the four prefixes. The trailing slash is what refuses a
  sibling repository whose name begins with the same letters. The credentials account needs object
  access on the bucket (D3613).

## What it did not test

- It dropped from root to uid 1000 with `setpriv`; the real job starts as one non-root user from its
  first instruction. Unprivileged user namespaces can depend on the kernel and the container's
  seccomp profile, so RS5 carries a test that starts the isolation as that user in the real image.
- The image was Debian with iproute2, iptables, util-linux, socat and python3 installed at run time;
  the real image must hold `unshare` and `setpriv` (util-linux).
- One execution, one kernel. Not gen1.
- A token's lifetime and its refresh under a long run: RS3's to settle.

## The run

```
RESULT A0.runner PASS the runner reaches the metadata server
RESULT A0.other INFO uid 1000 today: 200
RESULT A1.iptables-uid PASS uid 1000: 000, root: 200
RESULT A2.route-uid PASS uid 1000: 000, root: 200
RESULT A3.netns-unprivileged PASS uid 1000 in its own user+network namespace: 000
RESULT A3.gateway-loopback INFO the runner's loopback from inside the namespace: 000
RESULT A3.gateway-socket PASS a unix socket reaches across the namespace
RESULT B.other-uid PASS uid 1001 cannot read uid 1000's environment
RESULT B.same-uid INFO the same uid reads it: 1
RESULT B.pidns PASS the runner's process is not visible from a PID namespace
RESULT C.runtime PASS set up at run time in a stock debian image, nothing baked
RESULT C.unprivileged PASS works as one non-root user, the real job's shape
RESULT D.mint PASS a Credential Access Boundary token was issued
RESULT D.* PASS 30 of 30 (28 per-prefix, 2 bucket-level): own prefix 200 (write, read, list) and other, sibling, root 403,
  for runs, locks, tokens and cache2
```
