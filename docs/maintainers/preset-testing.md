# Preset testing (maintainers)

### The three test levels

| Level | Where it runs | Needs an account | What it checks |
|---|---|---|---|
| 1. Catalog | every CI run (`go test ./internal/presets`) | no | The catalog parses; ids are unique; URLs are valid after placeholders are filled; scopes follow RFC 6749; `setup` contains `{callbackURL}`; reserved `authorizeParams` refused; every verified preset has a `live` block. A pull request that changes a preset without raising its `version` fails. |
| 2. Contract | nightly, `.github/workflows/presets-contract.yml` | no | The vendor's server answers an unauthenticated request with 401 (or the statuses the preset lists under `contract`); published metadata still matches the preset; the token URL answers a dummy authorization-code request with a JSON OAuth error (any HTTP status; an HTML page fails). A JSON body with `code` or `message` also counts, if the status is 400 or 401 (Canva, Webex). A preset that fails two nights in a row opens one issue. |
| 3. Live | maintainer's laptop, `make preset-live` | yes, a test account per vendor | Sign-in, refresh, `initialize`, `tools/list`, and one read-only tool call. |

The contract check has three exceptions:

- A preset with `contract: { appEndpoints: true }` (Linear, Canva) is not compared with the authorization and token
  endpoints in the MCP server's published metadata. Those name the server's own registration service. The preset
  uses the endpoints of an app made in the vendor's developer portal, on purpose. Its token URL is still probed.
- A preset with placeholders (ServiceNow) is checked with the tenant in `test/presets/fixtures.yaml`. If that
  tenant's host does not exist, the result is `SKIP`, not a failure. Put a real test tenant there.
- The server may name its resource metadata on another host (Zoom does). The check follows it only over https, and only if the metadata's `resource` is the server URL or a parent of it (RFC 9728, section 3.3).
- An issuer in the metadata that differs from the authorization server URL (Webex) is printed as a note. The
  preset holds no issuer. The endpoints are still compared.

Run one preset at a time: `go run ./cmd/presetcheck contract <id>`, `make preset-live APP=<id>`. `make preset-live`
checks every verified preset. `APP=<id>` checks only that preset, updates its entry in `results.json` and marks the
file partial; the release gate refuses partial results, so run `make preset-live` without `APP` before a release.

Some vendors refuse `127.0.0.1` and `localhost` redirects (Zoom; presets with `live.tunnel`). For their browser
sign-in, start an https tunnel to `http://127.0.0.1:8765`, for example `lt --port 8765 --local-host 127.0.0.1`
(localtunnel) or `cloudflared tunnel --url http://127.0.0.1:8765`, register `https://<tunnel host>/callback` in the
vendor's test OAuth app, and paste the same address when the live check asks. The address is not saved; later
runs renew the token without a browser, so the tunnel is needed only for a new sign-in.

### Live check

- Credentials are in `~/.config/ambit/presetcheck.json`, mode 0600. They are never in Git or CI. The command
  refuses a symlink or a wider mode.
- It refuses to run with uncommitted changes under `internal`, `cmd`, `go.mod` and `go.sum`, because the result
  names a commit.
- A rotated refresh token is saved to the file before any MCP call.
- With no token, or after `invalid_grant`, it opens the browser for sign-in. The callback is
  `http://127.0.0.1:8765/callback`, or `https://127.0.0.1:8766/callback` for a preset with `live.callback:
  https` (the browser warns once about the self-signed certificate). Register that address as a second
  redirect URI in the test OAuth app.
- For a second test account (to compare tool definitions between users), use a separate browser profile so
  the vendor does not reuse the first session.
- Only the read-only tool named in `live.tool` is called.
- `test/presets/results.json` is committed. It holds the date, the commit, the catalog hash and each preset's
  result. For a failure it may hold up to 200 characters of the vendor's tool-error text. That text can
  include the test account's email address. Check it before you commit.
- `test/presets/tools/<id>.txt` lists the tool names. A change is reported, not failed.

### Google presets with an External consent screen

Run on 2026-12-14 for `google-drive`: PASS with an External consent screen in Testing state and one test user (an
account of the same Google Workspace organization as the project). The refusal of an account that is not a test user
was not run, and neither was a run through the console (issue #947). To repeat it with `make preset-live
APP=google-drive` (the callback `http://127.0.0.1:8765/callback` is accepted by Google):

1. Make a new Google Cloud project. Enable Google Drive API and Google Drive MCP API.
2. In Google Auth Platform, Audience, choose External (publishing status Testing). Add one test user: the account that
   will sign in (in the 2026-12-14 run, an account of the same Workspace organization as the project; it saw no
   unverified-app warning). Under Data Access add `https://www.googleapis.com/auth/drive.readonly`. If the console shows an error
   on a new project, reload and check whether the change was saved.
3. Under Clients, make a Web application client with the redirect address `http://127.0.0.1:8765/callback` and select
   "Use this client for an AI-powered agent". Copy `~/.config/ambit/presetcheck.json` first. In its `google-drive`
   entry, put the new Client ID and Client secret and remove `accessToken`, `refreshToken` and `expiry`.
4. Run `make preset-live APP=google-drive` and sign in as the test user. Expected: the consent page, then
   `PASS google-drive`.
5. Not run so far: remove the tokens of that entry, run the command again and sign in with an account that is not a
   test user. Expected: Google refuses it (error 403 `access_denied`). The command reports `the provider refused` if Google
   redirects back with the error, or ends with `no sign-in within 5 minutes` if it does not. The run rewrites
   `test/presets/results.json` and marks it partial; restore it with `git checkout test/presets/results.json`.
6. The limits (100 users over the lifetime of the app, 7 days) come from Google's documentation; this procedure does not
   test the 7 days.

### Release gate

`go run ./cmd/presetcheck gate` runs in the release workflow, which checks out the full history. It refuses
the release unless all of this holds:

- `results.json` is at most 7 days old and not dated in the future.
- It names a full 40-character commit id that is an ancestor of the release commit.
- Nothing under `api/v1alpha1`, `internal/console`, `internal/presets`, `cmd/presetcheck`,
  `internal/controller/tools.go`, `go.mod` or `go.sum` has changed since that commit. Test files (`*_test.go`)
  under these paths are ignored because they are not built into Ambit. The other exception is the `verified` and `verifiedOn`
  fields of the catalog.
- The catalog hash matches the one in `results.json`.
- Every preset with `verified: true` passed at its current `version`.
- These 15 of the 18 initial presets are verified: github, linear, asana, airtable, dropbox, canva, gmail,
  google-calendar, google-drive, google-docs, google-sheets, slack, zoom, hubspot, docusign.
- The clone is not shallow. Any Git error fails the gate; it never skips the check.

Setting `verified: false` is a deliberate change in Git. The release never does it.

Not verified (owner decisions: databricks and pagerduty on 2026-11-09, before 0.3.0; monday on 2026-12-17, before 0.9.0), so the gate does not require them:

| Preset | Why |
|---|---|
| databricks | The test workspace's trial ended: sign-in works, but the read-only SQL call fails with `BAD_REQUEST: The request could not be processed by the warehouse` (the only warehouse is stopped). |
| monday | The test account's trial ended: sign-in and refresh work, but the read-only call `get_user_context` fails with `The user’s monday.com trial has ended`. |
| pagerduty | A new sign-in issues a token, but `mcp.pagerduty.com` refuses it on `initialize` with `Unauthorized`. The nightly contract check still passes. Most likely the test account lost the plan or Advanced Permissions access that the MCP server needs. |

To verify one again: get a working test account, run `make preset-live APP=<id>`, set `verified: true` and
`verifiedOn`, add it back to `required` in `cmd/presetcheck/gate.go`, and run `make preset-live` before the release.

### Adding a new preset

Claude does not sign up for or sign in to vendor accounts; the maintainer does steps 2 and 5.

1. Write the entry in `internal/presets/presets.yaml` from the vendor's current documentation, without
   `verified`. Put the documentation URL in `docs`. Write `setup` steps that can be followed literally; each
   step that registers the app includes `{callbackURL}`. Choose a `live.tool` that only reads. Add the
   placeholder values for the contract check to `test/presets/fixtures.yaml`.
2. (Maintainer) Create the test account and register the OAuth app by following the preset's own `setup`
   text. Add the live callback as a second redirect URI.
3. Run `go run ./cmd/presetcheck contract <id>`. Fix the entry until there are no problems.
4. Run `go test ./internal/presets -count=1`.
5. Commit the entry as "Preset: <name> (entry, not yet live-checked)".
6. (Maintainer) Run `make preset-live APP=<id>` on a clean tree. Expected: `PASS <id>`, and
   `test/presets/tools/<id>.txt` written.
7. Set `verified: true` and `verifiedOn: <date>`. Both are left out of the catalog hash, so the live result
   stays valid. Add the vendor's row to the table below. Commit with `test/presets`.
8. If a vendor refuses access (Canva) or its server does not work with a
   company-registered client, stop, write the reason in this file, and tell the product owner. Whether the gate
   still requires that preset then needs a decision (as for Databricks and PagerDuty above).

Changing an existing preset needs a higher `version`; CI checks this.
