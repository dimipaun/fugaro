# Viewers get cloud access where `fugaro login` can't work (#7654)

Issue: #7654. Status: approved by the owner, 2027-01-01.

**Why.** `fugaro login` gives project-wide viewers access through a shared account. Where an organisation forbids public services, login can't work, and `update` gives personal access to operators only. Viewers there can't run `watch` or `runs ls`.

**Approaches**
- **A (chosen):** grant viewers personal access only where login doesn't work, as for new operators.
- **B:** always grant it. Brings back the personal grants login replaces.
- **C:** only fix the messages. Those viewers stay locked out.

**Behaviour**
- `update` grants a new project-wide viewer read access when login doesn't work, or when it can't tell. This is the operators' rule.
- A viewer who has personal access keeps it if login starts working later, as operators do. `update` refuses to remove a person's grant that no command recorded, so removing it could block the upgrade.
- `user revoke` takes a project-wide viewer's project roles away at once and records the removal; the next `update` removes the rest.
- If the roster can't be read, `update` keeps the installed viewers.
- `user grant` and `user onboarding-instructions` give these viewers the gcloud steps, with no Claude token step.
- A person with only repository roles is told: "this role gives no cloud access: only a project-wide role does".

**Not included:** access for repository-only roles, a `doctor` check for viewers, and removing old personal grants.

**Risk:** these viewers can read every repository's runs and logs with gcloud, whatever the CLI refuses. `SECURITY.md` will say so.
