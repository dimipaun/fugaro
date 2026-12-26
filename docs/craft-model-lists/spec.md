# Craft model lists: run the cheapest of several acceptable models

Owner: Dimi Paun. Date: 2026-12-25. Status: spec; nothing is implemented.

## Why

New models keep appearing that could replace the one a craft runs (`mistralai/mistral-5-flash` beside `deepseek/deepseek-v4.1-flash`), and their prices and discounts move. Today a craft names one model, so following the cheaper one is a hand edit each time. The owner wants to list the models that are good enough for a craft and have each run use the cheaper one.

## What it does

A craft may name a list of models. At run start Fugaro estimates what each would cost on a typical run, picks the cheapest, and uses it for that craft for the whole run.

```yaml
# the owner's local project config
crafts:
  coder:
    models: [deepseek/deepseek-v4.1-flash, mistralai/mistral-5-flash]
```

## Requirements

1. **Config.** A craft takes `models`, an ordered list of model IDs, beside `model`. `model` keeps its meaning. A craft that sets both is refused. The list is the project's to write, as `model` is; a repository's `fugaro.yaml` cannot set it. It reaches a run the way `model` does.
2. **Every listed model can run.** Each passes the checks a craft's single model passes today (allowed, claimed by a route, priced, the craft's access admits the repository). One that fails is refused when the config is checked, naming the model, not after a run starts.
3. **One choice per run.** The choice is made once, before the first model call, and holds to the end of the run, fix rounds and resumed sessions included. Switching mid-run would throw away the prompt cache.
4. **Live prices.** The price of a model is read at run start from OpenRouter's public endpoint list (`/api/v1/models/<id>/endpoints`), without a credential. The read has a short time limit.
5. **The estimate counts cached input.** Each endpoint is priced on a typical token mix of input, cached input and output. A model's estimate is the average over the endpoints the route may use, weighted by the inverse square of each endpoint's cost, which approximates OpenRouter's default routing. The lowest estimate wins; a tie goes to the earlier in the list.
6. **A failed read never fails a run.** If any listed model's price cannot be read, the run uses the first model in the list and says why in one line.
7. **The choice is visible.** The run record holds the candidates, each estimate, the model chosen and the reason (cheapest, or first in the list because prices could not be read). `fugaro craft ls` shows the list.
8. **Everything after the choice is unchanged.** The chosen model goes into the slot a craft's single model goes into. The gateway still admits only pinned models, sends the body as it arrived, and settles on the cost the provider reports.
9. **Catalog.** The built-in price catalog gains `mistralai/mistral-5-flash`, so it can be listed without a hand-written price.

## Evidence

Token mix of 7 recent runs' DeepSeek work: 1.42M input, 75.4M cached input, 0.45M output (98% of input cached).

Run `20261226-001417-e57f` (331,118 input, 18,865,792 cached, 98,343 output), endpoint prices read 2026-12-25:

| Model | Cheapest endpoint | Weighted estimate (requirement 5) | Dearest endpoint | Reported by OpenRouter |
|---|---|---|---|---|
| `deepseek/deepseek-v4.1-flash` | $0.099 | $0.198 | $0.783 | $0.139 |
| `mistralai/mistral-5-flash` | $0.240 | $0.263 | $0.300 | not run |

- Uncached list price misleads: DeepSeek's lowest input price (Wafer US, $0.05 per million) is not its cheapest endpoint on this mix.
- Mistral's prices include a 50% discount, so its estimate roughly doubles if that ends.
- The estimate picked the right order here but was about 40% high for DeepSeek. This is one run; the plan must check the formula against more runs before it is relied on.

## Approaches considered

**Who picks, and when**

- **Fugaro, once per run: chosen.** Keeps the cache warm and records one model per craft.
- OpenRouter, per call (`models` with `provider.sort` by price and `partition: none`). Its documentation does not say the price sort counts cached input, sorting across models bypasses its default routing, and a model change loses the cache. The gateway refuses both fields today.
- Fugaro picks, with the rest of the list as failover. Declined: adds a mid-run model change.

**Where prices come from**

- **Live OpenRouter prices: chosen.** Follows discounts the same day.
- The built-in catalog. It changes only with a release, and its range is so wide that its high end picks Mistral and its low end DeepSeek.
- Cost history of our own runs. The only one that sees a model needing more turns, but it must keep paying for the dearer model to learn.

## Not in scope

- Switching model during a run, or failover to another listed model.
- Judging quality or the number of turns a model needs. A list means the owner considers each model good enough.
- Choosing the endpoint OpenRouter serves from.
- Live prices for a provider other than OpenRouter.

## Must not happen

- A run fails, waits or asks a question because of prices.
- A run is charged or capped at a model other than the one it uses.
- A new step for operators beyond `fugaro update`.

## Open questions

1. Is the token mix a constant in the code, per craft, or taken from the project's recent runs?
2. Which endpoints count when the route requires zero data retention, given that the setting prices a tier and does not control routing?
3. Do engines (`engines.<name>.crafts`) take a list too?
4. Is the choice made by the launcher or inside the job, and what does a follow-up run on the same pull request do: choose again, or keep the first run's model?
5. What does a craft that inherits (review follows coder) get: the parent's list, or the parent's choice?
