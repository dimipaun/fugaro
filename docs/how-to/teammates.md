# Teammates: no setup

<<<<<<< eb06d414ea
## Sign in (**per computer**)

An operator or a viewer needs the CLI, a browser and a Google account: no gcloud, no Google Cloud access, no `fugaro setup`.

1. An admin runs `fugaro invite <email> --role operator`, or `--role viewer`, and sends the link it prints.
2. The person runs `fugaro login "<link>"` at their own terminal and signs in with Google in the browser.

The link works for that address only, for 7 days, on one computer and one phone. The session ends after 30 days without use, or with `fugaro logout`; plain `fugaro login` then signs in again. For another computer, ask for a new link. `fugaro doctor` says who is signed in. An admin keeps gcloud, for `fugaro setup` and `fugaro update`.

Only a Google account can sign in. **These still need gcloud** (`gcloud auth application-default login`):

- A person whose only roles are on some repositories: signing in takes a project-wide role.
- Windows: there is no sign-in there yet. Linux needs `secret-tool`.
- Pairing a phone with your own code, and a workspace's personal grants (#7688). An admin's link pairs a phone without it.
- Everyone, where an organization's policy refuses a public Cloud Run service: `fugaro update` says so.

## No local config

A launcher or an operator in a checkout of an onboarded repository can run `fugaro run`, `fugaro runs ls`, `fugaro diagnose`, `fugaro logs` and `fugaro watch` on a fresh machine with no local config and no `fugaro setup`. So can `fugaro accounts add`, `fugaro accounts pool add` and `fugaro accounts pool rm` without `--shared`: `fugaro accounts add <name> --claude` stores your own Claude token. Design: [shared-config/spec.md](../shared-config/spec.md).
||||||| b37e84d50f
A launcher or an operator in a checkout of an onboarded repository can run `fugaro run`, `fugaro runs ls`, `fugaro diagnose`, `fugaro logs` and `fugaro watch` on a fresh machine with no local config and no `fugaro setup`. So can `fugaro accounts add`, `fugaro accounts pool add` and `fugaro accounts pool rm` without `--shared`: `fugaro accounts add <name> --claude` stores your own Claude token. Design: [shared-config/spec.md](../shared-config/spec.md).
=======
Admin: after you grant a teammate the operator or admin role at project scope, run `fugaro update`, then `fugaro user onboarding-instructions <email>` and send them what it prints.

A launcher or an operator who joined the project (`fugaro project join <gcp-project>`), or is in a checkout of an onboarded repository, can run `fugaro run`, `fugaro runs ls`, `fugaro diagnose`, `fugaro logs` and `fugaro watch` on a fresh machine with no local config and no `fugaro setup`. So can `fugaro accounts add`, `fugaro accounts pool add` and `fugaro accounts pool rm` without `--shared`: `fugaro accounts add <name> --claude` stores your own Claude token. Design: [shared-config/spec.md](../shared-config/spec.md).

## Join a project (**per installation**, on each machine)

```bash
fugaro project join <gcp-project>
```

It reads the project's name and published config, saves the name and the GCP project on this machine, and changes nothing in the cloud. It then sets this machine up: the Claude Code plugin and, for an operator or an admin, the login unit of your orchestrator, whose daemon starts what you queue in every joined project. If that part fails the join stands, and `fugaro update` finishes it. A Linux login with no systemd user session gets no unit: `fugaro orchestrator run` drives the queue there. After it, those commands work from any directory. With no access, it says to ask an admin to run `fugaro update`.

The first project here becomes the default. If you already had one project, that one stays the default: pass `--project <name>`, or run `fugaro project use <name>`. With a second project here, a coding agent's session outside a checkout needs `--project`. A coding agent's session cannot join.

`fugaro project leave <name>` undoes the join on this machine: the join, the default if it names that project, its caches, and its entry among the projects your Google login goes to. Your role and stored token stay in the project. It refuses a project with a local config here, and a coding agent's session.
>>>>>>> 5a9cae4bb141e6c5ca42289bcd869a3902f49c05

## The shared file (**per installation**)

An operator publishes the project's config to the runs bucket: `fugaro setup` and `fugaro update` each do it after they write the local config, and `fugaro update --publish-config` does it and stops.

It is `fugaro/config.yaml` in `gs://fugaro-runs-<gcp-project>`. It holds the project config except what is owner-only, personal or derived, and it never holds a secret, the `terraform:` section, `user:`, `endpoints:`, `providers:`, `project_secrets:` or a repository's `base_branch`. Launchers read the runs bucket, and write only `runs/`, `tokens/` and `issues/`; only operators write the shared file. A publish merges into what is published, so a machine that lacks another's repositories does not erase them — to remove an entry, edit the object by hand.

## The `gcp_project:` line (**per repository**)

The checkout's `fugaro.yaml` carries `gcp_project: <id>` next to `project:`. It is the trust anchor: the GCP project is never guessed. In a checkout of a project you have not joined, a command without the line refuses and says which line to add, and `fugaro project repos add <owner/name>`, run in the checkout, writes it.

<<<<<<< eb06d414ea
The first project your machine sends your gcloud login to needs nothing more. A project a sign-in link added here is not one you named, and a checkout whose `fugaro.yaml` has only `project:` does not use it: add the `gcp_project:` line. For another one, name it once, in its checkout: `fugaro runs ls --gcp-project <gcp-project>`. Until then, commands that send that login there refuse and print that line.
||||||| b37e84d50f
The first project your machine sends your Google login to needs nothing more. For another one, name it once, in its checkout: `fugaro runs ls --gcp-project <gcp-project>`. Until then, commands that send your login there refuse and print that line.
=======
The first project your machine sends your Google login to needs nothing more. For another one, join it, or name it once in its checkout: `fugaro runs ls --gcp-project <gcp-project>`. Until then, commands that send your login there refuse and print that line.
>>>>>>> 5a9cae4bb141e6c5ca42289bcd869a3902f49c05

## A local config on another machine (**per installation**)

If you joined the project there, an admin's `fugaro update` needs no flags. Otherwise, an owner or operator who wants the whole local config on a second machine — for `fugaro update`, `fugaro budget` and the other owner commands — runs it there, in their own terminal:

```bash
fugaro update --gcp-project <gcp-project> --region <region>
```

On a machine with no config for the installation it takes the project's name from the installation, writes the local config from its outputs (the launchers, operators and budget backend included) and applies nothing; it then names the roles you may lack and the one command an owner runs to grant them. `fugaro setup` is never that command: it adopts only a project that holds nothing of Fugaro's, so it refuses a GCP project that already holds an installation.

## `doctor` and `update` for a non-admin

A caller whose role is not `admin` and who cannot write the Terraform state bucket is asked only for their own work.

- `fugaro doctor` does not check Terraform. An admin's findings are not shown and do not fail. A problem only an admin can fix that would stop your runs is listed under `Ask an admin`, and an error there still makes `doctor` exit 1. An admin's checks, and those listed there, that could not be read are counted on one line and do not fail.
- `fugaro doctor --all` shows everything.
- `fugaro update` updates this machine only: the plugin, and the orchestrator login unit. The unit is added only for an operator who joined the project; otherwise an installed one is re-rendered. It does not update the project and makes no cloud write. Rewriting a unit that served one project also writes `orchestrator_daemon: true` into that project's local config. With any flag other than `--project`, `--config`, `--json` or `--verbose`, `update` runs as usual.

If the role cannot be read, both commands behave as for an admin.

## The cache

The first command caches the validated shared config under `$XDG_CACHE_HOME/fugaro/shared-config/<project>.json`, else under `~/.cache`, and uses it as is for 24 hours; after that the bucket is read again. A command that starts a run reads the bucket every time. If the bucket cannot be reached at all, a cache up to 7 days old is used with a warning that says how old it is, and after that the command fails. A refused access never falls back to the cache.

## When it refuses

Every refusal names the field, and none is repaired. `fugaro doctor` prints a `shared-config` line when the config came from the shared file, or a `shared-config-differs` line when your local config and the published one differ, naming the fields.
