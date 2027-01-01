---
title: Control AI spend by team
description: Set limits for each team and person in requests per day or minute and estimated dollars per day, week or month. Budgets are off until limits.enabled is true.
---

# Control AI spend by team

**The problem.** Teams share one provider API key. The cost shows up on next month's bill, and nobody can say which team or person caused it.

**What Ambit does.** Provider keys stay inside Ambit. People sign in, or use a personal API key. A `Budget` limits what one identity-provider group, and each person in it, may use in model requests: requests per day or per minute, and estimated dollars per day, week or month, or both. When a limit is used up, the gateway refuses new requests with HTTP 429 until the limit resets (midnight UTC for a day limit, the next Monday for a week limit, the next 1st for a month limit, and the next minute for a per-minute limit). Budgets work only when `limits.enabled` is `true` in the Helm values; it is off until you set it. If the budget store is down, the default setting lets requests through uncounted.

## What you do

1. **Turn budgets on.** Set `limits.enabled: true` and upgrade. Budget counters are kept in Valkey, inside the cluster or your own.
2. **Set a price on each model.** The dollar figure is `input tokens × input price + output tokens × output price`, from the price of the `Model`; cache reads and cache writes use the Model's prices for them, when it has them. It is an estimate from list prices: batch prices and contract prices are not applied.
3. **Create a Budget for a group.** In the console, open **Budgets** and choose **New budget**. Enter the group and a limit for the whole group and for each person. You can also limit requests per minute, to stop bursts.
4. **Look at the use.** **Evidence → Usage** shows requests, tokens, estimated cost, refused calls and errors by day, model, person, group, key and agent. It reads the audit store, so it needs audit on (the default since 0.9.0).

![Usage: a period bar and tiles for requests, tokens, estimated cost, refused calls, errors and average time, each with the change from the previous period.](../assets/console/usage.png)

## What to know before you rely on it

- A limit can be passed. A request that started while the total was below the limit finishes and is charged, so requests sent at the same moment can go over it.
- A request to embeddings is counted as a request but has no dollar charge, and an answer without token counts has none either.
- With audit on, the Audit call panel says which limit a refused request hit.
- Budgets limit use. They do not choose a model. [Model routing](../routing.md) picks a model by rules you set, and its savings are estimates.

## Read more

- [How to set per-team LLM spending limits](../guides/spending-limits.md): the steps, with commands you can run on a laptop.
- [Budgets](../budgets.md): how requests and dollars are counted.
- [Cut AI agent token spend by limiting tools](cut-agent-token-spend.md): why a shorter tool list can use fewer input tokens.
- [Usage](../usage.md) and [Savings](../savings.md)
