- Audit searches all calls without an email: press Search with no filter to list every call of the period, newest first,
  100 to a page, with the total, Previous and Next. New filters: model, MCP server, tool, outcome (OK, refused by
  policy, failed), key, service accounts (and personal or agent keys, or sign-in tokens), next to email, agent,
  declared platform and entrance; entrance no longer needs another filter. A key is picked by its name from a list; the
  address and the API hold the key ID, and a key pasted into any field or link is refused and never sent. The whole search is in the page
  address, so it can be shared and Back works. Export CSV holds every page of the current filters (up to 10,000
  calls) and has a `call_id` column. `GET /api/audit` takes `model`, `server`, `tool`, `outcome`, `key`, `identity`,
  `protocol`, `limit` and `offset`, and answers with `total` and the `callId` of each call. See the new Audit page in the docs.
