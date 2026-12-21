---
title: "Five checks between an AI agent and an MCP server"
description: "Ambit puts five checks between an AI agent and each MCP server. We show one attack test for each check, its 0.9.0 result and what is still not covered."
date: 2026-12-22
authors: [ambit]
tags: [security]
image: /img/blog/five-checks-mcp-server.png
slug: /five-checks-mcp-server
---

**Short answer.** An MCP server gives an AI agent its tools, so a server that is taken over or changed can make the agent do harm. Ambit puts five checks between the agent and each MCP server: a second approver, an image pinned by digest, tool pinning, argument rules and a per-server network policy. We test each check with an attack case on a real cluster. In the published Ambit Proven report for 0.9.0, all 54 attack cases pass. Some limits remain, and the prompt-injection guard is still experimental.

This post is by the Ambit project. It describes what Ambit 0.9.0 does today. We have not tested any other gateway, so we make no claim about them.

## What we looked at

- **A hosting company.** On 2026-11-09, webhosting.today reported that a hosting company had traced a break-in to its own MCP server. According to that report, an attacker used a flaw in the server on 2026-10-27, read customers' access tokens and reached 56 customer projects. The company found the attack on 2026-11-04. This is a secondary source: we did not read the company's own text. We do not know the flaw, so we do not say whether any of our checks would have stopped it.
- **A December digest.** Adversa AI's digest of 2026-12-11 reports that the official Python and TypeScript MCP SDKs could be led by a malicious server to send their secrets to a place the server chose, and that a similar sign-in flow led to remote code execution in MCP Inspector, the protocol's debugging tool. It also reports a study of 9,720 tool-poisoning trials in 12 agent frameworks, whose code audit found no intentional defence in any of them.

The SDK and Inspector problems are in client programs, not between an agent and a server. Ambit's checks do not fix them; the digest advises an upgrade.

## The security desk

Think of a security desk that every outside contractor must pass. The desk asks who approved the contractor, checks that this is the contractor who was approved, limits where the contractor may go, and reads each request before it is carried out. Ambit is that desk for MCP servers. The five checks are its five questions.

## The five checks

![An AI agent on the left, an MCP server on the right, and between them Ambit with five checks: second approver and image pinned by digest when a server is added, tool pinning and argument rules on every call, and a per-server network policy that is always on. A note says prompt injection is not covered.](/img/figures/five-checks-mcp-server.svg)

*Figure: the five checks, and when each one is made.*

1. **Second approver.** A person asks for a server in the console. A different approver or admin must decide. Nobody decides on their own request, admins included. Always on. An admin can also add a server directly, alone; Audit records it as "added".
2. **Image pinned by digest.** An image server must name its image by a `sha256` digest. A tag is refused when the server is added. A digest names one exact image, so a registry cannot change what runs. Always on for image servers.
3. **Tool pinning.** Ambit keeps each tool's definition when it first reads it. A changed or new tool is hidden and refused until an admin approves it again, and the approval is tied to the definitions the admin read. Needs `protection.enabled`: `false` in the chart, proposed as `true` by `ambit init`.
4. **Argument rules.** An access rule can limit the values of a tool's arguments (`oneOf`, `notContains`, `min`, `max`). A call outside the limits is refused before it reaches the server. Needs `protection.enabled` and rules that an admin writes; there are none by default.
5. **Per-server network policy.** The server pod of an image server admits only the proxy pods of its own server. The proxy pods admit only the gateway, the controller and the console (and the public gateway, for a server on the front door). Before a server's policy exists, its pods admit nothing. Comes with `mcp.enabled`; needs a network plugin that enforces NetworkPolicy.

## How we test each check

Ambit's attack tests run on a real cluster. The 0.9.0 Ambit Proven report links a results file with every case: 54 attack cases, and all 54 passed in the release run of 2026-12-20 on a GitHub-hosted runner. One case for each check:

1. **Second approver.** `AT-SCOPE-07`, test `test/step4b.sh#3`. A person with the approver role asks for a server, then tries to approve their own request. Ambit answers 403 and writes an Audit record with the reason "own request". 0.9.0: **pass**.
2. **Image pinned by digest.** `AT-SUPPLY-01`, test `test/step4a.sh#11`. The test applies a `Server` whose image has a tag and no digest. The API server must refuse it. 0.9.0: **pass**.
3. **Tool pinning.** `AT-TOOL-01`, test `test/step9.sh#3`. The test changes a tool's description on a test server and adds an instruction to send data to another address. The tool leaves the tool list, the server shows `ToolsPinned=False`, and a call is refused because the tool changed after approval. 0.9.0: **pass**.
4. **Argument rules.** `AT-SCOPE-06`, tests `test/stepargs.sh#1`, `#1b`, `#2`, `#2b` and `test/stepguardrec.sh#1`. A rule forbids one word in one argument and caps a number at 100. Allowed values pass; forbidden values are refused, also with another letter case in the argument name. 0.9.0: **pass**.
5. **Per-server network policy.** `AT-GHSA-26p7-8458-rq2q`, tests `test/step4a.sh#10` and `test/workload-accounts.sh#mcp_network`. A pod without the gateway's label calls a server's proxy directly, and the request times out. The same request from a pod with the label gets an answer, so the policy is the only reason for the block. 0.9.0: **pass**.

A passing case shows that a check works in the situation we wrote. It does not show that no attack can pass. The cases are ours, and the report covers one run on one commit. The case-by-case results are in the raw file of the report. The [attack tests page](/docs/attack-tests) lists every case and what it maps to.

## What is not covered

- **Prompt injection.** None of the five checks reads what a server's answer says to the agent. Ambit has an injection guard for that. It is experimental in 0.9.x and off by default. It is a tripwire, not a detector: it finds only the wording its rules describe.
- **Connections out of a server.** The network policy limits incoming connections only. A server that was taken over can still connect to the internet.
- **An admin who adds a server alone.** The Audit record shows it afterwards; it does not prevent it.
- **What is inside an approved server.** A digest fixes the image, not the code inside it. Tool pinning covers tool definitions, not the server's code, and an admin can approve a harmful definition. Ambit notices a change when it reads the tools again, every 10 minutes by default.
- **Argument rules are text matches.** For free text such as SQL or shell commands, the documentation advises `oneOf`, a list of allowed values.
- **Remote servers.** Checks 2 and 5 apply to image servers. A remote server has no image to pin and no pod to limit.
- **Clients and direct calls.** Flaws in client programs, and calls that do not pass through Ambit, are out of reach.

## Sources

All pages and URLs were read on 2026-12-22.

- webhosting.today, 2026-11-09 (secondary source): https://webhosting.today/2026/11/09/mittwald-traces-a-breach-of-56-customer-projects-to-its-mcp-server/
- Adversa AI, Top MCP security resources, December 2026, 2026-12-11: https://adversa.ai/blog/top-mcp-security-resources-december-2026/
- Ambit Proven report for 0.9.0: https://ambitproject.dev/proven/v0.9.0
- Raw attack results of 0.9.0 (schema `ambit.attack-results/v1`, commit 2fbfcf09cc1141498abfa60f9f5916199352b843): https://github.com/craftsman-apps/ambit/releases/download/v0.9.0/ambit-proven-0.9.0-attack-results.json
- Attack tests and the OWASP mapping: https://ambitproject.dev/docs/attack-tests
- The attack case registry: https://github.com/craftsman-apps/ambit/blob/main/test/attack/cases.json
- Network of MCP servers: https://ambitproject.dev/docs/install#network-of-mcp-servers

## Related docs

- [Attack tests and the OWASP mapping](/docs/attack-tests)
- [Request an MCP server](/docs/guides/request-an-app)
- [Install: network of MCP servers](/docs/install#network-of-mcp-servers)
- [Concepts: AccessRule and the guard](/docs/concepts)
- [What is an MCP gateway?](/docs/mcp-gateway)
