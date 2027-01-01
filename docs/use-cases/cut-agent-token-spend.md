---
title: Cut AI agent token spend by limiting tools
description: Limiting the tools an AI agent sees can cut its input tokens. How Ambit's access rules shorten the tool list, what others measured, and what is not measured.
---

# Cut AI agent token spend by limiting tools

**Short answer.** Yes, an agent that sees fewer tools usually uses fewer input tokens, because many clients send the name, description and parameters of every listed tool to the model with each request. An MCP gateway such as Ambit can shorten that list: in the default enforcing mode, each person or agent sees only the tools that a rule allows. How much you save depends on your servers, your client and your model's price for cached tokens, and we have not measured it for Ambit's access rules.

## Why tools cost tokens before anyone calls them

An MCP client asks each server for its tools (`tools/list`). A client that loads all of them puts the whole list in front of the model, and the model reads it again with the next request. Anthropic gives an example of five servers with 58 tools that take about 55,000 tokens before the conversation starts ([Anthropic, 2025-11-24](https://www.anthropic.com/engineering/advanced-tool-use), read on 2027-01-01).

## What others measured

These numbers come from the companies that make each method. They are about *tool search*, where the model first searches for a tool and loads only the ones it needs. That is not the same as an access rule, but the cause of the saving is the same: fewer tool definitions in each request.

| Who and when | Setup | Result |
|---|---|---|
| [Microsoft, 2026-07-29](https://commandline.microsoft.com/tool-search-toolboxes-foundry/), read on 2027-01-01 | Tool search compared with every tool given to the model at the start | More than 60% fewer tokens with 50 tools, more than 97% with 1,000 tools |
| [Spring AI, 2025-12-11](https://spring.io/blog/2025/12/11/spring-ai-tool-search-tools-tzolov/), read on 2027-01-01 | 28 tools, models of three providers, a few manual runs that the authors call preliminary | 34% to 64% fewer tokens |

The bill can fall less than the token count. Microsoft's article says that cached tokens cost about 90% less than normal input tokens, and a tool list that stays the same between requests is often cached.

## What you can do with Ambit

1. **Allow single tools, not whole servers.** In an access rule, choose **Only these tools** and tick the ones the group needs. When no other rule gives the group more, the tool list of everyone in the group then holds only those tools, and a call to another tool is refused. See [Give an agent tools and apps](../guides/mcp-apps.md).
2. **Give each agent its own short list.** An agent (experimental) has a scope of its own, and it starts empty. See [Agents](../agents.md).
3. **Make large tool results smaller.** Result compression is off by default. In our test with one model, made-up data and 3 runs for each case, the mode `lossless` used 16% fewer input tokens in a session with opencode and 3% fewer with Codex; the mode `shorten`, which leaves out content and says so, used 49% and 31% fewer. See [Measured savings](../concepts.md#measured-savings).
4. **Set a limit for what is left.** A budget stops new model requests of a group or a person when a limit is used up. Budgets are off until `limits.enabled` is true, and the dollar figures are estimates. See [Control AI spend by team](control-ai-spend-by-team.md).

## Measure it yourself

1. Choose one task and one client. Run the task three times with all tools of your servers allowed, and note the input tokens that your model provider reports for each run.
2. Change the access rule to the tools the task needs, wait a few seconds, and start a new session.
3. Run the same task three times again and compare. Look at the cached input tokens too, and check that the agent still finished the task.

## What to know before you rely on it

- **Audit-only mode does not shorten the list.** In that mode every signed-in person sees every tool of every server; an agent's own scope (experimental) still applies. See [Turn Ambit on without blocking anyone](../guides/audit-only.md).
- **Some clients already load tools only when they need them.** With such a client, a shorter list saves less.
- **Ambit sees only MCP tools that go through it.** Tools built into the agent program, and servers it reaches directly, stay in the model's context.
- **The Savings page does not count this.** It shows result compression and model routing only. See [Savings](../savings.md).
- **Fewer tokens is the smaller reason to do it.** A tool that an agent cannot see or call is also a tool it cannot use wrongly.
