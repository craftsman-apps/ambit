---
title: Ask for an MCP app and approve it
description: How a person asks for a new MCP server in the console, how an approver approves or denies the request, what Ambit records, and who may decide.
---

# Ask for an MCP app and approve it

**What you get:** any signed-in person can ask for a new MCP server (an "app"). Nothing runs and no tool is available until an approver, a different person, approves the request. The request stays as the record of who asked, who decided, and which image digest or address was approved.

**The steps, in short.** A person sends a request in the console. An approver approves or denies it. Approval creates the `Server`. An admin then writes an access rule that gives a group the tools. Until that rule exists, nobody can call the server.

## Who can do what

| Person | Ask for a server | Approve or deny | Write the access rule |
|---|---|---|---|
| Anyone signed in to the console (role `viewer`) | Yes | No | No |
| Member of the group `ambit-approvers` (role `approver`) | Yes | Yes, but not their own request | No |
| Member of the group `ambit-admins`, or the bootstrap `admin@ambit.local` (role `admin`) | Yes | Yes, but not their own request | Yes |

The roles come from groups that your identity provider sends. See "Groups and console roles" in [Install on your cluster](../install.md). Nobody can decide on their own request. This includes admins. If an admin asks for a server, another approver or admin must decide.

An admin can also **add a server directly**, with no request and no second person. It is the power an admin already has with `kubectl`, and it is recorded in Audit as `added`, with no approval. This is the way to add the first server on an install that has one admin and no other approver. See [Add a server directly](#add-a-server-directly). A person who is not an admin cannot add a server directly: the console shows them only **Request a server**, and the API refuses the call.

## 1. Ask for a server

Open **MCP servers** in the console and choose **Request a server**. The form is a page of its own, `/servers/new`, as wide as the console. Fill in the form:

![The Request a server page, signed in as a person with the role viewer. The form is filled in for a server named Jira Cloud (saved as jira-cloud) that is reached by URL, with the sign-in for each user set to Atlassian and a reason in the last field.](../assets/console/server-request-form.png)

| Field | What to enter |
|---|---|
| **Name** | Any characters, for example `Jira Cloud` or `Zürich: Kalender`, at most 100. The form shows the server name the console makes from it ("Saved as `jira-cloud`"): lowercase letters, digits and dashes, at most 40 characters. Clients see its tools as `<server name>_<tool>`. When the server name is already used, the console adds four letters or digits and says so. See [Names](../concepts.md#names-the-display-name-and-the-object-name). |
| **Where it runs** | **In the cluster, from a container image:** Ambit starts the image. Or **Already running elsewhere, reached by URL:** Ambit only connects to it. |
| **Image, pinned by digest** | For an image. It must look like `ghcr.io/org/server@sha256:<64 hex characters>`. A tag is refused, because a tag can later point to different code. |
| **Server URL** | For a server reached by URL. It must look like `https://host/path`, without a query string or fragment, and without a user name or password (`https://name:secret@host`). Plain `http` is accepted only for services inside the cluster (`*.svc`) and for `localhost`. |
| **Sign-in for each user** | Only for a server reached by URL. Choose the app connection when each person must sign in to the vendor with their own account. Admins add connections under **Settings**, **Apps** (see [App presets](../presets.md)). |
| **Transport** | `stdio` is the usual choice for an image. `streamable-http` or `sse` for a URL (a URL cannot use `stdio`). |
| **Why your team needs it** | Free text, at most 2000 characters. The approver reads it. |

Choose **Send request**. The console records your email address from your sign-in as the requester. You cannot type another name. The console then opens the **MCP servers** page, where your request shows under **Waiting for an approver**.

**The form tells you when nobody could decide.** Before you send, the form asks who else could decide. When it knows other approvers or admins, it names them ("Could decide on it: ..."). When it knows none, it shows a warning, and a request would wait:

![The Request a server page, signed in as an admin. A warning says: No one else can decide on this request. Ambit knows only people who signed in to the console in the last 90 days, and none of them is another approver or admin. Below it: You are an admin: add the server now, with no approval.](../assets/console/server-request-warning.png)

Ambit has no list of users. It knows only people who signed in to the console in the last 90 days, so an approver who has not signed in during that time is not counted. If you know that someone can approve, you can send the request anyway. An admin sees **add the server now** in the warning; anyone else is told to ask an admin to add the server, or to ask an approver to sign in once.

The form shows each mistake next to its field, with the reason, as soon as you leave the field or type a value that cannot be right. The **Send request** button stays available; when something is missing, a line under it says what ("To send the request, still to do: Name and Image"), and choosing it shows every mistake at once. The console also refuses a request, and shows its reason in the form, when:

- both an image and a URL are given, or neither;
- the image is not pinned by a digest, or the URL is not valid;
- the connection you chose does not exist.

A name that is already used is not a mistake: the console adds a short code to the server name. A name also counts as used while another person's request for it waits for an approver.

A request cannot be changed after it is sent. If something is wrong, **withdraw** the request and ask again with the corrected values (see [Withdraw a request](#withdraw-a-request)).

## 2. Approve or deny

An approver sees the request under **Waiting for an approver** on the **MCP servers** page. The card shows the name, who asked, the image digest or URL, the transport and the reason. A request that was made with `kubectl` can hold more settings, and the approval copies them all, so the card shows them too: the arguments, the environment variables (with the values as they are written; for a value from a Secret only the name of the Secret and the key), the port and the result compression. In direct mode, a request with a setting that the console does not show cannot be approved there (`409`, which names the setting).

![The MCP servers page, signed in as an approver. Under Waiting for an approver, two requests are shown: jira, reached by URL with each user signing in to Atlassian, and sentry, an image pinned by digest. Each card has a comment field and the buttons Approve and Deny. At the left, the list of servers and the Decisions list show one approved and one denied request.](../assets/console/server-request-approve.png)

Check these before you decide:

- **Image:** the digest is exactly the code that will run. Approving starts exactly this digest.
- **URL:** approving lets the gateway reach this address.
- **Reason:** does the team need it?
- **Access:** the card reminds you: "Access still needs a rule." Approval alone gives nobody the tools.

Write a comment if you want the requester to know why. The comment is optional, at most 2000 characters, and is kept with the decision. Then choose the **Approve** or **Deny** button. Each button carries the server name, for example **Approve jira**.

**Approve** creates the `Server` with the name and settings from the request. The server starts (image) or is checked (URL). Its tools are closed to everyone until an access rule exists.

**Deny** creates nothing. The request stays in the **Decisions** list with your comment.

A decision cannot be changed. If two approvers decide at the same moment, the second one gets the message "someone else decided on this request first".

Approval takes the request first and creates the `Server` second. So when a deny or a withdrawal arrives at the same moment, exactly one of them wins: either the `Server` is created and the request says **Approved**, or nothing is created and the request says **Denied** or **Withdrawn**. A deny or a withdrawal that arrives while an approval is running gets the message "this request is being approved by ... right now". If the `Server` cannot be created, the request goes back to **Waiting for an approver**. If the console stops in the middle of an approval, the request can be decided again after 10 minutes.

If the name of the server was taken by someone else after the request was sent, or a `Server` with that name was not made for this request, approval fails with "a server named ... already exists for another request; deny this request".

### GitOps mode

When the console runs in GitOps mode, approval does not change the cluster. It opens a pull request in your configuration repository with the `Server`.

- While the pull request is open, the request shows **Pull request open** with a link to it. It cannot be approved or denied again until the pull request is merged or closed.
- When someone merges the pull request, the request shows **Approved**. The `Server` appears when Argo CD applies it. The merge is a second review.
- If the pull request is closed without a merge, the request goes back to **Waiting for an approver**, with the note "pull request closed without merging". An approver can approve it again, which opens a new pull request, or deny it.
- If the console cannot reach the Git host, the request shows **Pull request state unknown** and cannot be decided until it can.
- If `servers/<name>.yaml` is already on the base branch of the repository (a pull request that was merged but not yet applied by Argo CD), approval is refused with a message that names the file, because the new pull request would replace it. The request stays waiting: wait for the sync, or deny it. The same check applies when an admin adds a server directly.

See [Install on your cluster](../install.md), section "Argo CD and GitOps".

## Add a server directly

An admin sees **Add server** as the main action on the **MCP servers** page. It opens the same page, `/servers/new`, with the same fields as the request form:

![The Add server page, signed in as an admin. The name is Time, saved as time. The server runs in the cluster from the container image of the time server, pinned by digest, with the transport stdio.](../assets/console/server-add-form.png)

Choose **Add server**. The `Server` is created at once. The console opens the quick look of the new server, and its row says **added directly** instead of an approver. The `Server` gets the annotation `ambitproject.dev/added-by` with the admin's email. Audit records `added`, with no approval, and the reason you wrote if you gave one. In GitOps mode the button opens a pull request with the `Server` instead, and the page shows its progress.

An admin can still choose **Ask for it (another approver decides)** on the same page. That is a request, and the two-person rule applies: nobody, an admin included, approves their own request.

On an install with one admin and no other approver (a local install, for example), a request from that admin can never be decided. The form warns about this before the request is sent, and the admin adds the server directly. For the first steps with the `time` server, see step 4 of the [Quick start](../quick-start.md#4-optional-an-mcp-server-that-needs-no-account).

## Withdraw a request

The person who asked can take back a request that still waits. Their card under **Waiting for an approver** shows **You asked for this, so another approver decides** and a **Withdraw** button (for example **Withdraw jira**). The **Request a server** page also lists the person's own waiting requests, each with **Withdraw**.

The request gets the decision **Withdrawn**, with the requester as the person who decided, and stays in the **Decisions** list as the record. Audit records `withdrawn`. After a withdrawal the name can be requested again. Nobody else can withdraw a request, admins included: an approver who disagrees denies it. A request that is already decided, or whose GitOps pull request is open, cannot be withdrawn.

In the **Decisions** list, the name of a request links to the server's page, section **History**, when the server exists.

## The API for these steps

The console uses these calls. They are the same for scripts.

**Add directly (admins only).** `POST /api/servers` takes the same JSON as a request (`serverName`, `displayName`, `image` or `url`, `connection`, `transport`, `reason`) and the same checks apply. For an admin it creates the `Server` at once and answers `201` with `{"name": "<server>"}`. The `Server` gets the annotation `ambitproject.dev/added-by` with the admin's email, and no `requested-by`, `approved-by`, `server-request` or `server-request-uid`. The console lists it with `addedBy` and shows no approver. The reason, if given, is kept in the Audit record. A person who is not an admin gets `403`, and the attempt is recorded as `add-refused`. In GitOps mode the call opens a pull request with the `Server` and answers `202`, as an approval does (it answers `409` when `servers/<name>.yaml` is already on the base branch); the `added` record carries the pull request link. Anyone who is not an admin keeps the rule above: they ask with `POST /api/server-requests`, and another person decides.

**What a person reads.** `GET /api/server-requests` answers a person who is not an approver or admin with their own requests only, and `GET /api/servers` with a catalogue without private fields ([What each person sees](../console.md#what-each-person-sees)).

**Approve and deny.** Each request in `GET /api/server-requests` has a `uid`, the UID of the `ServerRequest` object. `POST /api/server-requests/{name}/approve` and `POST /api/server-requests/{name}/deny` take `{"uid": "<uid>", "comment": "..."}` and require that `uid`. A call without it answers `400`; a call with the UID of another object under the same name answers `409`, because the request was replaced after the page showed it. The console sends the UID of the request that the approver read. An old page that sends no UID gets the `400` and must reload.

**Who could approve.** `GET /api/server-requests/approvers` answers `{"approvers": [{"email", "role"}]}`: the other approvers and admins who signed in to the console in the last 90 days. The person who asks is never in the list. Ambit has no list of users, so it knows only people who signed in. An empty list means nobody else is known who could decide, so a request would wait. The form uses this to warn before the request is sent, and to offer **add the server now** to an admin.

**Being approved.** While an approver's approval runs, `GET /api/server-requests` gives the request `approvingBy` (the approver's email, or `""`). The console then shows "Being approved by ..." and does not offer Approve, Deny or Withdraw; a call to one of them answers `409`. A claim that nobody finished ends after 10 minutes. If the answer to the creation of the server (or of its pull request) is lost, the console looks the object up again: it goes on when the object exists for the same request (the `Server` annotation `ambitproject.dev/server-request-uid` matches, or the pull request body carries the request UID), gives the claim back when it does not, and keeps the claim (answering `502`) when it cannot tell. A `Server` that a version before 0.11.0 made has no such annotation. It counts as the same request only when the request name, the requester and all settings are equal. Any other `Server`, or a pull request with another or no request UID, counts as another request: approval answers `409`.

**Withdraw.** `POST /api/server-requests/{name}/withdraw` (send a JSON body, `{}` or `{"comment": "..."}`; withdraw does not need the `uid`) lets the person who made a request take it back while it waits. The request gets the decision `Withdrawn`, with `decidedBy` set to the requester, and stays as the record. Nobody else can withdraw it, admins included: an approver or admin gets `403`, anyone else gets `404` as for a name that does not exist, both leave a `withdraw-refused` record, and an approver who disagrees denies. A request that is already decided, is being approved at that moment, or has an open GitOps pull request answers `409`. After a withdrawal the name can be requested again.

If an install runs the CRDs of an earlier 0.7.0 build, upgrade the `ambit-crds` chart first: the `ServerRequest` status accepts `Withdrawn` only in the new CRD.

## 3. Give a group the tools

Approval does not give anyone access. An admin writes an access rule that names the server, the groups and, if wanted, single tools. Follow step 1 of [Give an agent tools and apps](mcp-apps.md). For a server with a sign-in for each user, an admin must also choose **Use my account to read tools** on the **MCP servers** page, so that the tools are known. See [App presets](../presets.md).

## What is recorded

| Where | What it holds |
|---|---|
| The `ServerRequest` object in the namespace `ambit-system` | Spec: the server name, the full server settings (the image digest or URL, the transport, the connection), the reason, and `requestedBy`. The creation time is the time of the request. Status: `decision` (`Approved`, `Denied` or `Withdrawn`), `decidedBy`, `decidedAt`, `comment`, and in GitOps mode `pullRequest`, `pullRequestBranch` and `pullRequestBy` (the decision is set when the pull request is merged). While an approval is running, `pullRequestBy` and `decidedAt` hold the approver and the start time, with no decision. Kubernetes refuses a change of the spec and a change of a decision. The object is kept after the decision. |
| The `Server` object | The annotations `ambitproject.dev/requested-by`, `ambitproject.dev/approved-by`, `ambitproject.dev/server-request` (the name of the request) and `ambitproject.dev/server-request-uid` (the UID of the request object). The console shows them as **Approved by** and "asked for by". A server an admin added directly has `ambitproject.dev/added-by` instead. |
| The console | The **Decisions** list under the servers: who asked, who decided, the comment, and the pull request link. |
| The log of the console pod | One line for each request, approval and denial, with the request, the server, the image or URL, and the emails. One warning line for each refused attempt. |
| The **Audit** page and the ClickHouse table `otel_logs` (with `evidence.enabled: true`) | One record for each step: `requested`, `approved`, `denied`, `withdrawn`, `added` (an admin added the server directly, with no approval), `pull-request-opened` (GitOps mode), `tools-approved` and, when the server is removed, `removed` (new in 0.6.0, experimental) (written by the controller; the person is known only when the console removed it), and one for each refused attempt (`approve-refused`, `deny-refused`, `withdraw-refused`, `add-refused`, `tools-approve-refused`) with the reason. Each record has the time, the person, their console role, the server, the request, who asked, the image or URL, and the comment. Kept for `evidence.retention` (default one year), also after the `ServerRequest` is deleted. See [MCP app requests and approvals](../compliance.md#mcp-app-requests-and-approvals). |
| Kubernetes Events on the `ServerRequest` (or the `Server`, for tool approvals) | One Event for each step and each refused attempt, for example `ServerRequestApproved` or `ServerRequestApproveRefused`. Kubernetes keeps Events for one hour by default. |

Read the records with `kubectl`:

```sh
kubectl -n ambit-system get serverrequests.ambitproject.dev
```

Example output (made-up names; the columns are those of the `ServerRequest` definition):

```text
NAME              SERVER   REQUESTED BY      DECISION   DECIDED BY
jira-x7k2p        jira     user08@example.com   Approved   user10@example.com
```

To answer "who approved this server and which image?", open **Audit**, choose the search **MCP app requests and approvals**, and choose the dates. The email field is optional: with an email, the page lists the steps that person did and the steps on their requests. **Export CSV** saves the list. After approval, calls to the new server's tools appear in the search for one person, as for any other server.

```sh
kubectl -n ambit-system get events --field-selector involvedObject.name=jira-x7k2p
```

**Removing a server is not recorded on the Audit page.** The console has no action that removes an approved server. In GitOps mode you remove it with a pull request, and the Git history records it. Without GitOps you remove it with `kubectl`, and the Kubernetes audit log of your cluster records it (if your cluster has audit logging on).

## What was checked

The screenshots were made with a mocked console API and made-up data. The `kubectl` output above is an example. The audit records were checked on a kind cluster (test step 4b, part 8): a request, a refused approval by a viewer, a refused self-approval, an approval, a refused second decision and a denial each became one record in `otel_logs` and on the Audit page, and one Kubernetes Event.

## Related

- [Give an agent tools and apps](mcp-apps.md): access rules for the tools of a server.
- [App presets](../presets.md): servers that need a personal sign-in at the vendor.
- [Install on your cluster](../install.md): console roles, single sign-on and GitOps.
- [Compliance and audits](../compliance.md): how the roles and the separation of duties map to controls.
