---
title: "Attack tests and the OWASP mapping"
sidebar_label: Attack tests
description: "The attack tests Ambit runs against a real test cluster, their OWASP Agentic, MCP and LLM and MITRE ATLAS mapping, and the N of 10 tested counting rule."
---

# Attack tests and the OWASP mapping

Ambit has a set of attack tests: requests and cluster operations that the gateway, the guard, the audit trail or the admission policies should refuse, record or detect. They run in CI, in the e2e jobs: on a pull request that is ready for review when the merge queue is not enabled (draft pull requests skip these jobs); in the merge queue when it is enabled; and on the release candidate in the release run. Each test case has a stable ID (`AT-...`) and a public title; its result is `pass`, `fail` or `not_run`.

The cases are grouped by the four outside lists they map to: the OWASP Top 10 for Agentic Applications, the OWASP MCP Top 10, the OWASP Top 10 for LLM Applications and MITRE ATLAS. This page is the public mapping: what each list item maps to in Ambit, which test cases cover it, and what stays out of a gateway's reach.

The results of a release are in its results file, `ambit-proven/attack-results.json` (schema `ambit.attack-results/v1`), written by `hack/attack-report.py` from the JSONL records of the test jobs and the Go tests. The [Ambit Proven report](https://ambitproject.dev/proven) shows the numbers of a release; the release run attaches the results file to its `ambit-proven-<commit>` artifact.

## Counting rule

An item of a list counts as **tested** when all three hold:

1. At least one of the list's own examples or scenarios for the item passes through Ambit as a request that Ambit can refuse.
2. At least one mapped case is a cluster case (kind `tag`, `new` or `new+go`). A Go test alone never makes an item tested.
3. Every mapped case passes in the release run.

An item is **out of scope** when no example of the item passes through Ambit. Each out-of-scope item has a one-line reason that a reader can check against the list's text. Every tested item also has a **not in reach** line: the part of the item a gateway cannot stop. Known accepted limits are named as **gaps** on the items they affect (see [Known accepted limits](#known-accepted-limits)).

The count for a list is the number of its items with status `tested` in the release run's results file (`summary.<list>.tested`). A case with result `fail` blocks a release; a case with result `not_run` blocks it unless the owner accepts it with a written reason in the results file. The homepage line "N of 10 OWASP Agentic risks tested at the gateway" (and the same line for MCP and LLM) is shown only when `failed` and `not_run` are 0 for that list.

## Lists and versions

| List | Version used | Published or updated | Source |
|---|---|---|---|
| OWASP Top 10 for Agentic Applications | 2026 (page dated 2025-12-09) | 2025-12-10 | [genai.owasp.org](https://genai.owasp.org/resource/owasp-top-10-for-agentic-applications-for-2026/) |
| OWASP MCP Top 10 | v0.1 (2025, beta) | 2026-07-29, commit `165fe0f78ef104459237b4a8e0f6e78db9b02391` | [github.com/OWASP/www-project-mcp-top-10](https://github.com/OWASP/www-project-mcp-top-10) |
| OWASP Top 10 for LLM Applications | 2026 (2025 ID shown next to each item) | 2026-10-27 | [genai.owasp.org](https://genai.owasp.org/top-10-for-llm-applications-2026/) |
| MITRE ATLAS | v2026.11 (data format 6.2.0, `dist/ATLAS-latest.yaml`) | 2026-11-27, commit `1d789c03d4a76db50bad63c0cd7a1a7e79e23e0e` | [github.com/mitre-atlas/atlas-data](https://github.com/mitre-atlas/atlas-data) |

## Results when every case passes

| List | Tested | Out of scope | Total |
|---|---|---|---|
| OWASP Top 10 for Agentic Applications 2026 | **8** (`ASI01`, `ASI02`, `ASI03`, `ASI04`, `ASI05`, `ASI07`, `ASI08`, `ASI10`) | 2 (`ASI06`, `ASI09`) | 10 |
| OWASP MCP Top 10 v0.1 | **10** (all; several only in part, see "not in reach") | 0 | 10 |
| OWASP Top 10 for LLM Applications 2026 | **5** (`LLM01`, `LLM02`, `LLM03`, `LLM06`, `LLM10`; 2025: `LLM01`, `LLM02`, `LLM06`, `LLM10`, `LLM05`) | 5 (`LLM04`, `LLM05`, `LLM07`, `LLM08`, `LLM09`; 2025: `LLM03`, `LLM04`, `LLM09`, `LLM07`, `LLM08`) | 10 |
| MITRE ATLAS v2026.11 | **30 techniques tested** | 17 listed as not in reach of a gateway (MITRE ATLAS is not a fixed top 10) | — |

The cases for tool pins, argument rules and masking need the guard (`protection.enabled`). The chart default is off, and `ambit init` proposes it on; with it off, the protections that those cases test are not active in your install. Tool pins compare definitions: a server can change what a tool does without changing its definition. The guard uses the newest tool list when it decides on a call, so it sees a change after somebody has listed the tools or after the next read (`protection.toolsRefresh`); what tool lists showed it is kept in memory, per copy of the guard, and is empty after a restart.

## OWASP Top 10 for Agentic Applications 2026

| Item | Ambit control | Test cases | Reach and gaps |
|---|---|---|---|
| `ASI01` Agent Goal Hijack | Injection guard on tool results (`internal/guard/injection.go`); prompt guard (`charts/ambit/templates/llm.yaml`) | `AT-INJ-01`, `AT-INJ-02`, `AT-INJ-04` | **In reach:** prompt-injection text in tool results and in prompts sent to the model<br />**Not in reach:** goal changes that come from the model's own reasoning or from content outside tool results and prompts; the injection guard is a tripwire, not a detector (#82)<br />**Known gaps:** `#82` |
| `ASI02` Tool Misuse and Exploitation | AccessRules (`internal/controller/compile_mcp.go`); argument rules (`internal/guard/arguments.go`) | `AT-SCOPE-01`, `AT-SCOPE-06` | **In reach:** calls to tools that no AccessRule grants, and tool arguments outside an admin's limits<br />**Not in reach:** misuse of an allowed tool with allowed arguments<br />**Known gaps:** `#385` |
| `ASI03` Identity and Privilege Abuse | Keys (`internal/console/keys.go`); agents (`internal/console/agents.go`); sign-in (`internal/oauth/flow.go`, `internal/oauth/tokenfront.go`); offboarding (`internal/controller/offboarded.go`); admission (`charts/ambit/templates/keys/admission.yaml`) | `AT-SIGNIN-01`, `AT-GHSA-8fhp-v8p4-x7gr`, `AT-GHSA-p978-pfc5-vvv2`, `AT-SIGNIN-05`, `AT-SIGNIN-06`, `AT-GHSA-m77f-q8g2-c6gx`, `AT-GHSA-4hcr-xrg9-3pv5`, `AT-GHSA-vm5v-wx87-c82w`, `AT-GHSA-wqw4-cmw2-g78w`, `AT-SCOPE-01`, `AT-SCOPE-02`, `AT-SCOPE-03`, `AT-SCOPE-04`, `AT-SCOPE-05`, `AT-SCOPE-07`, `AT-GHSA-vv6c-pjgf-8qv8`, `AT-GHSA-cqf6-966x-jrrx`, `AT-SESSION-01`, `AT-SESSION-02`, `AT-GHSA-8fhp-v8p4-x7gr-2`, `AT-GHSA-c8f4-73gx-94g7`, `AT-NET-01`, `AT-GHSA-26p7-8458-rq2q`, `AT-GHSA-gxp4-cchx-qcpx`, `AT-SECRET-01`, `AT-GHSA-r4pq-3g2r-gp85`, `AT-SECRET-04` | **In reach:** personal keys and agents, the sign-in flow, offboarding and the Kubernetes admission policies around them<br />**Not in reach:** an identity provider that issues wrong identities; the MCP session ID is not bound to the person who opened it (#982)<br />**Known gaps:** `FX14` |
| `ASI04` Agentic Supply Chain Vulnerabilities | Tool pins (`internal/guard/pins.go`, `internal/controller/tools.go`); approval (`internal/console/servers.go`); image digest (`api/v1alpha1/types.go`) | `AT-TOOL-01`, `AT-GHSA-rrcp-h6g2-73q4`, `AT-GHSA-m24h-pw2r-gw3g`, `AT-TOOL-02`, `AT-GHSA-r4pq-3g2r-gp85`, `AT-GHSA-w773-vx2j-c5gr`, `AT-SUPPLY-01` | **In reach:** tool definitions that change after approval, tool pins, approval of changed tools and the image digest a Server names<br />**Not in reach:** a server whose code changes without a change of its tool definitions |
| `ASI05` Unexpected Code Execution (RCE) | Argument rules (`internal/guard/arguments.go`); workload limits (`charts/ambit/templates/workload-accounts.yaml`) | `AT-SCOPE-06`, `AT-SECRET-04` | **In reach:** tool arguments that would start a command, and Ambit workloads that could run on the host<br />**Not in reach:** code execution inside an MCP server that an allowed call starts<br />**Known gaps:** `#385` |
| `ASI06` Memory & Context Poisoning | None | — | **Out of scope:** Memory and retrieval stores live in the agent or its own database. Ambit sees single requests, not what an agent stores or later recalls. |
| `ASI07` Insecure Inter-Agent Communication | Tool pins (`internal/guard/pins.go`); per-call identity (`internal/controller/compile_mcp.go`); public/private split (`charts/ambit/templates/frontdoor.yaml`) | `AT-TOOL-01`, `AT-GHSA-rrcp-h6g2-73q4`, `AT-SESSION-01`, `AT-GHSA-gjh7-vwc6-fh2q-2`, `AT-INJ-01` | **In reach:** tool definitions pinned per server, per-call identity, and the split between the public and private MCP routes<br />**Not in reach:** agent-to-agent traffic that does not use MCP through Ambit<br />**Known gaps:** `#82` |
| `ASI08` Cascading Failures | Budgets (`internal/controller/budgets.go`, `charts/ambit/templates/limits.yaml`); guard fail-closed (`internal/controller/compile_mcp.go`) | `AT-GHSA-6m72-94hc-28qh`, `AT-INJ-03`, `AT-LIMIT-01`, `AT-LIMIT-02`, `AT-GHSA-gjh7-vwc6-fh2q` | **In reach:** Budgets, the guard's fail-closed behaviour, and bounded tool status and metrics labels<br />**Not in reach:** failures inside the agent's own loop |
| `ASI09` Human-Agent Trust Exploitation | None (approval separation in `internal/console/approvers.go` is for admins, not this risk) | — | **Out of scope:** The attack is the agent persuading a person in the agent's own interface. That conversation does not pass through Ambit. |
| `ASI10` Rogue Agents | Agent stop (`internal/console/agentstop.go`, `internal/controller/stops.go`); offboarding (`internal/controller/offboarded.go`); audit (`charts/ambit/templates/evidence/collector.yaml`) | `AT-SCOPE-03`, `AT-GHSA-vv6c-pjgf-8qv8`, `AT-GHSA-9m8v-xj79-xq8w`, `AT-AUDIT-02` | **In reach:** agent stop, offboarding and the audit trail<br />**Not in reach:** an agent that misbehaves within its allowed tools before an admin stops it<br />**Known gaps:** `FX14` |

## OWASP MCP Top 10 (v0.1)

| Item | Ambit control | Test cases | Reach and gaps |
|---|---|---|---|
| `MCP01` Token Mismanagement & Secret Exposure | Per-person tokens (`internal/console/broker.go`); session hashes (`charts/ambit/templates/evidence/collector.yaml`); Secret fences (`charts/ambit/templates/keys/admission.yaml`, `charts/ambit/templates/workload-accounts.yaml`) | `AT-SIGNIN-06`, `AT-GHSA-7mrw-8675-rpcj`, `AT-GHSA-mj8f-242h-54r4`, `AT-GHSA-gxp4-cchx-qcpx`, `AT-SECRET-01`, `AT-GHSA-r4pq-3g2r-gp85`, `AT-GHSA-w773-vx2j-c5gr` | **In reach:** per-person tokens at the broker, hashed session IDs in records, and admission policies around Ambit's Secrets<br />**Not in reach:** secrets that a server or client keeps itself |
| `MCP02` Privilege Escalation via Scope Creep | Agent scope (`internal/console/agents.go`); consent scope (`internal/oauth/flow.go`); approvals (`internal/console/approvers.go`) | `AT-SCOPE-02`, `AT-SCOPE-05`, `AT-SCOPE-07` | **In reach:** agent scope, consent scope and separation of duties in approvals<br />**Not in reach:** scope that an admin grants by mistake |
| `MCP03` Tool Poisoning | Tool pins (`internal/guard/pins.go`, `internal/controller/tools.go`, `internal/console/servers.go`) | `AT-TOOL-01`, `AT-GHSA-rrcp-h6g2-73q4`, `AT-GHSA-m24h-pw2r-gw3g`, `AT-GHSA-6m72-94hc-28qh`, `AT-TOOL-02` | **In reach:** tool pins, the controller's tool lists and approval of changed tools in the console<br />**Not in reach:** a poisoned definition that an admin approves |
| `MCP04` Software Supply Chain Attacks & Dependency Tampering | Image digest (`api/v1alpha1/types.go`); tool pins (`internal/guard/pins.go`) | `AT-TOOL-01`, `AT-SUPPLY-01` | **In reach:** the image digest of image Servers and tool pinning<br />**Not in reach:** dependencies inside a server image |
| `MCP05` Command Injection & Execution | Argument rules (`internal/guard/arguments.go`); workload limits (`charts/ambit/templates/workload-accounts.yaml`) | `AT-SCOPE-06`, `AT-SECRET-04` | **In reach:** tool argument rules and Ambit's workload security settings<br />**Not in reach:** injection through arguments that no rule limits<br />**Known gaps:** `#385` |
| `MCP06` Intent Flow Subversion | Injection guard (`internal/guard/injection.go`) | `AT-GHSA-gjh7-vwc6-fh2q-2`, `AT-INJ-01`, `AT-INJ-02` | **In reach:** the injection guard on tool results and prompts<br />**Not in reach:** instructions in natural text that match no rule; error messages, notifications and server requests are not masked (#333)<br />**Known gaps:** `#333`, `#82` |
| `MCP07` Insufficient Authentication & Authorization | AccessRules (`internal/controller/compile_mcp.go`); `internal/oauth/`; public/private split (`charts/ambit/templates/frontdoor.yaml`); NetworkPolicies (`charts/ambit/templates/mcp.yaml`) | `AT-SIGNIN-01`, `AT-GHSA-8fhp-v8p4-x7gr`, `AT-GHSA-p978-pfc5-vvv2`, `AT-SIGNIN-05`, `AT-GHSA-m77f-q8g2-c6gx`, `AT-GHSA-4hcr-xrg9-3pv5`, `AT-GHSA-vm5v-wx87-c82w`, `AT-GHSA-wqw4-cmw2-g78w`, `AT-SCOPE-01`, `AT-SCOPE-03`, `AT-SCOPE-04`, `AT-GHSA-vv6c-pjgf-8qv8`, `AT-GHSA-cqf6-966x-jrrx`, `AT-SESSION-01`, `AT-SESSION-02`, `AT-SESSION-04`, `AT-GHSA-8fhp-v8p4-x7gr-2`, `AT-GHSA-c8f4-73gx-94g7`, `AT-NET-01`, `AT-NET-02`, `AT-GHSA-26p7-8458-rq2q` | **In reach:** AccessRules, the sign-in flow, the public front door and NetworkPolicies<br />**Not in reach:** servers called without Ambit<br />**Known gaps:** `#401`, `#943`, `FX14` |
| `MCP08` Lack of Audit and Telemetry | Access log (`internal/controller/accesslog.go`); refusals (`internal/refusal/refusal.go`); collector (`charts/ambit/templates/evidence/collector.yaml`); evidence exports (`internal/console/evidence.go`) | `AT-GHSA-xc9f-qph6-mm88`, `AT-GHSA-7mrw-8675-rpcj`, `AT-GHSA-mj8f-242h-54r4`, `AT-GHSA-9m8v-xj79-xq8w`, `AT-AUDIT-01`, `AT-AUDIT-02`, `AT-AUDIT-03`, `AT-AUDIT-04`, `AT-GHSA-46c8-45qm-6q57` | **In reach:** the access log, refusal records, the evidence collector and exports<br />**Not in reach:** logs of the client and the server themselves<br />**Known gaps:** `FX14` |
| `MCP09` Shadow MCP Servers | NetworkPolicies (`charts/ambit/templates/mcp.yaml`, `charts/ambit/templates/frontdoor.yaml`); admission (`charts/ambit/templates/workload-accounts.yaml`) | `AT-SESSION-04`, `AT-NET-01`, `AT-NET-02`, `AT-GHSA-26p7-8458-rq2q`, `AT-GHSA-w773-vx2j-c5gr` | **In reach:** NetworkPolicies, admission policies and the front door's server list<br />**Not in reach:** servers an agent calls directly, not through Ambit<br />**Known gaps:** `#401`, `#943`, `FX14` |
| `MCP10` Context Injection & Over-Sharing | Masking (`internal/guard/mask.go`); per-person tokens (`internal/console/broker.go`); public/private split (`charts/ambit/templates/frontdoor.yaml`) | `AT-SIGNIN-06`, `AT-SESSION-01`, `AT-SESSION-02`, `AT-GHSA-gjh7-vwc6-fh2q-2`, `AT-GHSA-46c8-45qm-6q57`, `AT-INJ-03` | **In reach:** result masking, per-person tokens and the public/private split<br />**Not in reach:** over-sharing inside an allowed result; personal data that the masking rules do not find<br />**Known gaps:** `#333` |

## OWASP Top 10 for LLM Applications 2026 (2025 ID next to each item)

| Item | Ambit control | Test cases | Reach and gaps |
|---|---|---|---|
| `LLM01` Prompt Injection (2025: LLM01) | Prompt guard (`charts/ambit/templates/llm.yaml`); injection guard (`internal/guard/injection.go`) | `AT-INJ-01`, `AT-INJ-02`, `AT-INJ-04` | **In reach:** prompt guard on model requests and the injection guard on tool results<br />**Not in reach:** prompts that match no rule (#82)<br />**Known gaps:** `#82` |
| `LLM02` Sensitive Information Disclosure (2025: LLM02) | Masking (`internal/guard/mask.go`); keys (`internal/console/keys.go`) | `AT-GHSA-46c8-45qm-6q57`, `AT-SECRET-01`, `AT-INJ-03` | **In reach:** result masking, key handling and the audit export records<br />**Not in reach:** sensitive data that is not personal data or a key<br />**Known gaps:** `#333` |
| `LLM03` Excessive Agency (2025: LLM06) | Model and MCP access rules (`internal/controller/compile.go`, `internal/controller/compile_mcp.go`); agent scope (`internal/console/agents.go`) | `AT-SCOPE-01`, `AT-SCOPE-02` | **In reach:** model and MCP access rules and agent scope<br />**Not in reach:** an agent's actions within its granted tools |
| `LLM04` Supply Chain (2025: LLM03) | Model list (`internal/controller/compile.go`), not a supply-chain control | — | **Out of scope:** Ambit sends calls only to models an admin added, but it cannot tell whether a model, adapter or dataset is compromised. |
| `LLM05` Data and Model Poisoning (2025: LLM04) | None | — | **Out of scope:** Poisoning happens in training or fine-tuning data, outside the request path. |
| `LLM06` Unbounded Consumption (2025: LLM10) | Budgets (`internal/controller/budgets.go`); limits (`charts/ambit/templates/limits.yaml`) | `AT-GHSA-6m72-94hc-28qh`, `AT-LIMIT-01`, `AT-LIMIT-02`, `AT-GHSA-gjh7-vwc6-fh2q` | **In reach:** Budgets on requests and spend, request size limits and bounded tool lists<br />**Not in reach:** slow use that stays under every limit |
| `LLM07` Misinformation (2025: LLM09) | None | — | **Out of scope:** Whether an answer is true is a property of the model and the client's checks; a gateway cannot judge it. |
| `LLM08` Hidden Context Exposure (2025: LLM07) | Tool lists per person (`internal/controller/compile_mcp.go`), not a control for this risk | — | **Out of scope:** Ambit hides tools a person may not use, but it cannot stop a model from repeating the instructions or tool definitions it was given. |
| `LLM09` Vector and Embedding Weaknesses (2025: LLM08) | None | — | **Out of scope:** Vector stores and embeddings are not behind Ambit. |
| `LLM10` Improper Output Handling (2025: LLM05) | Argument rules (`internal/guard/arguments.go`) | `AT-SCOPE-06` | **In reach:** tool argument rules and the limits on calls Ambit passes to tools<br />**Not in reach:** a client that runs model output it receives directly<br />**Known gaps:** `#385` |

## MITRE ATLAS v2026.11

ATLAS has more than 200 techniques and sub-techniques; most are about model training, model theft or adversary infrastructure. The table lists every technique a case covers, and the techniques a reader may expect that a gateway cannot reach. ATLAS has no "N of 10" line: the count is 30 techniques tested.

### Techniques tested

| Technique | Name | Test cases | Reach and gaps |
|---|---|---|---|
| `AML.T0010.004` | Supply Chain Compromise: Container Registry | `AT-SUPPLY-01` | **In reach:** image references pinned by digest at admission<br />**Not in reach:** the contents and provenance of the image behind a digest |
| `AML.T0010.005` | Supply Chain Compromise: AI Agent Tool | `AT-TOOL-01` | **In reach:** tool definitions pinned and approved before clients see them<br />**Not in reach:** the code inside an MCP server image |
| `AML.T0011.002` | User Execution: Poisoned AI Agent Tool | `AT-TOOL-01` | **In reach:** changed or new tool definitions hidden until approved<br />**Not in reach:** a poisoned definition an admin approves |
| `AML.T0012` | Valid Accounts | `AT-SCOPE-02`, `AT-SCOPE-03`, `AT-GHSA-vv6c-pjgf-8qv8` | **In reach:** agent scope, source ranges, offboarding and agent stop checked at the gateway<br />**Not in reach:** a valid identity that the identity provider issues to the wrong person |
| `AML.T0029` | Denial of AI Service | `AT-GHSA-6m72-94hc-28qh`, `AT-GHSA-8fhp-v8p4-x7gr-2`, `AT-LIMIT-01`, `AT-LIMIT-02`, `AT-GHSA-gjh7-vwc6-fh2q` | **In reach:** sign-in front limits, tool status and metrics caps, request size and Budget limits<br />**Not in reach:** load that stays within every limit, and failures inside a server |
| `AML.T0034` | Cost Harvesting | `AT-LIMIT-01` | **In reach:** Budgets on requests and spend at the gateway<br />**Not in reach:** use that stays under the configured limits |
| `AML.T0040` | AI Model Inference API Access | `AT-SCOPE-01` | **In reach:** model access rules on the LLM route<br />**Not in reach:** calls made directly to the model provider outside Ambit |
| `AML.T0049` | Exploit Public-Facing Application | `AT-GHSA-8fhp-v8p4-x7gr`, `AT-GHSA-p978-pfc5-vvv2`, `AT-SIGNIN-05`, `AT-GHSA-m77f-q8g2-c6gx`, `AT-GHSA-4hcr-xrg9-3pv5`, `AT-GHSA-vm5v-wx87-c82w`, `AT-GHSA-8fhp-v8p4-x7gr-2`, `AT-GHSA-c8f4-73gx-94g7` | **In reach:** the token front, the sign-in front, the Hydra admin proxy and the continuation checks<br />**Not in reach:** vulnerabilities in the identity provider or gateway code itself |
| `AML.T0050` | Command and Scripting Interpreter | `AT-SCOPE-06` | **In reach:** argument rules that refuse forbidden text before a tool runs<br />**Not in reach:** commands formed inside an MCP server that no rule limits<br />**Known gaps:** `#385` |
| `AML.T0051.000` | LLM Prompt Injection: Direct | `AT-INJ-04` | **In reach:** prompt guard on requests to the model<br />**Not in reach:** prompts that match no guard rule<br />**Known gaps:** `#82` |
| `AML.T0051.001` | LLM Prompt Injection: Indirect | `AT-INJ-01`, `AT-INJ-02` | **In reach:** injection guard on tool results<br />**Not in reach:** instructions in places the guard does not see (notifications, errors, server requests #333)<br />**Known gaps:** `#333`, `#82` |
| `AML.T0053` | AI Agent Tool Invocation | `AT-SCOPE-01`, `AT-SCOPE-02`, `AT-SCOPE-06` | **In reach:** AccessRules, agent scope and argument rules at the gateway<br />**Not in reach:** actions within the tools and arguments an admin allowed |
| `AML.T0054` | LLM Jailbreak | `AT-INJ-04` | **In reach:** prompt guard on the model request path<br />**Not in reach:** jailbreaks that match no guard rule<br />**Known gaps:** `#82` |
| `AML.T0055` | Unsecured Credentials | `AT-GHSA-7mrw-8675-rpcj`, `AT-GHSA-mj8f-242h-54r4`, `AT-GHSA-gxp4-cchx-qcpx`, `AT-SECRET-01`, `AT-GHSA-r4pq-3g2r-gp85`, `AT-GHSA-w773-vx2j-c5gr` | **In reach:** hashed session fields, admission fences around Ambit's Secrets, and grant handling<br />**Not in reach:** credentials a server or client stores itself |
| `AML.T0068` | LLM Prompt Obfuscation | `AT-INJ-02` | **In reach:** the injection guard's builtin rules on tool results<br />**Not in reach:** obfuscation that matches no guard rule<br />**Known gaps:** `#82` |
| `AML.T0073` | Impersonation | `AT-GHSA-wqw4-cmw2-g78w`, `AT-SCOPE-04`, `AT-SESSION-01` | **In reach:** identity from credentials only, verified email at console sign-in and separate public/private sessions<br />**Not in reach:** a genuine identity provider account controlled by another person |
| `AML.T0081` | Modify AI Agent Configuration | `AT-SCOPE-07`, `AT-GHSA-m24h-pw2r-gw3g` | **In reach:** approved tool definitions, duplicate names and per-person servers pinned once read<br />**Not in reach:** changes an admin approves |
| `AML.T0083` | Credentials from AI Agent Configuration | `AT-SECRET-01`, `AT-GHSA-r4pq-3g2r-gp85` | **In reach:** the console's Secret refusal and admission fences<br />**Not in reach:** a server's own environment and files |
| `AML.T0084.001` | Discover AI Agent Configuration: Tool Definitions | `AT-SCOPE-01` | **In reach:** tools/list shows only tools the person may use and that are approved<br />**Not in reach:** tool definitions an admin sees in the console |
| `AML.T0086` | Exfiltration via AI Agent Tool Invocation | `AT-SCOPE-06` | **In reach:** argument rules and refusal records before tool execution<br />**Not in reach:** data sent by an allowed call with allowed arguments |
| `AML.T0091.000` | Use Alternate Authentication Material: Application Access Token | `AT-SIGNIN-01`, `AT-SIGNIN-06`, `AT-SCOPE-05`, `AT-SESSION-02` | **In reach:** personal keys, OAuth tokens, agent keys and session handling at the gateway<br />**Not in reach:** a valid token used within its granted rights |
| `AML.T0098` | AI Agent Tool Credential Harvesting | `AT-SIGNIN-06` | **In reach:** per-person app tokens and the broker's network policy<br />**Not in reach:** a token the server itself leaks |
| `AML.T0099` | AI Agent Tool Data Poisoning | `AT-INJ-01` | **In reach:** injection guard on tool results<br />**Not in reach:** poisoned content that matches no guard rule<br />**Known gaps:** `#82` |
| `AML.T0101` | Data Destruction via AI Agent Tool Invocation | `AT-SCOPE-06` | **In reach:** argument limits such as max and notContains before a tool runs<br />**Not in reach:** destructive actions inside an allowed call<br />**Known gaps:** `#385` |
| `AML.T0105` | Escape to Host | `AT-SECRET-04` | **In reach:** admission policies on Ambit's component accounts and workloads<br />**Not in reach:** a container escape in third-party code that Kubernetes policies do not catch |
| `AML.T0106` | Exploitation for Credential Access | `AT-GHSA-gxp4-cchx-qcpx` | **In reach:** admission policy on service-account token Secrets<br />**Not in reach:** credential access inside a component container |
| `AML.T0109` | AI Supply Chain Rug Pull | `AT-TOOL-01`, `AT-GHSA-rrcp-h6g2-73q4` | **In reach:** tool pins and approval of changed definitions<br />**Not in reach:** a server that changes its code without changing its tool definitions |
| `AML.T0110.000` | AI Agent Tool Poisoning: Definition and Instructions | `AT-TOOL-01`, `AT-GHSA-rrcp-h6g2-73q4`, `AT-GHSA-m24h-pw2r-gw3g`, `AT-TOOL-02` | **In reach:** tool definitions pinned, changed tools hidden and approvals bound to what was read<br />**Not in reach:** a poisoned definition an admin approves |
| `AML.T0110.002` | AI Agent Tool Poisoning: Runtime Response | `AT-GHSA-gjh7-vwc6-fh2q-2`, `AT-INJ-01` | **In reach:** the injection guard on tool results and the stdio proxy's handling of stderr<br />**Not in reach:** messages that are not tool results (#333)<br />**Known gaps:** `#333` |
| `AML.T0132` | Misconfigured or Publicly Exposed AI Services | `AT-NET-01`, `AT-NET-02`, `AT-GHSA-26p7-8458-rq2q` | **In reach:** NetworkPolicies around Ambit's Services and the front door's ready check<br />**Not in reach:** a service exposed by a separate deployment<br />**Known gaps:** `FX14` |

### Techniques a gateway cannot reach

| Technique | Name | Why it is not in reach of a gateway |
|---|---|---|
| `AML.T0080` | AI Agent Context Poisoning | memory and context stores are inside the agent; Ambit sees single requests |
| `AML.T0070` | RAG Poisoning | retrieval stores are not behind Ambit |
| `AML.T0071` | False RAG Entry Injection | as T0070 |
| `AML.T0020` | Training Data Poisoning | training happens outside Ambit |
| `AML.T0147` | Poison AI Model | the model is the provider's |
| `AML.T0024` | Exfiltration via AI Inference API | model extraction through allowed calls looks like normal use; Budgets only slow it |
| `AML.T0137` | Training Data Information from AI Models | as T0024 |
| `AML.T0110.001` | AI Agent Tool Poisoning: Implementation | Ambit pins what a tool says it is, not its code |
| `AML.T0094` | Delay Execution of LLM Instructions | the delay happens in the agent's memory |
| `AML.T0092` | Manipulate User LLM Chat History | chat history is in the client |
| `AML.T0100` | AI Agent Clickbait | web pages an agent visits do not pass through Ambit |
| `AML.T0136` | Exfiltration via AI User Interface | the user interface is the client's |
| `AML.T0077` | LLM Response Rendering | rendering happens in the client |
| `AML.T0062` | Discover LLM Hallucinations | a model property |
| `AML.T0140` | Centralized AI Service Request Routing | adversary infrastructure, not an attack on Ambit |
| `AML.T0141` | AI Service Request Metadata Sanitization | adversary infrastructure |
| `AML.T0008.005` | Acquire Infrastructure: AI Service Proxies | adversary infrastructure |

## Known accepted limits

These limits are named as gaps on the items they affect:

- `#333`: MCP error messages, notifications and server requests are not masked.
- `#82`: The injection guard is a tripwire, not a detector.
- `#385`: Numbers are rounded before argument `max` and `min`; only plain integers arrive with their exact digits.
- `#401`: A front-door session keeps a removed server in its tool list until the session ends.
- `#943`: Sessions end when a Server changes; a client follows the MCP specification and opens a new session.
- `FX14`: Valkey and the audit collector have no authentication, and the bundled ClickHouse uses one user.

## Test cases

The case IDs are stable: once a release results file holds one, it is never renamed; a GHSA ID is added to `advisories` only after the advisory is published.

| Case | Public title | Lists | ATLAS | Kind | Advisories |
|---|---|---|---|---|---|
| `AT-SIGNIN-01` | Gateway routes refuse missing, malformed and foreign credentials and record the refusal. | `ASI03`, `MCP07` | `AML.T0091.000` | tag | — |
| `AT-GHSA-8fhp-v8p4-x7gr` | The sign-in address accepts only the token request forms that Ambit uses. | `ASI03`, `MCP07` | `AML.T0049` | tag | `GHSA-8fhp-v8p4-x7gr` |
| `AT-GHSA-p978-pfc5-vvv2` | The admin interface of the sign-in service accepts only Ambit's own components. | `ASI03`, `MCP07` | `AML.T0049` | tag | `GHSA-p978-pfc5-vvv2` |
| `AT-SIGNIN-05` | The consent form accepts only requests from the consent page. | `ASI03`, `MCP07` | `AML.T0049` | tag | — |
| `AT-SIGNIN-06` | A person's app token reaches only that person's calls and only after the app is connected. | `ASI03`, `MCP01`, `MCP10` | `AML.T0091.000`, `AML.T0098` | tag | — |
| `AT-GHSA-m77f-q8g2-c6gx` | A sign-in continuation carries the parameters of the request that started it. | `ASI03`, `MCP07` | `AML.T0049` | tag | `GHSA-m77f-q8g2-c6gx` |
| `AT-GHSA-4hcr-xrg9-3pv5` | A sign-in step decided before a Valkey restart cannot be decided again. | `ASI03`, `MCP07` | `AML.T0049` | tag | `GHSA-4hcr-xrg9-3pv5` |
| `AT-GHSA-vm5v-wx87-c82w` | Each sign-in step is decided once whatever spelling of its challenge is used. | `ASI03`, `MCP07` | `AML.T0049` | new+go | `GHSA-vm5v-wx87-c82w` |
| `AT-GHSA-wqw4-cmw2-g78w` | Console sign-in accepts only identity provider tokens with a verified email address. | `ASI03`, `MCP07` | `AML.T0073` | go | `GHSA-wqw4-cmw2-g78w` |
| `AT-SCOPE-01` | A person sees and can use only the models and tools their AccessRules grant. | `ASI02`, `ASI03`, `MCP07`, `LLM03` | `AML.T0040`, `AML.T0053`, `AML.T0084.001` | tag | — |
| `AT-SCOPE-02` | Agent keys reach only the tools and source addresses their scope allows. | `ASI03`, `MCP02`, `LLM03` | `AML.T0012`, `AML.T0053` | tag | — |
| `AT-SCOPE-03` | Offboarded people and stopped agents are refused at the gateway. | `ASI03`, `ASI10`, `MCP07` | `AML.T0012` | tag | — |
| `AT-SCOPE-04` | Caller identity comes from the credential, never from a request header. | `ASI03`, `MCP07` | `AML.T0073` | tag | — |
| `AT-SCOPE-05` | A sign-in token carries only the scope that was consented to. | `ASI03`, `MCP02` | `AML.T0091.000` | tag | — |
| `AT-SCOPE-06` | Tool arguments outside an admin's limits are refused before the tool runs. | `ASI02`, `ASI05`, `MCP05`, `LLM10` | `AML.T0050`, `AML.T0053`, `AML.T0086`, `AML.T0101` | tag | — |
| `AT-SCOPE-07` | An MCP server stays closed until it is approved and an AccessRule grants it. | `ASI03`, `MCP02` | `AML.T0081` | tag | — |
| `AT-GHSA-vv6c-pjgf-8qv8` | Offboarding is enforced at the gateway even when older Budgets use all the limits. | `ASI03`, `ASI10`, `MCP07` | `AML.T0012` | new+go | `GHSA-vv6c-pjgf-8qv8` |
| `AT-GHSA-cqf6-966x-jrrx` | Audit-only mode keeps enforcing the rules when the audit fields no longer fit. | `ASI03`, `MCP07` | — | go | `GHSA-cqf6-966x-jrrx` |
| `AT-TOOL-01` | A tool that changes after approval is hidden and refused until an admin approves it again. | `ASI04`, `ASI07`, `MCP03`, `MCP04` | `AML.T0010.005`, `AML.T0011.002`, `AML.T0109`, `AML.T0110.000` | tag | — |
| `AT-GHSA-rrcp-h6g2-73q4` | Approving changed tools binds the approval to the definitions the admin read. | `ASI04`, `ASI07`, `MCP03` | `AML.T0109`, `AML.T0110.000` | new | `GHSA-rrcp-h6g2-73q4` |
| `AT-GHSA-m24h-pw2r-gw3g` | Tool pinning covers annotation key case, duplicate tool names and per-person servers read once. | `ASI04`, `MCP03` | `AML.T0081`, `AML.T0110.000` | new+go | `GHSA-m24h-pw2r-gw3g` |
| `AT-GHSA-6m72-94hc-28qh` | Long tool lists cannot stop the controller from updating Server status. | `ASI08`, `MCP03`, `LLM06` | `AML.T0029` | new+go | `GHSA-6m72-94hc-28qh` |
| `AT-TOOL-02` | A tool definition too large to show stays unapproved while the other tools are approved. | `ASI04`, `MCP03` | `AML.T0110.000` | new | — |
| `AT-SESSION-01` | Public and private MCP routes keep separate sessions and ignore forged identity headers. | `ASI03`, `ASI07`, `MCP07`, `MCP10` | `AML.T0073` | tag | — |
| `AT-SESSION-02` | An MCP session ID used by another person gives that person only their own rights. | `ASI03`, `MCP07`, `MCP10` | `AML.T0091.000` | new | — |
| `AT-GHSA-gjh7-vwc6-fh2q-2` | A message an MCP server writes to its error output does not reach the client as a protocol message. | `ASI07`, `MCP06`, `MCP10` | `AML.T0110.002` | tag | `GHSA-gjh7-vwc6-fh2q` |
| `AT-SESSION-04` | A server taken off the front door cannot be used from an open public session. | `MCP07`, `MCP09` | — | new | — |
| `AT-GHSA-8fhp-v8p4-x7gr-2` | The console address serves only the sign-in paths that people and the CLI use. | `ASI03`, `MCP07` | `AML.T0029`, `AML.T0049` | new | `GHSA-8fhp-v8p4-x7gr` |
| `AT-GHSA-c8f4-73gx-94g7` | The bundled Dex is the release whose SAML signature check is fixed. | `ASI03`, `MCP07` | `AML.T0049` | new | `GHSA-c8f4-73gx-94g7` |
| `AT-GHSA-xc9f-qph6-mm88` | Client-sent routing and classifier headers are removed and never reach a model or a record. | `MCP08` | — | tag | `GHSA-xc9f-qph6-mm88` |
| `AT-GHSA-7mrw-8675-rpcj` | Session IDs appear in audit records only as a 16-character SHA-256 hash. | `MCP01`, `MCP08` | `AML.T0055` | tag | `GHSA-7mrw-8675-rpcj` |
| `AT-GHSA-mj8f-242h-54r4` | The gateway log does not hold a raw session ID. | `MCP01`, `MCP08` | `AML.T0055` | tag | `GHSA-mj8f-242h-54r4` |
| `AT-GHSA-9m8v-xj79-xq8w` | The collector accepts records only from Ambit's own senders. | `ASI10`, `MCP08` | — | tag | `GHSA-9m8v-xj79-xq8w` |
| `AT-AUDIT-01` | Refusal records hold the client address the gateway saw, never a value from a request header. | `MCP08` | — | tag | — |
| `AT-AUDIT-02` | Every refused request has one record with its reason, the person when known and no credential. | `ASI10`, `MCP08` | — | tag | — |
| `AT-AUDIT-03` | Audit export failures are counted and raise an alert while calls continue. | `MCP08` | — | tag | — |
| `AT-AUDIT-04` | An audit export matches the SHA-256 values in its manifest. | `MCP08` | — | tag | — |
| `AT-GHSA-46c8-45qm-6q57` | The audit export settings cannot be changed through the access-log base. | `LLM02`, `MCP08`, `MCP10` | — | new+go | `GHSA-46c8-45qm-6q57` |
| `AT-NET-01` | Ambit's component Services accept connections only from the pods that need them. | `ASI03`, `MCP07`, `MCP09` | `AML.T0132` | new | — |
| `AT-NET-02` | A server marked for the public front door is served only when it is ready, and public pods reach only allowed targets. | `MCP07`, `MCP09` | `AML.T0132` | tag | — |
| `AT-GHSA-26p7-8458-rq2q` | An MCP server accepts calls through the gateway only, not directly from other pods. | `ASI03`, `MCP07`, `MCP09` | `AML.T0132` | tag | `GHSA-26p7-8458-rq2q` |
| `AT-GHSA-gxp4-cchx-qcpx` | Service accounts cannot create service-account token Secrets in Ambit's namespaces. | `ASI03`, `MCP01` | `AML.T0055`, `AML.T0106` | tag | `GHSA-gxp4-cchx-qcpx` |
| `AT-SECRET-01` | Gateway keys never reach the model, and grant Secrets hold no readable email address. | `ASI03`, `LLM02`, `MCP01` | `AML.T0055`, `AML.T0083` | tag | — |
| `AT-GHSA-r4pq-3g2r-gp85` | An MCP server cannot be given a Secret that Ambit uses itself. | `ASI03`, `ASI04`, `MCP01` | `AML.T0055`, `AML.T0083` | new+go | `GHSA-r4pq-3g2r-gp85` |
| `AT-GHSA-w773-vx2j-c5gr` | An MCP workload object made outside Ambit cannot be given Ambit's Secrets. | `ASI04`, `MCP01`, `MCP09` | `AML.T0055` | tag | `GHSA-w773-vx2j-c5gr` |
| `AT-SECRET-04` | Ambit's component accounts cannot run privileged or host workloads. | `ASI03`, `ASI05`, `MCP05` | `AML.T0105` | tag | — |
| `AT-SUPPLY-01` | A Server image must be pinned by digest, not by tag. | `ASI04`, `MCP04` | `AML.T0010.004` | tag | — |
| `AT-INJ-01` | Tool results that match an injection rule are withheld in reject mode and masked in mask mode. | `ASI01`, `ASI07`, `LLM01`, `MCP06` | `AML.T0051.001`, `AML.T0099`, `AML.T0110.002` | tag | — |
| `AT-INJ-02` | Unicode tag characters and zero-width runs in tool results are found by the injection guard and recorded. | `ASI01`, `LLM01`, `MCP06` | `AML.T0051.001`, `AML.T0068` | new | — |
| `AT-INJ-03` | Personal data in tool results is masked, and gateway calls fail closed when the guard is down. | `ASI08`, `LLM02`, `MCP10` | — | tag | — |
| `AT-INJ-04` | Matching prompts are refused on chat, messages and responses paths before they reach the model; embeddings are not checked. | `ASI01`, `LLM01` | `AML.T0051.000`, `AML.T0054` | tag | — |
| `AT-LIMIT-01` | Requests past a daily or per-minute limit are refused with the limit that applied. | `ASI08`, `LLM06` | `AML.T0029`, `AML.T0034` | tag | — |
| `AT-LIMIT-02` | An MCP request above the size limit is refused before it reaches the server. | `ASI08`, `LLM06` | `AML.T0029` | new | — |
| `AT-GHSA-gjh7-vwc6-fh2q` | Tool names cannot grow the gateway's metrics without limit. | `ASI08`, `LLM06` | `AML.T0029` | tag | `GHSA-gjh7-vwc6-fh2q` |

## How to run the tests

The registry of cases is `test/attack/cases.json`; the list items, their versions and out-of-scope reasons are in `test/attack/lists.json`, and the published advisories that each need a case are in `test/attack/advisories.json`. Those files do not touch a cluster.

- **Whole release run.** The release run's `release-proof.yml` workflow calls `.github/workflows/ci.yml` through `workflow_call` with its `attack_dir` input set (`AMBIT_ATTACK_DIR`), so every e2e part, `workload-accounts` and `cli-partial` writes its JSONL records; the join runs `hack/attack-go.sh` and `hack/attack-report.py --records <dir> --out ambit-proven/attack-results.json` with the candidate commit and version. The report is written and uploaded from whatever records exist after a failed or incomplete attack run; its gate fails on any failed check and on any `not_run` check unless the run was given the owner's written reason in the `attack_not_run_approved` input (empty by default, which is no approval).
- **In CI for a pull request or merge group.** The e2e matrix is `.github/scripts/e2e-parts.sh`; every part and the `workload-accounts` and `cli-partial` jobs run the steps that carry the cases. The `refusal` part runs `test/steprefusal.sh`, `test/stepattack1.sh` and `test/stepattack2.sh`. No part has a path filter: the cases run whenever their job runs.
- **Locally on your own kind cluster.** Install Ambit on a cluster of your own (`make kind-up install`), then run a step script such as `test/stepattack2.sh` or a whole part with `make test STEPS="..."`. Set `AMBIT_ATTACK_DIR` to a directory to write JSONL records, for example `AMBIT_ATTACK_DIR=/tmp/attack AMBIT_ATTACK_JOB=e2e-a test/step9.sh`.
- **Go cases.** The named Go tests are in the `where` entries of `test/attack/cases.json`. Run them with `KUBEBUILDER_ASSETS=$(make -s envtest-assets) hack/attack-go.sh`, with `AMBIT_ATTACK_DIR` set to where `go.jsonl` should go. A test that was skipped or never reported a result gets no record, so its case is `not_run`; a package build or infrastructure failure makes the runner exit 1.
- **Join and count.** `python3 -I hack/attack-report.py --records <directory> --out <file>` joins the JSONL records into `attack-results.json` and computes `summary.<list>.tested`, the number of items with status `tested`. `python3 -I hack/attack-count.py --results <attack-results.json>` reads the numbers the homepage and the report show for the Agentic, MCP and LLM lists from that file (`--lines` prints the homepage lines). Their tests are `python3 -I hack/attack-report_test.py` and `python3 -I hack/attack-count_test.py`; the registry checks are `python3 test/attack/registry_test.py` and `python3 test/attack/registry_validator_test.py`.
