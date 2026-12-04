- The console has a new Overview page. At the top, **Needs you** lists what needs you, one line for each kind of problem with a
  severity word (Fails now, Waits for you, Stops soon, Near limit) and one button; a calm day is one line, "Nothing needs you".
  Below it are a chart of the calls of the last 7 days (LLM and MCP tool calls, estimated cost, failed calls) and six cards
  with one status word each: Health, Models, MCP servers, Refusals and guard, Agents and keys, and Budgets. It now also shows what
  it missed before: a model or MCP server that is not ready, a part of Ambit that does not answer, agent and service account
  key problems, models and apps that were not added completely, and the server requests that wait for approvers. A new
  install sees a setup list instead of "Nothing". A person who is not an admin sees their own models, tools, connections,
  keys and agents. The menu badges and the Overview read the same list, so their counts are equal.
- `GET /api/audit` has a new filter, `guard=any`: only the calls the prompt guard acted on (rejected, would have rejected in
  audit-only mode, or masked). The Overview uses it for its count of guard findings.
