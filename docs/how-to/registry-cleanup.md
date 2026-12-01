# Registry cleanup

Artifact Registry cleanup deletes old image versions from `fugaro-base` and from each repository's registry, so the storage they cost stops growing. Every installation starts with it in **dry run**: the registry logs what it would delete and deletes nothing.

## Audit the dry run first

A day or more after the first images exist, read the log the dry run wrote for `fugaro-base` and for each repository's registry — check 17 of [gcp-live-checklist.md](../gcp-live-checklist.md) is the live form of this. It must never list a version tagged `latest`, or `dev-` in `fugaro-base`. If one appears, stop: the keep rules are wrong, and it is a bug to report.

## Turn it on

**Per installation, and every repository in the same run:**

```bash
fugaro update --registry-cleanup on          # fugaro-base takes the flag; each repository copies the setting
```

The repository step copies the installation's `registry_cleanup_dry_run` output into each repository's registry, so the repositories take no flag of their own. Both the repositories' registries and `fugaro-base` end with the dry run off.

**The change is not remembered on this machine.** The flag falls back to `terraform.registry_cleanup` in the local config, and the only path that writes that line is a machine adopting an existing installation ([teammates.md](teammates.md)), so a later `fugaro setup` or `fugaro update` without the flag plans the dry run back — and warns that it does. Pass `--registry-cleanup on` (or `off`) every time.

## What it deletes, and what it never does

Keep rules always win over delete rules: a version tagged `latest` (and `dev-` in `fugaro-base`) and the newest three are never deleted. What the delete rules reach is untagged versions older than 14 days and, in a repository's registry, versions tagged `candidate-` older than 2 days. Cost: none; it lowers registry storage.

## Off again

**Per installation:** `fugaro update --registry-cleanup dry-run` puts the dry run back, and `fugaro update --registry-cleanup off` removes the cleanup policies altogether. `fugaro update --forget` turns both off as part of a rollback ([offboarding.md](offboarding.md)).
