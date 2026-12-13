# `engine` on the wire

**Task:** `task.json`'s `engine` (`task.Spec.Engine`). **Run record:** `result.json`'s `engine`
(`runstore.Record.Engine`, `runstore.EngineRecord`). Built by task B2 of
[implementation-plan.md](implementation-plan.md); the decisions it restates are
[reconciliation.md](reconciliation.md) D4126, D4130, D4131 and D4132.

An engine is a named set of models, one per craft. A name is all that crosses these two documents: the
models are the project layer's and reach a run only through the published policy node.

## The task's `engine`

- **A name, never a model.** 1 to 32 characters of `[A-Za-z0-9-]` — `task.EngineNameRE`, and the
  `engine` pattern in `schemas/task.schema.json`. A model ID carries `/` or `.` and is refused by the
  pattern; a value outside it is refused where the task is written and again where it is read
  (`task.Spec.Validate`). The pattern is a shape rule and no more: a credential reference has the same
  shape — a Claude account name such as `acme-review` passes it — so what keeps a credential out is not
  this rule but the catalog lookup: a name the published node's `defaults.engines` does not hold is
  refused at launch (D4130).
- **No models travel here.** The catalog is the project layer's (`defaults.engines`), published on the
  policy node. The runner reads the models from that node and never from the layer the task carries, so
  an edited local file cannot put models into a run (D4130).
- **Absent means none.** `omitempty`: a launch that names no engine writes no key, and the run resolves
  the project's own choice exactly as it did before the field existed. Such a spec is byte-identical to
  what the previous release wrote.

A reader may rely on: a present name was checked against the published node by the launcher — but the
check is not the reader's. The runner resolves the name again from the node and refuses an unknown one
(D4130). A reader outside a run must not resolve the name to models itself.

## The run record's `engine`

`runstore.Record.Engine` is what a run resolved and ran, a block:

```json
"engine": { "name": "V8", "from": "repo", "area": "" }
```

- `name`: the engine's name — the task's own name, or the project's answer when the task named none. It
  is opaque apart from its shape: no order, rank or model is read out of it. A reader must not assume the
  catalog still holds it, since an engine removed after the run is not the record's business.
- `from`: the rank the resolution came from — `default`, `project`, `area`, `repo`, `request` or
  `carried` (`internal/engine`'s six sources, D4124, D4129). It says where the name came from, never a
  model.
- `area`: the area whose rule decided the name when `from` is `area`; empty otherwise.

Absent means the run resolved no engine — a project with no catalog, or no engine in effect — and ran
exactly as before. `runstore.Summary`'s `engine` and `runview.Row`'s engine carry the **name alone**, for
`runs ls` and the console; a reader of either shows `-` or blank when it is absent and never infers one.

## What a reader may rely on

- **The field is new everywhere.** No existing field changed meaning, and `engine` is a new top-level key
  in the task and a new block in the run record: a reader that decodes the record leniently skips a key it
  does not know ("Independent components ignore what they do not know").
- **The task is decoded strictly.** `task.Parse` disallows unknown fields, so a runner older than this
  field refuses the whole task rather than running it without the engine. That is why the runner upgrades
  itself to the launcher's release before it reads the task (D4134): the field never has to reach a runner
  that would refuse it.
