# Spec: effort per craft

Owner: Dimi Paun, 2026-12-20.

Problem: an engine names a model per craft but not the reasoning effort it runs at. Effort exists only per review level (agent.levels.l1/l2/l3.effort, and the project layer's defaults.agent.levels.*.effort), applies to every engine alike, and the coder has none. So "opus coder at high in v8, medium in v12" cannot be said.

Goal: a craft carries an optional `effort` next to `model` and `access`, in fugaro.yaml's agent.crafts, the project layer's crafts and defaults.engines.*.crafts. Values are config.Efforts (low, medium, high, xhigh, max); unset means the model's own default.

- Every craft takes it, the coder included (implement and fix stages), and the merge judge.
- Inheritance follows craftParent, field by field, as model and access do.
- `fugaro engines set` takes it per craft (syntax settled in reconciliation).
- The stage's effort reaches Claude Code through agent.EffortVars as today; a provider-served stage still gets none, and validation refuses an effort on a craft whose resolved model is a provider's rather than letting it look applied.
- Layer merge treats a craft's effort as agent.levels.*.effort is treated today (internal/config/tighten.go).
- The run record shows the effort each stage ran at (adding fields only).

Owner: retire agent.levels.lN.effort (and defaults.agent.levels.*.effort); effort lives only on crafts. `fugaro update` moves a published or local level value into the matching craft (l1 → review, l2 → senior-review, l3 → security-review) in place, with no operator step.

fugaro update converges an installation with no operator step; a run in flight under the previous release keeps the effort it started with.

Out of scope: effort for the background model; what each effort level costs or changes in a stage's prompts.
