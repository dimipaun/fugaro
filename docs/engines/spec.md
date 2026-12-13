# Fugaro Engines — Spec

**Status:** Draft, December 2026
**Related:** Rigor levels spec, Recipes (workflows), Cost tracking

## 1. Summary

Fugaro jobs today vary along one axis: **rigor** (POC, Startup, Pro, Critical, Hotfix), which sets how strictly work is scrutinised and how many times the loop runs.

This spec adds a second, independent axis: the **engine**. An engine is a named binding of concrete models to the roles of a recipe. It answers "how much horsepower do we throw at this?", where rigor answers "how hard do we scrutinise it?".

A job therefore runs as *rigor × engine*, for example "Startup rigor on a V8".

## 2. Concepts

| Concept | Defines | Example |
|---|---|---|
| **Recipe** (`workflow` in code) | The shape of the loop: which roles exist and in what order | coder → first reviewer → senior reviewer → security reviewer |
| **Rigor** | Persona and strictness of each role, number of loop passes | Startup: ship fast, document deferred debt, ~2 passes |
| **Engine** | Which model fills each role | V8: Sonnet / Sonnet / Opus / Opus |

The three stay orthogonal. A recipe never names models, rigor never names models, and an engine never changes loop count or persona. Credentials remain tied to models (how a model reaches its provider), never to engines or jobs, in line with the orthogonality principle.

## 3. Engine definition

An engine maps role names to models. Roles come from the recipe; an engine must supply a model for every role the chosen recipe declares, or the job is rejected at launch with a clear error.

```yaml
engines:
  V6:
    description: Cheap and cheerful. Default for routine work.
    roles:
      coder: deepseek
      first_reviewer: deepseek
      senior_reviewer: opus
      security_reviewer: opus

  V8:
    description: Stronger coder and first review.
    roles:
      coder: sonnet
      first_reviewer: sonnet
      senior_reviewer: opus
      security_reviewer: opus

  V12:
    description: Heavyweight. For hard or high-stakes problems.
    roles:
      coder: opus
      first_reviewer: opus
      senior_reviewer: fable
      security_reviewer: fable
```

Model names (`deepseek`, `sonnet`, `opus`, `fable`) refer to model entries already defined in project config, which carry the concrete model ID and credential reference.

### 3.1 Variants

An engine may extend another and override individual roles, so people don't redefine whole lineups:

```yaml
  V8-secure:
    extends: V8
    roles:
      security_reviewer: fable
```

Single-level `extends` only; chains are rejected to keep resolution obvious.

### 3.2 Naming

The axis is called **engine**. Levels use engine sizes (V6, V8, V12) by convention, but projects may name engines freely. The ladder order used for escalation (section 5) is declared explicitly, not inferred from names.

## 4. Where engines are defined and how one is chosen

Engines are defined **at the project level**, in the project Fugaro YAML, so every repo shares the same catalog.

Selection follows the same precedence as rigor:

1. Project default engine (if unspecified, the first rung of the ladder)
2. Project-level override per area
3. Project-level override per repo (repo beats area)
4. Repo's Fugaro YAML
5. Per-task override at launch (e.g. `--engine V12`)

```yaml
engine_defaults:
  default: V6
  ladder: [V6, V8, V12]
  ceiling: V8          # highest rung auto-escalation may reach
  overrides:
    areas:
      payments: V8
    repos:
      card-processor: V12
```

## 5. Auto-escalation on retry

Many jobs end as a draft rather than landing. When a follow-up run is started for the same task, Fugaro shifts the engine up one rung.

Rules:

- **Only the engine escalates. Rigor never changes.** Raising rigor on a stuck job adds scrutiny to work that's already failing to converge and makes the problem worse.
- Escalation moves one rung up the project's `ladder` per follow-up run.
- Escalation stops at the project's `ceiling`. A run that ends in a draft at the ceiling does not retry further; the task is flagged for a human with a short summary of what each run tried and why it stopped.
- A per-task override may start higher or set a lower ceiling, but may not exceed the project ceiling without an explicit `--allow-above-ceiling` flag.
- The escalated run receives the previous run's draft branch, review findings and stop reason as context, so the stronger engine starts from what went wrong instead of from scratch.
- Escalation can be disabled per project, area, repo or task (`auto_escalate: false`).

Example: a task launched on V6 ends in a draft → follow-up runs on V8 → ends in a draft again → with ceiling V8, it stops and is flagged.

## 6. Cost visibility

Every run records its engine, and cost is reported per engine, per role.

Reports should show:

- Cost per run, broken down by engine and role
- Per task: total cost across all runs, including escalations, and which rung finally landed it
- Per project, area, repo and user: spend by engine over time
- Effectiveness: share of tasks landed on the first rung vs after escalation, and average total cost per landed task for each starting engine

This answers whether starting on V6 really saves money once escalations are counted, and surfaces people consistently launching on an engine that's heavier (or lighter) than their work needs. Engine becomes one more dimension in the existing cost tracker.

## 7. Launch and display

- CLI: `fugaro run --engine V8`, `fugaro engines list` (shows catalog, ladder, ceiling, and the effective engine for the current repo)
- Job status, PRs and logs show both axes, e.g. `Startup · V8 (escalated from V6)`
- Console and dashboard filter by engine

## 8. Open questions

- Should escalation also be available manually for a running job, mid-loop, or only between runs?
- Should a project be able to require approval before escalating to the top rung?
- Do we want per-engine spend budgets, or is reporting enough to start with?
