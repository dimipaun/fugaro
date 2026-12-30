# The design: managing every configuration, behind the generic writer and the managed gate

**Status as of 2026-11-10: in progress, 8/14 merged; see [docs/status.md](../status.md) for the current table.** Every decision in this document is **open with a
recommendation**, written to be answered by the owner. **Where this file and
[reconciliation.md](reconciliation.md) disagree, the reconciliation wins.**

The owner's ruling of 2026-11-03 is the whole of the requirements: *"not to touch any of the
configuration files by hand, be it repo, project, or local level, meaning that we should have
management commands in Fugaro just like with settings."* The design is built **behind managed mode**:
every new command carries a row in the managed gate's command set
([managed spec](../managed-agent-converge/spec.md) §3.1), and **D1026** — a `Typed` step is never
admitted by a plan gate ([managed reconciliation](../managed-agent-converge/reconciliation.md:223)) —
is inherited unchanged (§5).

## 1. What "managed" means for a configuration

A configuration that is **managed** is one a command can read, edit and publish where a person today
edits a file by hand. Three properties define it, and each is a rule of this design:

1. **Every key has a writer.** The registry's `Owner` column
   (`internal/settings/registry.go:87`) names the command family that writes a key;
   a key whose owner is not a command that exists, or a sentence saying `setup` or `update` owns it, is
   the defect this design closes (§4).
2. **Every shape has a mechanism.** The generic writer handles scalars and string lists today
   (`internal/cli/settings_set.go:117`); a map entry, an object-list entry and a
   concrete spelling of a wildcard key have none. §2 gives them one, in the generic path, and a
   dedicated command exists only where a rule differs (§3).
3. **Nothing is published by a second command.** The HARD RULE in `CLAUDE.md` — `fugaro update` is the
   whole upgrade — means an edit that must be published to reach a run is published by the same run's
   `update`, not by a follow-up `fugaro config publish`. §3.6 folds the layer file's publish into the
   edit and into `update`.

## 2. The generic writer, extended first

**Recommendation: extend `fugaro settings set|unset` before any dedicated command is written** (D1160).
One mechanism closes gap 1 of the audit (a repository's `workflows.*`, 37 keys) and most of gap 2 (the
project layer file's entries, D1175), and the dedicated commands of §3 are then only the ones whose
*rules* differ, not the ones whose *shape* does.

### 2.1 A concrete key addresses a wildcard row

The registry spells a wildcard key `workflows.*.commands.test`
(`internal/settings/registry.go:235`). `settingsWriteLookup`
(`internal/cli/settings_set.go:624`) reaches a wildcard row only for a spelling
`settingsGenericKeys` names, so a concrete key a person would type — `workflows.web.commands.test` —
resolves to no row and is refused.

**Recommendation (D1161): a concrete key matches the wildcard row whose pattern it fits.** The
resolution is the settings read's own rule, reused rather than re-derived:
`settingsPatternMatch` (`internal/cli/settings_set.go:647`) already matches a
pattern against a concrete key. The write path uses it to find the row, keeps the concrete key in the
document it prints and the diff it shows, and the registry row supplies the layers, the default, the
merge rule and the owner. The alternative — requiring the literal `*` — costs nothing to write and
makes the command unusable by a person, which is the whole point of the ruling.

**What changes is the allowlist and not the resolver.** The wildcard loop is already bounded to rows
`settingsGenericKeys` names by name (`internal/cli/settings_set.go:624`), which is how
`stages.*.claude_account` (`:141`) is reachable and why `workflows.*` is not; the literal `*` spelling
keeps its own refusal (`:565`). So the task is to decide, row by row, which wildcard blocks the generic
path carries — the same decision `settingsGenericKeys` is for at every other row — and the resolver
needs no change at all.

### 2.2 `--add-entry` and `--remove-entry`

`settings set --add` and `--remove` already add and remove **items of a string-list key**
(`internal/cli/settings_set.go:334`, `:2106`), through `yamledit.AddListItem` and
`yamledit.RemoveListItem` (`internal/yamledit/yamledit.go:234`, `:258`). They do not
reach a **map** (`workflows.*.cache.*.key`, `providers.*.models`) or an **object list**
(`workflows.*.cache` is a sequence of mappings, `workflows.*.secrets` a sequence of
`{name, env}` — `internal/config/config.go:822`, `:828`).

**Recommendation (D1162): one new pair, `--add-entry` / `--remove-entry`, for maps and object lists.**
`--add` stays the string-list flag it is, and the new pair carries the entry's shape:

- for a **map**, `--add-entry key=value` writes one member, `--remove-entry key` removes it;
- for an **object list**, `--add-entry` takes the entry's key field and its fields, and
  `--remove-entry` takes the key field's value, both resolved by
  `yamledit.UpsertSeqItemByKey` / `RemoveSeqItemByKey`
  (`internal/yamledit/yamledit.go:294`, `:351`).

**Recommendation (D1163): where an object list has a key field, the entry is addressed by it and never
by position.** `UpsertSeqItemByKey` already refuses to rewrite the key field, and
`RemoveSeqItemByKey` removes one of a duplicate key by name rather than by index
(`internal/yamledit/yamledit_test.go:809`) — an index is a fact about the file's
order, and the file's order is not the person's intent. The **key field** of each object list is the
registry row's own convention, decided per block in the plan (a `cache` entry by `key`, a `secrets`
entry by `name`), because the registry names leaves and not blocks.

### 2.3 The dry run, the confirmation, the backup and the compare-and-swap

**Recommendation (D1166): an entry write is the same edit as any other.** It is classified by the same
`settingsTypedWrite` call (`internal/cli/settings_set.go:1934`), printed by the
same dry-run document (`internal/cli/settings_set.go:2281`), confirmed through
the same `applySettingsEdit` (`internal/cli/settings_write.go:86`), backed up
by the same `backupFile` (`internal/cli/init_repo_engine.go:78`) and refused when the file moved by
the same byte compare-and-swap (`internal/cli/settings_write.go:150`). There is
**no ETag** on this path today and this design adds none: the settings writer's guard is the re-read, and
the ETag belongs to the cloud writers (`internal/cli/budget.go:1098`, `internal/cli/project_cmd.go:450`). A second guard here
would be a second contract for the same document.

**Recommendation (D1165): the widening classification is unchanged, and the typed project name is still
demanded for a widening.** `settingsTypedWrite` decides whether an edit loosens a ceiling, removes a
floor or turns a `followup.*` key on; the agent-session fence comes first, and a widening is answered
only outside a coding agent's session (**D846**, [settings reconciliation](../settings-commands/reconciliation.md:218);
**D1107**). An entry write that adds a `secrets`
member or an `allow_data_to` value is a widening by the same rule and takes the same typed name — and, in
a managed project, is refused by the gate because a `Typed` step is never admitted (§5).

### 2.4 The settings-write document gains its members, and keeps the version it has

**Recommendation (D1164): `schemas/settings-write.schema.json` stays at version 1 and gains the entry
write's members as optional ones.** The document's version is its own contract (**D848**,
`schemas/settings-write.schema.json:20`, whose version is `1` today), and **the console pins that
number**: `SETTINGS_VIEW_DOC_VERSION = 1` (`console/src/main/settingsview.ts:42`) refuses a document at
any other version (`:181`), so a version 2 would break **every** settings edit the console makes — the
edit it draws its confirmation for and then spawns `settings set …` behind
([docs/console-settings-edit](../console-settings-edit/README.md)). An entry write's document needs
members the version-1 shape does not carry — the operation (`add-entry`, `remove-entry`, `add`,
`remove`, `set`), the entry's key field and value, and the members the entry carries — and D848's rule
is that members are **only ever added within a version**: they are added as **optional** members, none
of them required, and every version-1 member keeps its name and its meaning. **An old document that
carries none of the new members still decodes and still draws**, and this design edits no console file.

## 3. Which dedicated commands remain, and their rules

**Recommendation (D1168): a dedicated command exists only where its rules differ from the generic
writer's.** The test, stated so a later key is decided rather than argued: **the generic writer is the
answer unless the write needs a rule the generic path does not have** — a removal that needs the typed
project name and nothing stands in for it, a value the diff must never print, a check against a cloud
document before the write, or a block whose members are addressed by a key the registry does not name.
The commands below pass that test; every other key of the audit is closed by §2.

### 3.1 `fugaro rigor set` and `fugaro rigor floor` (D1169, D1170)

The registry names `rigor` and `rigor floor` as the owners of seven keys
(`internal/settings/registry.go:278`, `:285`, `:457`, `:701`), and **no `rigor`
command exists**. But the commands are **already designed**, and this design **builds** them rather than
re-designing them: `fugaro rigor set` in [docs/rigor-command](../rigor-command/README.md) (D830–D839,
D900), and `fugaro rigor floor` in the settings design (SD10,
[docs/settings-commands](../settings-commands/README.md)) — **which designed the same command this
design's G7 builds, closed as G7's duplicate on 2026-11-10**. **Recommendation: the plan's rigor task
is the one that lands them, and it takes their rules from those designs** — the rank rule (at or above
the resolved mode), **D834**'s `hotfix` refusal, **D838**'s duplicate-glob refusal.

**Recommendation (D1170): removing or lowering a `review_floor` entry takes the project's name typed at
a terminal (D846, SD10).** `confirmTypedStrict` (`internal/cli/budget.go:250`) is that
form: no flag stands in for it, and the agent-session fence comes first, so in a managed project the
removal stays agent-refused even though the gate would otherwise admit a narrowing — because a floor
removal is not a plan the gate can read (D1026).

### 3.2 `fugaro secrets rm`, and the secret policy flags. **SEC**

`fugaro secrets` has `set` and `ls` and **no `rm`** (`internal/cli/secrets.go:41`); its
`set` takes no flag for the seven policy keys the registry names it owner of —
`secret_expires`, `secret_rotation_days`, `project_secrets.*.allow_data_to`, `project_secrets.*.proxy`,
`batch.secrets`, `bitbucket_api_roots`, `mailbox.keychain_item`, `verifier_accounts`
(`internal/settings/registry.go:586`, `:663`, `:703`).

**Recommendation (D1171): `fugaro secrets rm NAME` deletes the Secret Manager version and the config
entry, and the policy flags are added to the family as the settings write path's own rules cannot carry
them.** The secret **value** is never a setting and never a diff (§5, and
[managed spec](../managed-agent-converge/spec.md) §3.2): `rm` and the flags write the
**policy**, which the generic writer could reach but whose `allow_data_to`/`proxy` members are a widening
the gate must judge. `rm` is **never admitted by the managed gate**: a removal of a secret is a value
no plan shows (§5).

### 3.3 `fugaro accounts rm`, and `allow_data_to` (D1172)

`fugaro accounts` has `ls`, `add` and `clear` and **no `rm`**
(`internal/cli/accounts.go:24`, `internal/cli/accounts_add.go:41`).
`clear` writes a project-DB mark and no config. The registry names `accounts` the owner of
`claude_accounts.*.allow_data_to` (`internal/settings/registry.go:646`), which `add`
writes and **nothing can remove**.

**Recommendation: `fugaro accounts rm NAME` removes the account definition and its allow-list entry, and
is admitted by the managed gate only when no profile and no repository still references it — and
never from a coding agent's session, where no read of those referrers is evidence** (§5;
[managed spec](../managed-agent-converge/spec.md) §4.2). `add` with a widening `allow_data_to` is a
widening (D868) and stays refused in a coding agent's session.

### 3.4 `project`'s job profiles and the `repos.*` fields (D1173)

`fugaro project repos` has `add`, `ls` and `rm` (`internal/cli/project_cmd.go:65`);
nothing edits `job_profiles.*` (7 keys, `internal/settings/registry.go:666`) or a
`repos.*` field other than by enrolling a repository (`repos.*.base_branch`, `.provider`, `.vertex`,
`.workflows`, `.github_app_id`, `internal/settings/registry.go:720`).

**Recommendation: the generic writer takes the `repos.*` scalars and lists** (they are a map of scalars,
which §2 reaches), **and `fugaro project repos set` is added for the two facts a bare scalar cannot
express** — a job profile's block and a repository's `workflows` selection, which are object lists
addressed by name. The alternative — a `fugaro project job` family — is a second command group for keys
the generic writer already reaches; the design refuses it and says so in the plan.

### 3.5 `fugaro image add --image` (prebuilt) (D1174)

`fugaro image add <name>` writes only a Dockerfile or inline source
(`internal/cli/image_catalog.go:295`): it has **no `--image` flag**, so a
**prebuilt** catalog entry — a `config.SourceImage` (`internal/config/catalog.go:69`)
— can be created only by a hand edit, even though the selection and the run already consume it.

**Recommendation: `fugaro image add` gains `--image REF`**, which writes a prebuilt source, exactly as
`--dockerfile` writes a built one. The refusal a repository that also names a catalog entry gets
(**D1155**) is unchanged, and the entry is written through the same `image_edit` path `add` uses.

### 3.6 The project layer file, with publish integrated (D1175, D1176)

The project layer file (`internal/localcfg/localcfg.go:1155`) is today edited by hand
and published by a second command. `fugaro config publish`
(`internal/cli/config_publish.go:27`) reads it, refuses a reserved key, records
the generation (`internal/cli/config_publish.go:255`) and writes the object.

**Recommendation (D1175): every layer entry is a managed entry with a writer** — `profiles.*` (36),
`defaults.*` (agent, git, rigor) and `ab.*` (5), the reconciliation's own list: the layer's
`claude_models` is not one of them, because that key is `fugaro models`' own
(`internal/settings/registry.go:523`). They are reached by the generic writer's §2 mechanism. The
layer's rows already exist in the registry
(`internal/settings/registry.go:423`), so the change is the allowlist and the entry
mechanism, not a new registry. **Which of them the generic path writes today is the owner column's
answer and not this list's**: `fugaro models` owns the five `ab.*` leaves and `defaults.agent`'s
`model`, `models.*`, `crafts.*.model`, `levels.*` and `recipe`
(`internal/settings/registry.go:530`, `:644`), and the family refusal is asked before the allowlist
(`internal/cli/settings_set.go:229`), so those are refused until D1178's owner rename hands them
over — the `ab` **block** is written now, through §2's entry mechanism, whose row the generic path
builds itself.

**Recommendation (D1176): the edit's own next step publishes.** `fugaro settings set --layer project`
already ends with `next: fugaro update` (`internal/cli/settings_set.go:2329`); the
HARD RULE is that `update` publishes the layer, not that a person runs `fugaro config publish` after it.
`fugaro config publish` therefore **stays** as the operator's own door (and is the door the agent runs
under the gate, [managed spec](../managed-agent-converge/spec.md) §4.2), but no *edit* here requires it:
the edit and the publish are one run's, and the plan names the task that makes `update`'s Layer stage
publish a file every writer here has just written (D831's own task, inherited).

### 3.7 A repository's `workflows.*`, and what `setup` and `config init` write (D1177)

A repository's `fugaro.yaml` `workflows.*` block (37 registry keys,
`internal/config/config.go:572`) has **no writer**: `fugaro config init` writes a
minimal file (`internal/cli/config_init.go:84`) and the setup skill writes the rest
**with the user**, in the user's own agent session (`plugin/skills/setup/SKILL.md:13`).

**Recommendation: `fugaro workflow add NAME` creates a workflow block, `settings set` with a concrete key
(§2.1) sets its scalars and lists, `--add-entry`/`--remove-entry` (§2.2) set its maps and object lists,
and `fugaro workflow rm NAME` removes the block.** `config init`'s minimal file stays minimal — it is the
file a repository is *anchored* with, not the file a workflow is *defined* in — and `setup` writes what
it writes today. The refusal of an executable-key change without the owner's flag (`image.apt`,
`image.setup`, `commands.*`, `internal/cli/config_publish.go:309`) applies to a
workflow edit exactly as it applies to a layer publish.

## 4. The registry's owner column

**Recommendation (D1178): every non-writable key names a command that exists, or a sentence saying
`setup` or `update` owns it.** The column is rendered by the settings read
(`internal/cli/settings_read.go:388`) as `settingsFamilyCommands[row.Owner]`
(`internal/cli/settings_set.go:48`), and that map is missing `setup`, `update` and `config` — so the rows
those families own, and every row whose owner is the default, print an empty owner today. The fix has
three parts:

- **The rule.** A key the allowlist carries is `settings set`'s and its row says so; every other key
  names a command that exists, or a sentence naming `fugaro setup` or `fugaro update` rather than a
  command that would be read as an editor.
- **The mechanism is the read's own table, not the write's map.** `settingsFamilyCommands` is asked a
  second question too — it is what refuses a write and points the key at its family
  (`internal/cli/settings_set.go:596`) — so a family cannot simply be added to it: `config` owns
  `max_parallel` (`internal/settings/registry.go:579`) and `setup` owns `update_check` (`:585`), and both
  are keys the generic path writes today, so an entry for either family would refuse two keys `settings
  set` writes.
- **Every key that changes owner is listed**, in the plan's own table (§ plan, G12), so the change is
  reviewable as a diff of names and nothing else.

**Recommendation (D1179): the four budget keys stay the generic writer's, and the allowlist gains the
two it refuses.** `budget.mode`, `budget.per_day_usd`, `budget.per_run_usd` and `budget.allowed_models`
are a repository's own tightening of a ceiling (`internal/config/scope.go:91`, four `InRepo` rows): two
of them are already in `settingsGenericKeys` (`internal/cli/settings_set.go:117`) and the other two are
**added to it**, which is the whole of what F13 needs — today they default to the owner `settings set`
(`internal/settings/registry.go:336`) while the allowlist refuses them on purpose
(`internal/cli/settings_set.go:100`). `fugaro budget set` keeps writing the budget **database**'s caps
under its ETag-guarded write (`internal/cli/budget.go:923`) and owns no registry row. `compute_prices.*`
(`internal/settings/registry.go:614`) becomes a generic-writer entry (D1162) as well: it is a deliberate
local override with its own validation (`internal/localcfg/localcfg.go:119`) that no run's ceiling turns
on. **No key's meaning changes** — only the command the column names — so this is a rename of the owner
and never a re-meaning of a key.

## 5. The managed gate's rows

**Recommendation (D1180): every new command gets a row in the managed gate's set, and the rows follow
D1026.** In a managed project
([managed spec](../managed-agent-converge/spec.md) §3.1), the gate admits a command whose whole effect
is visible in a document it produces before it writes; the rows are:

| New command or operation | What the managed gate admits | Refused, and who refuses it |
| --- | --- | --- |
| `settings set\|unset` with a **concrete** key (§2.1) | Admitted for a key the registry knows at a scope inside the project, where the value lowers no floor and widens no ceiling — **including `budget.mode` and `budget.per_day_usd`**, which D1179 gives the generic path | A widening that takes the typed project name — **D1026**, a `Typed` step is never admitted |
| `settings set\|unset` with `--add-entry` / `--remove-entry` (§2.2) | Admitted when the entry adds no `allow_data_to` member and no `secrets` member | A `secrets` entry and an `allow_data_to` widening: refused by the widening rule, not by the gate's plan (**D1165**), and the typed project name that widening takes is a `Typed` step (**D1026**, **D846**) |
| `fugaro workflow add\|rm` (§3.7) | Admitted as a `--layer repo` write, the one document an agent session may write today | An executable-key change (`image.apt`, `image.setup`, `commands.*`) without the owner's flag (**D1177**), and a block the gate cannot read as a plan (**D1026**) |
| `settings set --layer project` (§3.6) | Admitted for a `layer.templates.*` entry, for a `layer.defaults.*` leaf the allowlist carries, and for the `layer.ab` block's entries through §2's own entry write | `layer.claude_models`, and every leaf `fugaro models` owns — `layer.ab.*`, and `layer.defaults.agent`'s `model`, `models.*`, `crafts.*.model`, `levels.*` and `recipe` — which stay that family's until D1178's owner rename (**D1178**); also a reserved key, and any entry that widens a ceiling or lowers a floor — the typed name (**D1175**, **D1026**) |
| `fugaro rigor set` (§3.1) | Admitted for a mode at or above the resolved mode | `hotfix` (**D834**), a duplicate glob (**D838**), and a floor **lowered or removed** — the typed name, **D1026** |
| `fugaro rigor floor` (§3.1) | Admitted for an entry the rank rule admits: a floor added, or one raised | A removal or a lowering, which takes the project's name typed at a terminal with nothing standing in for it (**D1170**, **D846**), and a `Typed` step is never admitted (**D1026**) |
| `fugaro secrets rm`, the secret policy flags (§3.2) | **Nothing** — a secret's removal and its policy are values no plan shows | The whole family: refused in a session, gate or not (**D1171**) |
| `fugaro accounts rm` (§3.3) | **Nothing** — a session's referrer check answers itself, so the removal is refused whatever it finds | Any token entry at all, and `allow_data_to` widened (**D1172**, **D868**) |
| `fugaro project repos set` (§3.4) | Admitted within the plan's caps, on the rules the layer write of §3.6 and the entry write of §2 already carry | A reserved key, an executable-key change, and an IAM widening (**D1173**, **D1026**) |
| `fugaro image add --image` (§3.5) | Admitted as a catalog entry with a prebuilt source, the same write `--dockerfile` makes | A repository that also names a catalog entry (**D1155**), and an IAM widening (**D1026**) |

**Recommendation (D1181): the agent-session refusal stays everywhere outside the gate.** No task here
removes a refusal in a coding agent's session; a command is runnable by an agent only when
`internal/initflow`'s `CanConfirmManaged` (`internal/initflow/stage.go:580`) returns true
under the mark, and the mark's write path is the owner's alone
([managed reconciliation](../managed-agent-converge/reconciliation.md) F4).

## 6. What stays a setup/update-owned installation fact

**Recommendation (D1182): the installation's facts are never hand-edited and never managed by a command
here.** About seventy-five keys are `setup`'s and `update`'s — `endpoints.*` (22),
`terraform.*`, `batch.*`, `build.*`, `model_routing.*` (6), `gcp_project`, `region`, `runs_bucket`, `registry`,
`policy_generation`, `layer_generation`
(`internal/settings/registry.go:547`, `:590`, `:600`, `:604`, `:678`, `:564`). They
are not a person's edit; they are the output of the converge.

The **owner table** is these rows: every key the two doors own that **no writer carries today** — the
generic path's allowlist refuses it, no family in `settingsFamilyCommands` owns it, and no task here
gives it a command — with the converge flag that changes it when the two doors have one:

| Installation fact | The converge flag that writes it |
| --- | --- |
| `backend` | — |
| `base_images` | `--base-image` |
| `batch.boot_image` | — |
| `batch.image` | — |
| `batch.machine_type` | — |
| `batch.network` | — |
| `batch.opt_in` | — |
| `batch.service_account` | — |
| `batch.socket_gid` | — |
| `batch.subnetwork` | — |
| `batch.task_timeout` | — |
| `bucket_url` | `--runs-bucket` |
| `budget_pending.amount` | — |
| `budget_pending.currency` | — |
| `budget_pending.currency_chosen` | — |
| `build.machine_type` | — |
| `build.region` | — |
| `build.service_account` | — |
| `compute_prices.*.gib_second_usd` | — |
| `compute_prices.*.vcpu_second_usd` | — |
| `credentials_service.repo_claim_deployed_at` | — |
| `credentials_service.url` | — |
| `endpoints.api_keys` | — |
| `endpoints.artifact_registry` | — |
| `endpoints.batch` | — |
| `endpoints.cloud_asset` | — |
| `endpoints.cloud_billing` | — |
| `endpoints.cloud_build` | — |
| `endpoints.cloud_scheduler` | — |
| `endpoints.compute` | — |
| `endpoints.firebase_database` | — |
| `endpoints.firebase_management` | — |
| `endpoints.firebase_rules` | — |
| `endpoints.firestore` | — |
| `endpoints.iam` | — |
| `endpoints.iam_credentials` | — |
| `endpoints.identity_toolkit` | — |
| `endpoints.logging` | — |
| `endpoints.no_auth` | — |
| `endpoints.resource_manager` | — |
| `endpoints.run` | — |
| `endpoints.secret_manager` | — |
| `endpoints.service_usage` | — |
| `endpoints.storage` | — |
| `exclude_repos` | — |
| `image_source` | `--image-source` |
| `images.retention_days` | — |
| `intake.url` | — |
| `layer_generation` | — |
| `local.gcp_project` | `--gcp-project` |
| `local.version` | — |
| `locations.firestore` | — |
| `locations.log_bucket` | — |
| `locations.rtdb` | — |
| `locations.secrets` | — |
| `log_view` | — |
| `model_routing.*.chain.*.admit` | — |
| `model_routing.*.chain.*.kind` | — |
| `model_routing.*.chain.*.model` | — |
| `model_routing.*.chain.*.pool` | — |
| `model_routing.*.chain.*.provider` | — |
| `model_routing.*.match` | — |
| `name` | `--name` |
| `orchestrator_daemon` | — |
| `policy_generation` | — |
| `project_config_generation` | — |
| `region` | `--region` |
| `registry` | — |
| `registry_host` | — |
| `rigor_pending` | — |
| `runs_bucket` | `--runs-bucket` |
| `scheduler_region` | `--scheduler-region` |
| `setup_pending` | — |
| `terraform.admins` | `--admin` |
| `terraform.alert_email` | `--alert-email` |
| `terraform.budget_admins` | `--budget-admin` |
| `terraform.budget_backend` | `--firebase-project` |
| `terraform.coordinator` | `--coordinator` |
| `terraform.no_log_isolation` | `--no-log-isolation` |
| `terraform.operators` | `--operator` |
| `terraform.registry_cleanup` | `--registry-cleanup` |
| `terraform.state_bucket` | `--state-bucket` |
| `user` | — |
| `workflow_images` | — |

- **A fact with no flag today waits for a flag rather than for an editor.** The `—` cells are not an
  invitation: the answer to "I want this to be different" is a **new flag on `fugaro setup` or
  `fugaro update`**, following the same local file the converge reads, and never a hand edit of a file
  the next `update` overwrites — which is the state this design removes. The rows with a flag are the
  change a person makes today, and they are the shape every other row takes when it is asked for.
- **Two rows here are D1179's, and the plan carries its half of that decision in no task at all.**
  `compute_prices.*.gib_second_usd` and `compute_prices.*.vcpu_second_usd` become the generic writer's
  entries (§2, D1162) under D1179, so the allowlist gains them and this table loses both rows in the same
  change: until then the tree has no writer for them at all, which is exactly what a row here says. **That
  change has no task**, and the two rows are the record of it: the plan gives D1179's allowlist half to
  **G0**, which landed without these two, and **G12**'s own section disclaims them as G0's
  (§ plan, G12). A decision the plan does not assign is reported and not decided here —
  the rows stay, the gap is named, and whichever task the owner gives these two keys drops both rows and
  this bullet in the same sweep.
- **Two of them look like deliberate choices with no command today** — `terraform.alert_email`
  (`internal/settings/registry.go:605`) and `batch.machine_type` (`internal/settings/registry.go:591`).
  The converge already takes `--alert-email` (`internal/cli/init.go:338`) and the batch machine is the
  design's own default, so the first is the row's flag and the second stays the converge's own value
  until somebody needs it changed.
- **A key the generic writer carries is not an installation fact**, whatever its owner column says:
  `commit_name`, `commit_email` and `update_check` are `setup`'s by owner and `settings set`'s by the
  allowlist (D1179), so no row here names them. R1 of docs/config-ownership/ added two more of the same
  shape: `layer.jobs.catalog_check.paused` and `layer.jobs.reports.paused` were this table's rows with
  the owner `update`, and D2603 hands the two switches to the generic path — `settings set` owns and
  writes them, so both rows left the table in the same change, which is what the predicate behind this
  table asks for.

## 7. What this design is not

- **It is not a compatibility or skew design.** There are no production users; a shape that must change
  changes directly. The settings-write document is the one shape that carries a version, because the
  console reads it (D848), and it **keeps that version** while its members grow as optional ones
  (D1164).
- **It does not re-open the managed gate's decisions.** D1011–D1026 are cited; a new command gets a row
  (§5) and no decision there is rewritten.
- **It does not give the console an edit of its own.** The console keeps spawning `settings set|unset`
  behind its own dialog, unchanged (D1164).
- **It does not make a secret's value a setting.** `secrets set` keeps its hidden prompt, and no diff
  ever prints a secret (D1171).
- **It does not settle which key field each object list is addressed by** in prose: the registry names
  leaves, so the plan's G-tasks decide each block's key field and pin it with a test.
