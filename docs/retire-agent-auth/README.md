# Retire agent.auth

**Status: all decisions answered; tasks not yet approved; nothing is implemented.** The owner answered
D3760–D3769 on 2026-12-05: eight as recommended; D3764 (local exec's authentication becomes its own
spec, and exec is held as it is until then) and D3768 (a shared job is gated on the service's address
alone) not.

**Owner:** Dimi Paun. Received 2026-12-05 ("any trace of agent.auth should be gone!"), reconciled and
planned the same day against `origin/main` at `31146c3ab`.

A repository has no auth mode since release 2 of
[model-credentials-routing](../model-credentials-routing/README.md) (X2, 0.34.0): the routing table and
pools choose the credential. This plan removes what still reads, writes, names or teaches the key.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | Assumptions A1–A4, findings F1–F25, resolutions R1–R8, decisions D3760–D3769 (answered), open items O1–O7, UNVERIFIED U1. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | 28 tasks (RA1–RA28) in six levels, 20 in the first. No task is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**Headline findings:** the README and the sandbox still teach the refused key (F1); `fugaro lift`
still proposes it (F2); the runner still honours it on a non-default ref, and dropping it there changes which model path the run takes (F4, F22); the run feed's `auth`
key is required by every deployed console (F8); `enable_vertex` follows the defaulted auth (F13).

**Numbers reserved:** decisions **D3760–D3769** (all used; the highest taken before was D3759, and
no open pull request carries a higher one). No check number is reserved.

**What waits on something external:** each task's go; RA18 ships in a console release; local exec
routing waits on its own spec (O7), and RA4's widening of shared-job reach on its in-job security
review (O6).
