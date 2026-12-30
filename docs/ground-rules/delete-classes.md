# The delete classes

Every planned removal is judged on **what it deletes**, never on the fact that it is a delete
(D3430, [reconciliation.md](reconciliation.md) — it wins over [spec.md](spec.md)). Two classes:

| Class | What it is | A remove may apply it |
| --- | --- | --- |
| **Recreatable** | Fugaro made the object and the same apply makes it again: a Cloud Run job or service, a Scheduler job, an image and the registry repository holding it, a build artifact, and a service account or an IAM binding Fugaro wrote | yes, with no approval |
| **Irreplaceable** | an apply cannot put it back: a Secret Manager secret, a bucket and its objects, the RTDB, Firestore, a KMS key, Terraform state, the policy and the settings, the spend ledger and the run history — and a type nobody has decided about | no; `update` refuses it |

The implementation is one table, `removalClasses` in `internal/infra/tf/cover.go`, one row per
resource type of `allowedTypes`. Each row carries both answers, because `RefusesRemovalType` (D1551's
type question) and `RemovalClass` (D3430's per-change question) ask the same thing and may not be
told different classifications.

The class column is D3430's; the gate still reads D1551's column, and `RefusesRemovalType` is
byte for byte the predicate it was. A removal of a `google_artifact_registry_repository` or a
`google_service_account` therefore refuses today exactly as it did before DG0, and `RemovalClass` is
the answer DG1a moves that gate onto.

## Per change, not only per type

`tf.RemovalClass(rc ResourceChange, people []string) Class` reads two things besides the type.

- **An IAM member grant** is judged by the member it names. A grant to one of **Fugaro's own
  service accounts** — the IDs the modules create, plus the per-job accounts — is a binding Fugaro
  wrote, and recreatable. Every other member is membership and irreplaceable: a grant to a person, and
  a grant to a service account Fugaro did not make (an operator's CI account, say). `update` admits
  one of those only when `people` records that member's removal — the roster DG5 writes when a
  membership command revokes what it can reach (D3454), matched by the same folded comparison, over
  the whole member text, that `cli.RemovalRecorded` makes, so the spelling a member was recorded in is
  not what decides it. The record is `config/admin/access_removed`: `user revoke`, a demoting
  `user grant`, `user offboard` and every `workspace` command that takes a project role away write it.
  `update` reads it only for a plan that removes a person's grant, and an unreadable record or roster
  refuses that plan. A recorded person the roster holds as a project admin again is not admitted. A
  grant a command could not reach is then removed by the owning member's own `update`, and the refusal
  of an unrecorded person names the command that records them, unless it would take more than the
  grant away. No command records a service account outside Fugaro's own set (D3123) or a group, so
  removing one is refused, as is a domain or a public member.
- **actAs on a job account** is the one grant whose member rule is set aside (BR5, R16, D3102 as
  amended): a launcher's `roles/iam.serviceAccountUser` on a service account Fugaro made for a job — a
  per-repository run account or a shared project job account, the `fugaro-<readable>-<8 hex>` shape — is
  recreatable whatever its member is, because the compute module writes that row as the cross product of
  its own launcher and run-account lists, and the withdrawal of Batch removes exactly the shared
  accounts' rows (`local.batch_grant_accounts`). The role and the account, read out of the grant, are
  what keep it narrow: the preload account is a fixed ID and not job-shaped, so an operator's actAs on
  it still refuses, and a person taken off a launcher list still refuses on their own project grant
  beside this row.
- **The workspace service account** (`google_service_account` with
  `account_id = fugaro-workspace-iam`, Terraform's `workspace_iam`) is irreplaceable (D3456): `Link`
  is the member owner's act and no admin list exists for `update` to re-grant from, so a recreated
  account is not the installation's again.

An **unclassified type** — one added to `allowedTypes` and no row — is irreplaceable, and so are a
change that carries no member where the rule needs one, a member whose address is empty
(`serviceAccount:` or `user:` with nothing after it) and a record that names nobody. Blank inputs
are refused rather than compared with each other. A task that finds a type Fugaro makes missing
from the table adds its row in its own change.

Consumers: DG1a (the managed gate), DG2 (`tf.Guard` and `--allow-delete`), DG3 (`prevent_destroy`),
UO2 (retiring per-repository roots), AG2a (an agent's `update`) and DG4 (the end-to-end test).
