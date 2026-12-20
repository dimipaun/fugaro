# Skills and plugins in cloud runs: contract (C1)

What the publisher (S1), the launch (S2), the runner (S4) and the read-only guard (G1, G2) may rely on. Code: `internal/skillset`, `task.Spec.Skills`, `task.Spec.WriteReadonly`.

## The store

- `fugaro/skills/objects/<sha256>` (`skillset.ObjectKey`): a file's bytes, keyed by their lower-case hex sha256. Written once; a publish never deletes one, so an old pin stays readable.
- `fugaro/skills/manifest.json` (`skillset.ManifestKey`): the set, `{"version": 1, "files": [...]}`. A publish writes it last, after every object it names.
- Each file: `plugin` (one safe path segment), `path` (relative, clean, inside its plugin), `sha256`, `size`, `mode` (`"0644"` or `"0755"`).
- Caps: 2,000 files and 64 MiB in total (`skillset.MaxFiles`, `skillset.MaxBytes`). Loose skills and commands form the plugin `project` (`skillset.PluginProject`).

## Readers

- `skillset.ParseManifest` skips a key it does not know and reads a version it does not know for the fields it knows; the caller warns when `Version` is not 1. A known field with a bad value refuses the manifest.
- `Pin.Validate` holds a pin to the same file rules and needs at least one file. `task.Parse` calls it, so a bad pin never reaches the runner's disk.

## The task

- `skills` (`omitempty`): `{"manifest_sha256", "files"}`, written by `skillset.PinOf` from the manifest a launch read. Absent when the project publishes no skills or an empty set.
- `write_readonly` (`omitempty`): the run may change `readonly_paths`. Absent for every launch but `fugaro run --write-readonly`.
- A task with neither is byte-identical to the previous release's. A runner older than the fields refuses a task carrying one (`task.Parse` is strict), and that run fails at bootstrap.
- The resident fence treats `skills` as resolved by the launch and refuses `write_readonly` (no item launch writes it).

## The runner may rely on

- Every pinned object's sha256 and size are what the pin says; the runner checks both before a byte reaches a plugin folder.
- No plugin name or path can leave the folder the runner lays plugins out in.
