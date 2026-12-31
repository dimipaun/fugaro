# The commit scan ignores what is already public (#7548)

**Why.** Before a checkpoint push, a run scans its new commits for the values it redacts. A registry username stored as a secret, `fugaro`, matches the author of every commit, so checkpoints stop, `publish_at: on_request` is refused and a pause fails. Finalize never scans: it pushes the same commits anyway.

**Goal.** A value that is already public never stops a push. A new one still does.

**Not goals.** Any change to `secrets set`; a check when a run starts; `[REDACTED]` in logs and pull requests (#7549 is the answer for a value that is not secret).

## Approaches

- **A. Leave Fugaro's own identity and trailers out of the scan.** Needs exact parsing, and a diff that touches `fugaro.yaml` still matches.
- **B. Ignore values found in Fugaro's own commit text.** Small, but `maven` in a touched file or path still stops a run.
- **C. B, plus values already in the commit the run was cut from (picked by the owner, 2026-12-30).** Pushing cannot leak what the repository already holds.

## Behavior

1. **No hit:** nothing changes, and nothing extra runs.
2. **A hit:** the scan drops each redacted form that is in the run's commit identity, launcher author, trailers or branch name, or in a file or file path of the start commit. It scans again with the rest. A second hit stops the push as today.
3. **By form, not by secret.** In a stored `.netrc`, a public username line is ignored and the password line still matches. A form that spans lines is not looked up in the start commit.
4. **The start commit is the full SHA read at bootstrap** (a follow-up's: where it started). Without one, only Fugaro's own text is ignored.
5. **Fails closed.** If the lookup fails, the first hit stands.
6. **Secrets never reach a command line.** They go to `git grep` on stdin.
7. **The warning names the variable** when it is known: `the new commits hold the value of REGISTRY_USERNAME`. Otherwise the wording stays. It never holds the value.
8. **Same rule everywhere:** checkpoints, early publishing, pauses and the saved work bundle.

**Accepted risk.** A real secret already committed to the repository no longer stops a checkpoint or the bundle, and the runs bucket may have other readers than the repository.

## Left to the builder

Helper names inside the runner, and the bound on the lookup's time.
