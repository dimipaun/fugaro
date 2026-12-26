# accounts add: a teammate with no local config cannot store their own token (no shared-config fallback)

Issue #6668, filed by paulkore on 2026-12-24; its body below is as filed, unchanged.

**Blocks onboarding a teammate: they cannot store their own Claude token.**

## What happens

A teammate set up as `docs/how-to/teammates.md` describes (operator role, `gcloud auth application-default login`, a checkout whose `fugaro.yaml` has `gcp_project:`, no local config) runs, in the checkout:

```
fugaro accounts add <name> --claude
```

It selects the project through `settingsSelection` (`internal/cli/settings_set.go`), whose `localcfg.SelectInput` sets no `Shared` hook, no `Checkout` and no `GCPProject`. With no local project config, `localcfg.Select` refuses ("no project config; see `fugaro setup --config-only`"), so the command never reaches the intake. `accounts add` has no `--project` or `--gcp-project` flag either. Found by reading the code on 0.48.0, not yet seen on a teammate's machine.

`fugaro run`, `runs ls` and `doctor` in the same checkout fall back to the shared config through the checkout's `gcp_project:` line.

## Why it matters

The personal path writes no config and stores the token through the intake with the caller's own ID token, so it needs nothing an operator lacks. Without a personal pool a teammate's runs have no source of their own, so this is the one step a new teammate cannot skip. The only way around it is to write an admin-style local config on their machine (`fugaro setup --config-only`, or `fugaro update --gcp-project`), which a teammate should not need.

## Expected

On the personal path (no `--shared`), `accounts add` selects the project the way `fugaro run` does: the checkout's `gcp_project:` and the shared config. The same likely holds for the other personal commands that go through `settingsSelection` (`accounts pool add|rm|ls`, `accounts pool designate`).

