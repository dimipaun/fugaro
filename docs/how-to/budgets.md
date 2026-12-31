# Budgets

Two budgets exist here, and neither one is the other.

- **The monthly billing budget** on the GCP project is an alert: it emails the billing account's administrators and users at 50%, 90% and 100% of the amount, and it stops nothing.
- **The model budget** is the guard on what a run may spend on the model. A gateway inside the run holds the model credential, prices every call against the built-in table (or the `model_prices` you set), and refuses or halts a run that would pass its cap. It lives in a Firebase Realtime Database in the installation's own GCP project.

The project config is `$XDG_CONFIG_HOME/fugaro/projects/<name>.yaml`, else under `~/.config`.

## The monthly billing budget

**Per installation.** `fugaro setup --budget 100 --budget-currency USD --billing-account <account-id>` creates it. Creating it needs `billing.budgets.create` on the billing account — **Billing Account Administrator** (`roles/billing.admin`) or **Billing Account Costs Manager** (`roles/billing.costsManager`). **Billing Account User** (`roles/billing.user`) is what *linking* the account to the project needs ([gcp-setup.md](../gcp-setup.md)), and it is not enough to create the budget.

The amount, the currency and the account are recorded nowhere, so **pass the same three flags on every later `fugaro setup` and `fugaro update`**: a plan without them deletes the budget, and the guard refuses that plan and names the flags.

**Off again:** run `fugaro update` without the three flags — the plan then deletes the budget, and the guard refuses it — and name the budget's address, which the refusal prints, in `--allow-delete <address>`.

## The model budget

**Per installation, then per repository.** Every installation has one: `fugaro update` creates its database, and a mode left unset is `observe`.

1. `fugaro update` (or `fugaro setup`) creates the backend — the database, its rules and its mark, the history account and its job — and records it in the project config with `budget.mode: observe`. `--budget-mode observe|enforce` seeds the mode, and an absent one is seeded `observe`. A development build warns that the history image does not exist and prints the two commands that build and push it: run them and the command again.
2. **Every repository.** The same `fugaro update` carries the backend into every repository's jobs, so a run opens a budget session.
3. **Let it run for a week.** In `observe` a run counts its spend and refuses nothing; `fugaro budget show` prints today's counted, spent and notional dollars, the caps and the runs in flight. That week is what calibrates the cap.
4. **Set the caps** from what you saw: `fugaro budget set --global --daily 150 --per-run 20`, `fugaro budget set --defaults --daily 60`, and `fugaro budget set --repo owner/name --daily 150` for one repository.
5. **Enforce.** Set `budget.per_run_usd` (more than 0) in the project config — it is the per-run cap the jobs enforce, and a mode of `enforce` is refused without it — then raise the mode: `fugaro budget set --global --mode enforce` — carried into every repository's jobs by the next `fugaro update` — or `fugaro update --firebase-project <the installation's own GCP project id> --budget-mode enforce`, which raises the jobs' own mode in the same run (that flag is required with `--budget-mode`). A run halts when its next call's worst case would pass the cap: it pushes what it has, opens a draft PR and ends `halted`. **A halted run exits 0**, so Cloud Run shows the execution as succeeded and the "execution failed" alert never fires for it: `fugaro runs ls` shows the status.

Day to day: `fugaro budget show`, `fugaro budget preview --recipe <name> --runs N`, `fugaro watch`, `fugaro budget kill --all` (the emergency stop) and `fugaro budget resume --all`.

**Before an upgrade or other maintenance**, stop new runs and let the ones in progress finish: `fugaro project hold --reason "upgrading" --for 2h`, then `fugaro project hold --lift`. Add `--repo owner/name` for one repository. Queued work waits and starts after the hold.

A paused run cannot resume during a hold, and `fugaro update` leaves the credentials service's image where it is while one waits. If update says so, lift the hold, let the paused runs finish and run `fugaro update` again.

**There is no off.** Every job carries the backend and every run opens a session, so to stop refusing calls set the mode back to `observe`; the database, its data and the caps stay.

Detail, and what the guard does and does not protect against: [repo-settings.md](../repo-settings.md) §5, [m9-budget-and-dashboard/spec.md](../m9-budget-and-dashboard/spec.md).
