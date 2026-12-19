# Spec: grades pick an engine instead of writing models

Owner: Dimi Paun, 2026-12-19. From issue #5987.

A model grade should pick an engine instead of writing models itself. Today applyGrade (internal/runner/routing.go) writes the coder slot and the merge judge's access by hand; that moves L1 by accident when L1 names no model, never moves L2 or L3, and sits as its own rung above the engine in the precedence list (D1660, D4125).

With a grade naming an engine, the grade becomes "which engine for this pass": one mechanism, and the project decides per grade which crafts get stronger.

Questions for the spec:

1. Overlay: the grade's engine applies only the crafts it names on top of the run's resolved engine; extends is fixed and one level deep, so it can't express that today.
2. Credentials: a grade is a model and a credential chosen together (D2039, policy.Grade.Access); engines carry no credential (D4131); can routing serve a grade's credential, or do grades keep one?
3. Migration: fugaro update converts published grade tables to engines in place, with runs in flight safe.
4. Ladder: escalation.r2_coder and rung launches (step.Grade) keep naming grades, which now point to engines.

Related: #5986 (merge-judge slot; its rule that the grade beats the judge craft must hold or be restated). The owner wants this settled before landing #5986.
