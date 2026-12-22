# `fugaro update`: a summary that is true, and a required CLI that is raised

Owner: Dimi Paun. Written 2026-12-22 from the owner's questions about two 0.46.0 updates ("let's create a spec for both issues").

## What the owner saw

Project `fugaro`:

```
fugaro update 0.46.0 · fugaro (fugaro-dev) · 19m05s
  Infrastructure        5 resources, locations
  Images                base image, 3 catalog images
  Credentials & policy  policy migrated to version 15, 3 resources
  Repositories          Onboarding the repositories, 3 on new base
  This machine          installed 0.46.0
  34 steps unchanged
```

Project `sandbox`, the same day: `Credentials & policy  policy migrated to version 15, 3 resources, named the values a release left`.

The owner asked what "locations", "base image", "Onboarding the repositories" and "named the values a release left" mean, and what value they bring.

## Issue 1: the summary says things that are not so, and hides what the owner must do

1. **False changes.** "locations" and "Onboarding the repositories" appear on every update, also when nothing changed.
2. **A hidden to-do.** "named the values a release left" stood for: `dimipaun/fugaro-rehearsal: needs you: fugaro.yaml is version 1: write version: 2, commands as lists`. The step changed nothing, and the owner was never told to act.
3. **Vague words.** "5 resources", "base image", "3 on new base" and "installed 0.46.0" do not say what changed.

### Asked for

- A group names only what this run changed.
- Work left for a person is in the Next list, naming the repository and the edit.
- Each phrase says what changed, with the version where there is one:

```
  Infrastructure        5 cloud resources updated
  Images                base 0.45.1 → 0.46.0, 3 catalog images rebuilt
  Credentials & policy  policy migrated to version 15, credentials service updated
  This machine          plugin 0.46.0
```

## Issue 2: the required CLI is silently not raised

Both updates left the project's required CLI at 0.45.1. The only trace is in the log:

```
the required CLI was not raised: the release lookup failed: checking whether fugaro 0.46.0 is a published release: the releases API answered 403
```

The summary counted the step as unchanged. `fugaro update` is the whole upgrade, so one run should raise it.

### Asked for

- The check still gets its answer when GitHub's API refuses it.
- When it cannot, the summary says so and says when to run the update again.
- A version that is not a published release is still never required.
