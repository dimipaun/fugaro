# Spec: merge-judge gets its own slot

Owner: Dimi Paun, 2026-12-19.

Problem: an engine's (and a project's) merge-judge craft must equal the coder's model (D4131, config.CraftMergeJudge), because the judge stage has no stage role of its own — config.StageRole knows no merge_judge case, it runs the coder's role slot, and the gateway's route, access and the ladder's grade are the coder's.

Owner: any craft must be able to take any model.

Goal: give the merge judge its own stage role end to end (config.StageRole, gateway route/pricing/access, ladder grade, pool membership check F23/poolMember, budget accounting), so crafts.merge-judge and defaults.engines.*.crafts.merge-judge may name any catalog model with its own access (inheriting the coder's when unset, as today). Drop the equality check in config.ValidateEngines and any project-layer equivalent. fugaro update must converge an installation with no operator step; a run in flight under the previous release keeps working.

Out of scope: changing what the judge decides or when it runs.
