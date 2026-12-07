<!--
A fixture copy of docs/status.md's five tables, as the page stands on main
(2026-12-06), for scripts/status-counts.sh's tests.

It carries the real page's table shapes: three tables with a Merged column (UAT,
NT, WIP), "To do or parked" with a State column and no Merged, and "Done" with
only a Left column whose cells may name a count. The names, the Merged cells and
the counts inside a Done row are the real page's, copied so the reader is pinned
against a page the test does not fetch; the Left prose is cut to what the reader
must not mistake for a count.
-->

# A status page, for the counts script's tests

## UAT

| Spec | Merged | Left |
| --- | --- | --- |
| always-a-budget | 19/19 | owner-run Check 790 |
| api-key-review | not counted | owner Check 330 |

## Nearly There (NT)

| Spec | Merged | Left |
| --- | --- | --- |
| ground-rules | 50/51 | the one left: UO6 |
| mobile-identity-pairing | about 41/45 | owner-run M0 |

## Work in progress (WIP)

| Spec | Merged | Left |
| --- | --- | --- |
| shared-table-removal | 0/3 | T1 and T3 are live drafts |

## To do or parked

| Spec | State |
| --- | --- |
| gitlab-support | parked by the owner: 0 merged; not built until a named need |
| voice-module, collateral, backlog, plans, design | no plan or not a spec |

## Done

| Spec | Left |
| --- | --- |
| always-shared | none (10/10; AS4 shipped in 0.34.0); docs/always-shared |
| update-from-anywhere | none (21/22 merged; Check 930 passed 2026-11-30) |
