# Spec: what a config-writing command prints

Owner: Dimi Paun. Date: 2026-12-19. From the owner's feedback on `fugaro models use` output ("look at the crazy output").

## Problem
`fugaro models use vision moonshotai/kimi-k3 --layer project` changes one key and prints 19 lines:

```
/Users/dimi/.config/fugaro/projects/fugaro.layer.yaml
  +       vision: moonshotai/kimi-k3
set the project layer's agent.models.vision to `moonshotai/kimi-k3`
wrote /Users/dimi/.config/fugaro/projects/fugaro.layer.yaml (backup at /Users/dimi/.config/fugaro/projects/fugaro.layer.yaml.bak-20261219T191629Z)
fugaro models use: project fugaro (GCP fugaro-dev, us-east5)
  ○ will do      layer            the local layer file /Users/dimi/.config/fugaro/projects/fugaro.layer.yaml is unpublished: this run publishes it, after your confirmation
replacing the project layer (sha256 a84f12fb…e39e9 -> 7403b13b…8b628):
  +       vision: moonshotai/kimi-k3
⚠ CONFIRM (project fugaro): this rewrites the published project layer from your local layer file: every repository of the project resolves against it, and so does every run of them
  confirmed by this run's own answer
recorded the published project layer's generation in /Users/dimi/.config/fugaro/projects/fugaro.yaml (backup at /Users/dimi/.config/fugaro/projects/fugaro.yaml.bak-20261219T191632Z)
published the project layer of fugaro (generation 1797707791829841, sha256 7403b13b…8b628) from /Users/dimi/.config/fugaro/projects/fugaro.layer.yaml
  dimipaun/fugaro: copied to builds/dimipaun-fugaro-a6023ed66d34a65a/project-layer.yaml
  dimipaun/fugarosandbox: copied to builds/dimipaun-fugarosandbox-1a3004721147fa8b/project-layer.yaml
  edgeappinc/fugarosandbox: copied to builds/edgeappinc-fugarosandbox-27be4c45d773e3b9/project-layer.yaml
fugaro models use: result
fugaro models use: project fugaro (GCP fugaro-dev, us-east5)
  ✔ changed      layer            published the project layer from /Users/dimi/.config/fugaro/projects/fugaro.layer.yaml (generation 1797707791829841)
```

The same diff prints twice; the header twice, with a "result" header between; a "will do … after your confirmation" and a "⚠ CONFIRM … confirmed by this run's own answer" for a question nobody was asked (the command is the answer); full sha256 hashes and a generation number twice; two backup paths; bookkeeping ("recorded the … generation"); one line per internal copy under `builds/`; the file path five times; and "project layer", a name the owner has retired.

## Requirements
W1. One key changed and published reads as at most 3 lines: what changed, that it was saved (the file), that it is live (who picks it up). Example:
```
fugaro models use: vision → moonshotai/kimi-k3 (project fugaro)
  ✔ saved      ~/.config/fugaro/projects/fugaro.layer.yaml
  ✔ published  3 repositories use it from their next run
```
W2. The diff prints once, and only when it says more than line 1 (more than one key, or a removal).
W3. No confirmation theatre: when the command line is itself the consent, no ⚠ CONFIRM, no "will do … after your confirmation", no "confirmed by this run's own answer". A ⚠ line stays only for a real warning (a change that loosens something).
W4. Hashes, generations, backup paths, internal object copies and bookkeeping go to the invocation log and `--json`, never the screen. Paths print with `~`.
W5. One header and one result: no repeated "fugaro X: project …", no "fugaro X: result".
W6. Every command that writes config and then publishes it through the same path prints the same way: `models use`, `models provider`, `settings set`, `secrets` expiry, `accounts` cascade/craft/pool, project binaries, `config publish`, `config rollback`.
W7. A failure or a step left owed keeps one line saying what is saved, what is not live, and the one command that finishes it.
W8. Off a terminal: the same lines without colour. `--json` keeps its fields (add only).
W9. A test pins the line count of a one-key change and a one-key failure.

## Builds on
docs/update-output (the reporter, the glyphs, S1 no line for a no-op step) and the repo-settings rename (owner ruling 2026-12-18).
