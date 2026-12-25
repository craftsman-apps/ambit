---
title: How to set per-team LLM spending limits
sidebar_label: Set spending limits
description: Limit requests per day or minute and estimated dollars per day, week or month for a group and each person in it when budgets are on, and see the refusal.
---

# How to set per-team LLM spending limits

**What you get:** when budgets are on (`limits.enabled`), a limit for each team and for each person in it, in requests per day or minute and estimated dollars per day, week or month. When a limit is used up, the gateway refuses new requests with HTTP 429 until the window resets.

A `Budget` belongs to one group. It can limit **requests**, **estimated dollars**, or both. This guide shows both: a request limit for engineering and a dollar limit for sales.

## Before you start

You need:

- the cluster from the [Quick start](../quick-start.md), installed with budgets on (`limits.enabled: true`). [Different models for different teams](models-per-team.md) shows the upgrade command;
- the groups and people of that guide: User01 and User04 in `engineering`, User02 in `sales`;
- the models of that guide, `free-model` for engineering and `sales-model` for sales, and a personal API key for each person ([Connect your coding agents](coding-tools.md)). Save the keys in `USER01_KEY`, `USER04_KEY` and `USER02_KEY`.

Budgets count requests and dollars once a day, in UTC. If you repeat this guide on the same day, the counters keep their values until midnight UTC. Use new limits or wait.

## 1. Limit requests for engineering

Engineering gets 5 requests a day for the whole group, and each person gets 3. The numbers are small only so that you reach them quickly.

**In the console**, as an admin: open **Budgets** and choose **New budget**. Enter the group `engineering`, `5` for **Whole group, requests per day** and `3` for **Each person, requests per day**. Choose **Add budget**.

**Or with kubectl** (for example when you keep your configuration in Git):

```sh
kubectl -n ambit-system apply -f - <<'EOF'
apiVersion: ambitproject.dev/v1alpha1
kind: Budget
metadata: { name: engineering }
spec:
  group: engineering
  groupRequestsPerDay: 5
  userRequestsPerDay: 3
EOF
```

A group has one `Budget`. A person in several budgeted groups is counted against each of them.

## 2. Limit dollars for sales

Dollar limits need a price. Ambit counts each answer as `input tokens × input price + output tokens × output price`, from the price on the `Model`. A model without a price is refused to every group that has a dollar limit.

Add a price to `sales-model`. The prices are dollars per million tokens. They are made up for this guide, because the model is free.

**In the console**, as an admin: open **Models**, choose the name **Sales model** (a link), and choose **Edit price**. Enter `1` for **Input $ per million** and `4` for **Output $ per million**, then choose **Save price**. Then open **Budgets** and choose **New budget**. Enter the group `sales`, `0.01` for **Group dollars per day** and `0.001` for **Per person dollars per day**, then choose **Add budget**.

**Or with kubectl:**

```sh
kubectl -n ambit-system apply -f - <<'EOF'
apiVersion: ambitproject.dev/v1alpha1
kind: Model
metadata: { name: sales-model }
spec:
  displayName: Sales model
  provider: Openrouter
  model: nvidia/nemotron-3.5-lightning:free
  credentialsRef: { name: ambit-llm-openrouter }
  price: { inputPerMillionTokens: "1", outputPerMillionTokens: "4" }
---
apiVersion: ambitproject.dev/v1alpha1
kind: Budget
metadata: { name: sales }
spec:
  group: sales
  groupDollarsPerDay: "0.01"
  userDollarsPerDay: "0.001"
EOF
kubectl -n ambit-system get budgets.ambitproject.dev
```

Dollar amounts are estimates from list prices. They are not an invoice.

A change to a `Budget` takes up to about a minute to reach the gateway. Wait a minute before the next step.

## Check it works

This function makes one call and prints the start of the answer and the HTTP status.

```sh
ask() { # ask KEY MODEL
  curl -s -w ' HTTP %{http_code}\n' http://llm.localtest.me:8080/v1/chat/completions \
    -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -d "{\"model\":\"$2\",\"messages\":[{\"role\":\"user\",\"content\":\"Say hello in five words.\"}]}"
}
```

**Per person.** User01 calls four times. The fourth call is over the limit of 3.

```sh
for i in 1 2 3 4; do ask "$USER01_KEY" nvidia/nemotron-3-super-120b-a12b:free | cut -c1-200; done
```

The first three calls end with `HTTP 200`. The fourth is refused with `HTTP 429` and an error body in the format of the API you called (here OpenAI's; Anthropic's for `/v1/messages`). The body says that a request limit or a spending limit was reached, but not which one. The last step below shows a full refusal.

**Per group.** User04 has made no call yet, so the count of that person is 0. User04 calls three times:

```sh
for i in 1 2 3; do ask "$USER04_KEY" nvidia/nemotron-3-super-120b-a12b:free | cut -c1-200; done
```

The first two calls end with `HTTP 200`. The third is refused with `HTTP 429`. The group limit of 5 is used up, because the whole group shares it: User01's three answers and User04's two. Refused requests do not count, so User01's fourth call used none of the five.

**Dollars.** User02 calls the sales model three times:

```sh
for i in 1 2 3; do ask "$USER02_KEY" nvidia/nemotron-3.5-lightning:free | cut -c1-200; sleep 3; done
```

The first call ends with `HTTP 200`. It costs more than the limit of $0.001 for one person, so the second and third calls are refused with `HTTP 429`. Ambit checks the total before a request and adds the cost after the answer. A call that starts while the person is under the limit finishes and is charged in full.

A refused request says how long to wait, in the message and in the `retry-after` header. For a daily limit this is the time until midnight UTC:

```sh
curl -s -i http://llm.localtest.me:8080/v1/chat/completions -H "Authorization: Bearer $USER02_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"nvidia/nemotron-3.5-lightning:free","messages":[{"role":"user","content":"hi"}]}'
```

The answer looks like this (the header order and the number of seconds differ):

```text
HTTP/1.1 429 Too Many Requests
retry-after: 56493
content-type: application/json

{"error":{"code":"budget_exceeded","message":"A Budget limit was reached: a request or spending limit per minute, day, week or month, for you or for your group. Try again in about 16 hours (56493 seconds).","type":"insufficient_quota"}}
```

Use `retry-after` to know when the limit ends: the seconds to midnight UTC for a daily limit, to the next minute for a per-minute limit alone, to the next Monday or the next 1st for a [week or month limit](../budgets.md#week-and-month-limits). The gateway sends no `x-ratelimit-*` headers.

## See the use in the console

Open **Budgets** as an admin. Each budget shows one line for each limit: what is used, the percent and the time when the limit resets, for the group and for each person ([The Budgets page](../budgets.md#the-budgets-page)). A refused request is recorded in **Audit** like any other call.

Every person who is not an admin sees their own use on the Overview's **Your budget** card: their own use of each person limit with estimated dollars, the state of each group limit without an amount, and when it resets ([Your own budget](../budgets.md#your-own-budget)). A person refused with 429 can open it to see which limit they reached and when it starts again. Every signed-in person, admins too, can read the same answer with `GET /api/me/budget` and a console session; `GET /api/budgets` is the admin list for every group.

## Get a message before a limit is reached

Turn on [notifications](../notifications.md) and set `alertAtPercent` on the Budget (1 to 3 different whole numbers from 1 to 100; without it, 80 and 100). When a group limit of the day, week or month window passes 80 % or 100 %, the webhook gets one message: `budget_warning` below 100 % and `budget_reached` at 100 %. Person limits and per-minute limits are not watched.

```yaml
spec:
  group: engineering
  groupRequestsPerDay: 5
  alertAtPercent: [80, 100]
```

The message looks like this and names the Budget, the percentage and the limit, never a person, an email or an amount:

```json
{"text":"Budget engineering: 80% of the group's request limit for today is used. The day ends 2026-12-20 00:00 UTC.","event":"budget_warning","time":"2026-12-19T10:02:11Z","count":1,"link":"https://console.example.com/budgets","budget":"engineering","percent":80,"limit":"group:requests:day"}
```

A message comes up to about a minute after the threshold is passed, and answers that are already running can still go over the limit. What was sent is kept in `Budget.status.alerts`, so a restart of the console does not send it again; a console that stops between the write and the send loses that message (this is accepted). Do not put a person's name in the name of a Budget: the name is in the message on a channel other people read. See [Budgets](../budgets.md#alerts-when-a-limit-is-reached) for the changes in the middle of a window and for the counter store metric.

## Related

- [Budgets](../budgets.md): what is counted, streams, models without a price, and how prices are kept up to date.
- [Different models for different teams](models-per-team.md): the groups and models used here.
- [Alerts](../alerts.md): alerts for the budget store.
- [Notifications](../notifications.md): webhook messages and `notifications.events`.
