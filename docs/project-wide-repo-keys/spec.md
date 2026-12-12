# Spec: follow-up trust and workflow secrets, set once for the project

Owner, 2026-12-11. From issues #5281 and #5280 and the owner's answers the same day (one spec; `allow_public` with `trusted`; a flat list; `allow_data_to` alone gates a workflow secret's fetch).

## Goal

The two blocks every repository's `fugaro.yaml` still repeats are set once, by the owner, for the whole project:

```yaml
# the owner's local project config
followup:
  trusted: ["12345678", "557058:0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b"]
  allow_public: false
workflow_secrets:
  nexus-username: { allow_data_to: ["<ws>/*"] }
  nexus-password: { allow_data_to: ["<ws>/*"] }
```

```yaml
# a profile in the project layer
profiles:
  maven-service:
    commands: { test: [mvn -q verify] }
    secrets:
      - { name: nexus-username, env: NEXUS_USERNAME }
      - { name: nexus-password, env: NEXUS_PASSWORD }
```

With #5217, a repository's file is left with its `project`, `gcp_project` and profile name.

## Why

`followup.trusted` and `workflows.*.secrets` are repo-only (`docs/project-layer.md` §5) for a sound reason: the project layer is launcher-writable, and each key decides something a launcher must not. But each one already has an owner-only home. `base_branch` and `review_floor` show the path for follow-up trust, and the owner's `workflow_secrets` block already decides which repositories a shared secret may reach. Only the declaration of the name is still repeated in every repository.

## Scope

### A. Follow-up trust (#5281)

1. **Key.** A top-level `followup` block in the local project config, with `trusted` (a list of account IDs) and `allow_public` (a boolean). It is never in the shared config: `Shared()` strips it, and a shared config that carries it is refused, as with `base_branch`.
2. **One flat list.** Each entry must be a valid account ID for some provider: a GitHub numeric ID or a Bitbucket `account_id`. A run uses the entries in its own provider's format; the formats never overlap.
3. **Published.** `fugaro project policy publish` writes the block into the policy node as a top-level member. `fugaro update` reports drift and publishes it like every other node key.
4. **Read from the node.** The runner reads the block from the policy node, as it reads `review_floor`. It never comes through the task spec, which a launcher writes.
5. **Precedence, per key.** If the repository's `fugaro.yaml` on the base branch writes `followup.trusted`, its list wins, replacing the project's list whole. Otherwise the project's list applies, and with neither, nobody is trusted. `allow_public` resolves the same way on its own. Whether a file "writes" a key is read from the YAML tree, as `SetsGitBaseBranch` does.
6. **Owner only.** `fugaro settings set followup.trusted … --layer local` (and `--add`, and `allow_public true`) is a widening, and a coding agent's session is refused it. A removal or `false` is allowed. No project-layer key is added, so a launcher still cannot add an account.
7. **Visible.** `fugaro settings get followup.trusted` and `followup.allow_public` name the layer that decided (repo, local or policy, or the default), and print the value.

### B. Workflow secrets in a profile (#5280)

1. **Key.** A project-layer profile may declare `secrets`, each `{name, env}`, with the same shape and name checks as a repository's `workflows.*.secrets`. The §5 row becomes profile-or-repo.
2. **Publish gate.** `fugaro config publish` (and `update`'s layer stage) refuses a profile secret whose name has no `workflow_secrets` entry in the owner's config, naming the entry to add. Values never enter the layer.
3. **Merge.** A repository's own `secrets` list replaces its profile's list whole (the existing `overlay` rule).
4. **Refused early.** `fugaro validate` and the launch refuse a repository that a declared name's `workflow_secrets` entry does not cover, whether the declaration came from the profile or from the repository's own file, and print the `fugaro secrets allow NAME owner/repo` line. Today only the credentials service refuses, at run time.
5. **Credentials service.** For a name with a `workflow_secrets` entry, the service serves it to any repository whose allow record admits it. It no longer also requires the name to be declared in the repository's raw `fugaro.yaml` (D3459). The owner's `allow_data_to` is the whole gate, and a declaration only maps a name to a variable. Names with no entry keep today's behaviour.
6. **Delivery.** The runner fetches a profile-declared name the way it fetches a repository's own name today, from the resolved config. This works on a shared profile job, with no new mount and no Terraform change.

## Constraints

- `fugaro update` is the whole upgrade. It publishes the new node member and accepts the new layer key with no other step. A project that sets neither changes nothing.
- An older reader ignores what it does not know. An older runner ignores the node's `followup` and uses the repository's list alone, which is narrower and therefore safe. The reconciliation checks how an older CLI or credentials service meets a node or layer carrying the new keys, so that no launch is bricked and no gate is skipped silently.
- Runs in flight keep their config. An update or publish changes only runs that start after it.
- The concepts stay orthogonal. No job, Terraform resource or image scales with the number of secrets or trusted accounts.
- No prompt anywhere (no-prompt-policy). A refusal names its fix in one line.
- A field never changes meaning. `followup.trusted` keeps its meaning in a repository's file. The node and the layer only gain fields.
- Docs follow: the §5 table and its test, `SECURITY.md` (who steers a follow-up, and what gates a workflow secret), the `setup` skill and `decisions.md`, and `docs/project-workflow-secrets/` where D1267/D1268/D3459 are superseded.

## Out of scope

- Review mode's trust, which stays the live `author_association`.
- Per-person or per-workspace trust lists.
- Removing the repo-level keys: a repository may still set both.
- Secrets outside `workflow_secrets` (`project_secrets`, provider keys, Claude accounts), and the job-shape profile's `secrets` in the local config, a different key.
- `run --help` saying trust is read "on the PR's own branch" (it is read from the base branch), and §7's claim that a `followup.*` widening in a repository's file is refused in an agent session (the code lets it land). Both are found drift; the reconciliation decides whether to fix them here.
