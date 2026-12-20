---
title: "Map Ambit to SOC 2, ISO 27001 and EU AI Act controls"
description: Which controls of SOC 2, ISO/IEC 27001 and the EU AI Act Ambit's records support, and what stays your part. A mapping, not a certificate or a report.
---

# Map Ambit to SOC 2, ISO 27001 and EU AI Act controls

**The question.** Your auditor asks how you control and record what AI agents do. You need evidence that matches the controls they use.

**What this page is.** A short guide to a mapping. Ambit has no SOC 2 report and no ISO certificate, and it does not plan to get one now. It runs in your cluster, so your own audit covers it, in the same way it covers your other systems. [Compliance and audits](../compliance.md) holds the full mapping; this page shows how to use it. It is not legal advice.

## How Ambit supports a control

Ambit supports a control. It does not meet a control by itself. Your auditor judges your whole system: your identity provider, your cluster, your processes and your people. For each control the mapping names "your part", the part that Ambit cannot do for you.

| Area | Example controls | What Ambit provides | Your part |
|---|---|---|---|
| **SOC 2** | CC6.1 logical access, CC6.2 removing access, CC6.3 least privilege, CC7.2 monitoring | Access rules for groups, models and single tools, denied until a rule allows them in enforcing mode; SCIM offboarding; an Audit page, once audit is on (it is on by default, and delivery is best effort) | Your policies, your identity provider and your review of the records |
| **ISO/IEC 27001:2022** | 5.15 access control, 5.16 identity management, 5.18 access rights, 8.15 logging | The same rules and records, with an access review export for a date | The access control policy and the periodic review |
| **EU AI Act** | Article 12 record-keeping, Article 19 and Article 26(6) log keeping | With audit on (the default since 0.9.0), a record of each request that reaches a gateway, with time, caller when the credential was valid, model or tool, status and token counts when available, kept for `evidence.retention` | Deciding whether your system is high-risk, which events your system must record, and how long to keep them |

## Evidence you can export today

**Settings → Evidence export** (admins only, when `evidence.exports.enabled` is on, which is the default) makes three ZIP files, each with CSV files and a `manifest.json` that holds the number of rows, a checksum of each file and the exact query:

- **Access review** for a date: who could use what at the end of that day, from the access snapshots that Ambit kept.
- **Offboarding** for a period: each offboarding, and the calls accepted afterwards.
- **Audit log** for a period: every call the gateway recorded, refusals included.

The offboarding count and the audit log need audit on. It is on by default since 0.9.0; an install that set `evidence.enabled: false` keeps it off.

## What Ambit does not do

- It does not decide whether your AI system is high-risk under the EU AI Act, and using Ambit does not meet any duty of the Act by itself. The dates of the duties come from summaries; confirm them in the Official Journal.
- It does not map every control. The SOC 2 mapping leaves out malicious software (CC6.8) and the availability, confidentiality and privacy categories.
- It is alpha software. Read the Limits section of [Compliance and audits](../compliance.md) before you give anything to an auditor.

## Read more

- [Compliance and audits](../compliance.md): the full tables, with the evidence for each control.
- [Do a quarterly access review](../guides/access-review.md)
- [Audit AI agent tool calls](audit-ai-agent-tool-calls.md)
