# Website structure study: simple home, one page per subject, Ambit Proven page

2026-12-21, round 2 on 2026-12-22 · Proposal for the owner to approve. Nothing is built and the live site is unchanged.
Round 2 (your feedback on round 1) comes first; round 1 follows.
Mockups: `home.html`, `proven.html`, `subject.html` (open `index.html`). They use real copy, the real numbers of the
v0.9.0 report (`site/src/data/proven/0.9.0.json`) and the site's fonts and colors. Yellow boxes in the mockups are
notes for you, not page text.

## Round 2 (2026-12-22): answers to the owner's feedback on round 1

Round 2 changes the home and the navigation. The other round-1 sections below stay valid unless this section says
otherwise. Files: `home.html` (new home), `subject.html` (new breadcrumb), `home-research.md` (the research),
`research-shots/` (screenshots).

### R2.1 The new home in numbers

The new home has about a third of round 1's words. All three columns were counted with the same script: visible words
only, without the menu, the footer and the yellow notes (method in `home-research.md`).

| | Live home | Round 1 mockup | Round 2 mockup |
|---|---|---|---|
| Sections | 18 | 6 | **5** |
| Words in total | 6,078 | 1,599 | **592** |
| Words on the first screen (1440 × 900) | 379 | 182 | **96** (38 of them are diagram labels) |
| Sentences per section | up to 10 | 2 to 6 | 0 to 2 |

- **Target:** about 600 words in total, the number that Linear (552) and Grafana (655) use. These two homes read most
  easily of the 10 researched and still explain a technical product.
- Round 1 gave "about 6,200" and "about 1,600" words. Those counts read the HTML source, which includes the closed
  FAQ answers. The new counts include only the text that a reader sees.

### R2.2 What the research found (details and sources: `home-research.md`)

| Product | Sections | Words: first screen / total | Main proof on the home |
|---|---|---|---|
| Supabase | 10 | 89 / 1,061 | Logos, customer stories, GitHub stars |
| Grafana | 11 | 65 / 655 | Logos, compliance badge row, Gartner |
| Tailscale | 7 | 118 / 1,240 | "60,000 businesses", three numbers, logos |
| Vercel | 5 | 32 / 196 | Logos, two customer cases |
| Linear | 9 | 79 / 552 | Logos, quotes |
| Cloudflare AI Gateway | 8 | 86 / 1,026 | Two customer quotes |
| Kong | 11 | 89 / 844 | Logos, Gartner, customer numbers |
| Portkey | 15 | 44 / about 1,300 | Logos, usage numbers, Gartner, quotes |
| LiteLLM | 12 | about 65 (hero) / 2,178 | GitHub stars, logos, benchmark tiles |
| Temporal | 14 | 76 / 992 | Logos, customer videos, "9 years in production" |

1. The first screen is a headline (2 to 10 words), one sentence, two buttons and one picture. None of the 10 has a
   definition paragraph or fine print there.
2. These homes have many sections, with few words in each: one heading, at most two sentences, one picture, one link.
3. They show proof instead of describing it: logos, large numbers, badge rows, benchmark tiles. Ambit has no logos to
   show. It uses its real proof, the Ambit Proven marks and the runner numbers, in the form of Grafana's badge row
   and LiteLLM's benchmark tiles.
4. Each section has one link to a details page.
5. None of the 10 has a top-level "Features" menu. Companies with one product put the feature pages inside one
   "Product" or "Platform" menu, under group headings (Linear, Tailscale).

### R2.3 The new home: 5 sections

| # | Section | Words | Content | Taken from |
|---|---|---|---|---|
| 1 | What Ambit is (first screen) | 120 | Release line, the headline in two colors, "Open source. No paid edition.", the sub-line, two buttons, the Ambit Proven result in one line, the call diagram (labels only), one line with the five parts and a link to /stack | LiteLLM and Cloudflare (a diagram on the first screen), Supabase (two-color headline) |
| 2 | Why you need it | 134 | One heading and four cards, one per feature: a question, a one-line answer and the link to the feature page | Linear (each feature section links to its page) |
| 3 | How Ambit is different | 147 | One sentence, the compact table (5 rows, Ambit and 5 others), a link to the sources | Kept from round 1 (owner decision), shorter cells |
| 4 | Ambit Proven | 114 | One sentence, the v0.9.0 result, the 7 marks (label and value), 2 runner numbers, 2 buttons | Grafana (badge row), LiteLLM (benchmark tiles) |
| 5 | Start | 77 | Two short terminal cards and the alpha status line | Kept, shorter |

Kept as you decided before: the headline "The AI gateway stack for enterprises." with "Assembled, tested and
security-reviewed." and "Open source. No paid edition.", the sub-line, the blue call diagram, the compact comparison
table, the name Ambit Proven, and term notes.

Every sentence is still true today. Each one is a shorter form of a round-1 sentence, and the round-1 sentences were
checked against the live site and the docs from 2026-12-17 to 2026-12-21. The two runner numbers (0.8 to 1.5 ms added
to a model call at the median, and 400 requests per second) come from the v0.9.0 report.

**Where the removed text goes**

| Removed from the home | Goes to |
|---|---|
| The definition paragraph ("Ambit installs a complete AI gateway...") | The term note on "AI gateway" in the headline, the diagram, and /stack |
| The description under each of the five controls, the "refused call" line, the audit-only caption | The four feature pages |
| The "today" and "with Ambit" lines of the question cards | Block 2 ("the problem") of each feature page |
| The box "The parts are free. The joins are the work." | One sentence in section 3; the full text on /stack |
| "When you do not need Ambit" | The top of /compare |
| The line under each Ambit Proven mark, the "9 more checks" card | The term note on each mark; /proven |
| The 8 link cards | The Product menu, and the 4 feature cards in section 2 |
| The `ambit local up` output, the Windows install line, the install times | /docs/quick-start |
| The list of experimental parts in the status box | The "experimental" tags in the diagram and on the cards; /security |

### R2.4 Navigation: Product and Features

You are right: Agent control; Models, tools and budgets; Audit trail; and Sign-in and offboarding are features of one
product, not products. Two ways to name them correctly:

```
A (recommended): one Product menu with two groups

Top bar:  [Ambit] alpha   Product ▾   Ambit Proven   Docs   Releases   Blog             GitHub   [Get started]

Product ▾   FEATURES                                WHAT AMBIT IS
            Agent control                           The stack
            Models, tools and budgets               Compare
            Audit trail                             Security and status
            Sign-in and offboarding

B: two menus

Top bar:  [Ambit] alpha   Product ▾   Features ▾   Ambit Proven   Docs   Releases   Blog    GitHub   [Get started]

Product ▾    The stack · Compare · Security and status
Features ▾   Agent control · Models, tools and budgets · Audit trail · Sign-in and offboarding
```

- **A. One "Product" menu with a "Features" group and a "What Ambit is" group (recommended).**
  - The top bar keeps 5 items.
  - A visitor sees all 7 pages with one hover or tap.
  - It is the pattern of the researched sites: Linear groups its feature pages inside "Product", and Tailscale puts
    "Features" and "Compare Tailscale" inside "Platform".
  - The cost: the word "Features" is visible only after the menu opens.
- **B. Two menus, "Product" and "Features" (your example).**
  - "Features" is visible in the top bar.
  - The top bar has 6 items, and the "Product" menu holds only 3 pages.
  - None of the 10 researched sites has a top-level "Features" menu.
- **C. One flat "Features" menu, with no Product menu.** The stack, Compare and Security move to the footer. The top
  bar is shortest, but the page that explains what Ambit is made of has no place in the menu.

Both A and B are in the mockups. The button in the yellow bar switches between them; screenshots of both are in
`research-shots/ambit-round2-navA.jpg` and `research-shots/ambit-round2-navB.jpg`.

The same in both versions:

- "Releases" returns to the top bar, as you listed. "Compare" moves into the Product menu, where Tailscale puts it.
- Footer columns: Product (The stack, Compare, Security and status) · Features (the four feature pages) · Proof
  (Ambit Proven, the newest report, Compliance mapping) · Learn · Project.
- The breadcrumb on a feature page reads "Ambit / Features / Agent control".
- On a phone, the Docusaurus side menu shows the same groups.
- Docusaurus can build both versions:
  - The built-in dropdown accepts `type: 'html'` items, which can serve as the group headings.
  - The two columns of A need only CSS.
  - B uses two built-in dropdowns.

### R2.5 Kept as agreed

`/proven` shows the overview, and each report keeps `/proven/vX.Y.Z` (D2, agreed by you). There is no change from
round 1.

### R2.6 Decisions still open (my recommendation is unchanged)

| # | Question | Recommendation | Why |
|---|---|---|---|
| D1 | How to explain technical words | **A. Term note:** a dotted underline; tap, click or hover opens one plain sentence | Marks and tables stay short; one pattern on every page |
| D3 | Which "time Ambit adds" number | **A. Only the Ambit Proven runner numbers,** as a range: "0.8 to 1.5 ms added to a model call, median" | One number per claim, measured again for each minor release; the laptop number stays in the docs |
| D4 | The Ambit Proven sentence | **A. "Every minor and major release is Ambit Proven."** | "Every release" becomes false when 0.9.1 is released |
| D5 | Which pages | **A, renamed:** 4 feature pages, plus The stack, Compare, and Security and status | Each page has enough content for the 7 blocks |
| D6 | Obot in the home table | **A. Keep Obot** | It is the closest project; leaving it out looks like hiding it |
| D7 | Page addresses | **A. Short:** `/agent-control`, `/access`, `/audit-trail`, `/sign-in`, `/stack`, `/compare`, `/security` | Easy to say and link; a `/features/` folder adds nothing for a reader |
| D8 | Term notes in the docs | **A. Website pages first, then the docs,** from the same terms file | The docs step does not delay the new home |
| D9 (new) | Navigation | **A. One Product menu with a Features group** (R2.4) | It matches the researched sites, and the top bar keeps 5 items |

### R2.7 Found in round 2

- **A layout rule can show a closed term note.**
  - A term note inside a box whose CSS sets `display` on all its `span` elements stays visible, even when it is
    closed. The new home's number tiles had this.
  - Fix in the mockups: one rule in `src/base.css`, `.tn:not(:popover-open){display:none !important}`, so a closed
    note is always hidden.
  - The real site needs the same rule (build plan, step 1).
- **The live home's first screen has 379 words.** That is four times the researched middle value (about 70).

---

The sections below are round 1 (2026-12-21).

## 0. Summary

- **The home is too long.** Today it has 18 sections (the headline and 17 headings below it) and about 6,200 words (FAQ answers included). The new home has 6
  sections and about 1,600 words. It answers three questions: what Ambit is, why it is needed, and how it is different. Every
  other subject is one link to its own page.
- **New pages, one per subject:** Agent control; Models, tools and budgets; Audit trail; Sign-in and offboarding; The stack;
  Security and status; Compare. The text and screenshots that leave the home go to these pages.
- **A real Ambit Proven page at `/proven`:** why it exists, every check explained (what it is, what it proves, what it
  does not, the tool), the result of each release, the numbers measured on a GitHub-hosted runner, and the upstream parts
  with their open security fixes. Each release report stays at `/proven/v0.9.0`.
- **One way to explain technical words, on every page: the term note.** A word with a dotted underline; tap, click, Enter or
  hover opens one plain sentence. All notes come from one terms file, so a word has the same note on every page.
- **8 decisions for you** (section 7). Each one has a recommendation.

## 1. Site map

| Page | Address | Its one job | New or changed | Built from |
|---|---|---|---|---|
| Home | `/` | In under a minute: what Ambit is, why it is needed, how it differs. Then one link per subject. | Changed: 18 sections → 6 | The live home, shortened |
| Agent control | `/agent-control` | An owner, a key and allowed tools for each agent; stop it on every gateway, with proof. | New | Home: "01 Agents", "04 See the console", the stop timeline of "06 Measured", 2 problem cards |
| Models, tools and budgets | `/access` | Access rules from company groups; denied unless allowed; MCP servers asked for, approved by a second person, pinned by digest; the guard; daily budgets. | New | Home: "02 Tool calls", stack rows Traffic, MCP servers and Budgets, the "MCP server from the internet" card |
| Audit trail | `/audit-trail` | Every call recorded, refusals too; no content unless an admin opens a capture window; sessions and replay; evidence ZIP files; copy to your SIEM. | New | Home: "03 Evidence", "New in 0.8.0" (sessions, capture), the auditor card |
| Sign-in and offboarding | `/sign-in` | Company sign-in through Dex; personal and agent keys; one address, one account; a leaver's sessions, keys and agents end. | New | Home: stack row Sign-in, the departure card, the offboarding control |
| The stack | `/stack` | The open-source parts with the version of each in this release, the joins Ambit tests, the seven by-hand jobs, what is on by default, how it is deployed. | New | Home: "Assembled for you", "The parts are free", "05 Deploy" |
| Security and status | `/security` | Alpha and experimental status; the eight controls a security review asks for; how to verify a release; how to report a problem. | New | Home: "07 Security" with "Honest status", the "Secure" quality |
| Compare | `/compare` | The two full comparison tables with dated sources; links to `/docs/compare/*`. | New | Home: "A part, a stack, or a cloud service" |
| Ambit Proven | `/proven` | Why it exists, every check explained, results by release, runner numbers, upstream parts. | Changed: today an alias of the newest report | Home: "Checked, not just assembled" (qualities, growth, how counted), the report |
| Ambit Proven report | `/proven/v0.9.0` | Every number of one release, with the raw files. | Unchanged | — |
| Glossary | `/glossary` | Every term note on one page, A to Z; each note links here. | New | `terms` file |
| Docs | `/docs` | How to install, configure and run Ambit. | Unchanged | — |
| Blog | `/blog` | Posts; release posts have the tag "release". | Unchanged | — |
| Releases | `/releases` | The changelog, one entry per version. | Unchanged (leaves the top bar) | — |
| FAQ | `/faq` | All questions and answers. | Unchanged (leaves the home) | — |
| What we believe | `/why` | Alias of the post "What we believe". | Unchanged | — |

## 2. Navigation

```
Top bar:  [Ambit] alpha   Product ▾   Ambit Proven   Compare   Docs   Blog            GitHub   [Get started]

Product ▾  Agent control              An owner, a key and allowed tools for each agent; stop it
           Models, tools and budgets  Access rules, MCP servers, approval, daily budgets
           Audit trail                Every call recorded, refusals too; no prompts stored
           Sign-in and offboarding    Company sign-in; leavers lose keys and agents
           The stack                  The open-source parts, their versions, the joins
           ─────────────────────────
           Security and status        Alpha status, verify a release, report a problem

Footer:   Product (the 5 subject pages) · Proof (Ambit Proven, newest report, Security and status, Compare,
          Compliance mapping) · Learn (Quick start, Docs, What is an MCP gateway?, Blog, FAQ, Glossary) ·
          Project (GitHub, Releases, Changelog, License, Security policy)
```

Changes from today's top bar (Docs, Agents, Compliance, Releases, Blog): "Agents" and "Compliance" pointed into the docs;
they become the Product menu and the footer. "Releases" moves to the footer, because release news is in the Blog (posts with
the tag "release") and `/releases` keeps the changelog. Docusaurus has the dropdown built in (`type: 'dropdown'`). On a phone, Docusaurus shows the same items in its side menu; the mockups do not draw that menu.

## 3. Where each section of the live home goes

| # | Live home section (heading) | Goes to | What changes |
|---|---|---|---|
| 1 | Hero: headline, definition, audience, buttons, `ambit local up` terminal | Home §1 | Headline and both binding lines unchanged. The definition is rewritten in plain words. The terminal moves to Home §6. New: an "Ambit Proven · v0.9.0" card beside the headline. |
| 2 | What Ambit does with every call (call diagram) | Home §1 | Kept ("signal path"), with shorter labels. |
| 3 | Assembled for you, never hidden from you (stack table, joins, defaults) | `/stack` | Home keeps one sentence naming the parts and a link. |
| 4 | The parts are free. The joins are the work. (7 jobs, "When you do not need Ambit") | Home §2 (short form), `/stack` (7 jobs), Home §3 ("When you do not need Ambit") | |
| 5 | Checked, not just assembled. (marks, four qualities, growth, how counted) | Home §4 (marks only), `/proven` (the rest) | "Every release is Ambit Proven" → "Every minor and major release is Ambit Proven" (decision D4). |
| 6 | Each one needs several layers to work together. (5 problem cards) | Home §2 (3 cards), `/agent-control` (2), `/access` (1) | |
| 7 | A part, a stack, or a cloud service. (2 tables) | Home §3 (one compact table, 5 rows), `/compare` (both full tables with sources) | |
| 8 | Try a local test install on a laptop. Then put it on your cluster. (3 cards) | Home §6 (2 cards) | The card "With an AI coding agent (planned page)" is dropped until that page exists. |
| 9 | Questions people ask (FAQ) | `/faq` | Leaves the home. |
| 10 | New in 0.8.0 | Dropped | Out of date since 0.9.0. Release news is in Blog posts with the tag "release". Sessions and capture move to `/audit-trail`. |
| 11 | 01 Agents | `/agent-control` | |
| 12 | 02 Tool calls | `/access` | |
| 13 | 03 Evidence | `/audit-trail` | |
| 14 | 04 See the console (stop in three steps) | `/agent-control` | |
| 15 | 05 Deploy | `/stack` | Its terminal repeats the hero terminal; one copy is kept on the home. |
| 16 | 06 Measured | `/agent-control` (stop timeline), `/proven` (time added) | The laptop latency numbers leave the site pages (decision D3). |
| 17 | 07 Security (controls, honest status) | `/security` | Home §6 keeps one status line. |
| 18 | Final call (Run the local test install) | Home §6 | |

**Dropped completely:** "New in 0.8.0"; the planned AI-agent install card; the second copy of the `ambit local up` terminal.
Nothing else is deleted: every other block moves to a subject page.

**The new home, 6 sections** (`home.html`): (1) What Ambit is, with the call diagram and the Ambit Proven card;
(2) Why you need it: three questions, then "The parts are free. The joins are the work."; (3) How Ambit is different:
the compact table and "When you do not need Ambit"; (4) Ambit Proven: the seven marks, each with one line on what it
means; (5) one link per subject; (6) Start: laptop and cluster, and one status line.

## 4. The subject page template

Every subject page uses the same seven blocks, in this order (`subject.html` shows Agent control):

1. **Header:** the promise in one line, one plain paragraph, the four main points, one picture (console screenshot or diagram).
2. **The problem:** one or two questions that a named role asks, "today" against "with Ambit".
3. **How it works:** one diagram or illustration in the "signal path" style.
4. **The main task, step by step,** with measured numbers where they exist, and where they were measured.
5. **The details a buyer compares** (for Agent control: person mode and itself mode).
6. **What it does not do:** the limits, in plain words.
7. **Try it:** quick start, docs links, related subjects.

A subject page explains; the docs page has the full detail. A subject page links to the docs instead of copying them, so
there is one place to update.

## 5. The Ambit Proven page

`/proven` becomes an overview (`proven.html`); each release keeps its report page (`/proven/v0.9.0`). Sections:

1. **Header** with the badge "Ambit Proven · v0.9.0", the newest result (11 passed, 3 warnings, 0 failed, 1 not run) and the reason for each warning.
2. **Why it exists,** in four rules: outside tools and public standards; the pipeline writes the report; a failed check stops the release; minor and major releases only (patch releases are still signed, get an SBOM and are scanned).
3. **Results by release:** one row per minor or major release. A patch release row says "Uses the report of v0.9.0". The growth counts (step scripts, Go test files, advisories) move here from the home.
4. **The checks, explained:** 16 cards in four groups (Secure, Measured, Reliable, Current). Each card: what it is, what it proves, what it does not, the result in v0.9.0, the tool with a link, and a command to run it yourself where one exists.
5. **Measured on a GitHub-hosted runner:** the label in large type, the machine (4 vCPU, 15 GiB, kind v0.33.0, Kubernetes v1.37.0), the link to the release run, then the tables: time added (with v0.8.3 for comparison), breaking point, pods stopped under load, upgrade and rollback.
6. **Upstream parts and security fixes:** our rule (High or Critical within 7 days, Medium within 30 days, day 0 = upstream's fixed release) and one row per upstream project: pinned version, newest patch of its line, newest upstream, open advisories, accepted image findings, state.
7. **Not covered yet:** Gateway API conformance (next), independent security audit (later).

Two changes to how the report data is shown, proposed in the mockup:
- **Gateway API CRDs** are shown as "Behind" in the report, but v1.7.1 is the newest release. The cause is an open advisory
  (GHSA-mgfg-vvp2-32xf, High, published 2026-12-18) with no upstream fix. The mockup uses the label "Waiting on upstream".
- **Accepted image findings** (Trivy: 4 High in Dex, 13 High in Ory Hydra, accepted until 2027-01-31) are shown in the
  upstream table too, so one row shows everything that is open for a part.

All numbers on the page are read from `site/src/data/proven/<version>.json`; nothing is typed by hand. The page names only
advisories and findings that are already public on the report page and on GitHub.

## 6. Term notes: the one pattern for technical words

**The rule.** The first time a technical word appears on a page, it has a dotted underline. Tap, click, Enter or mouse
hover opens a note with the term's name and one or two plain sentences, and a link "All terms" to `/glossary`. Later uses
on the same page are plain text. Esc or a tap outside closes the note.

**Why this pattern.** It works in every place where a term appears: running text, tables, mark cards, diagrams and
headlines. A sentence in the text (option B) does not fit in a mark that has room for five words, and a "What is this?" box
(option C) puts the explanation away from the word. The note costs no space for readers who know the word, and the
`/glossary` page shows all notes for readers who want to read them in one place.

**Rules for the build.**
- One terms file (`site/src/data/terms.ts`) holds every note. A page uses `<Term id="slsa">SLSA</Term>`; the build fails
  on an unknown id. The mockups are built the same way from `src/terms.json` (64 terms).
- A term inside a link is not allowed (a button inside a link is invalid HTML); the mockup build already fails on it.
- Where the content itself explains a term (each check card on `/proven`), the term has no note at that place.
- Native HTML popover: keyboard and screen readers work (`aria-describedby`), and no library is needed. The mockups use
  about 15 lines of script only to place the note under the word and to open it on hover.

**Terms, version 1** (the notes as they appear in the mockups; please read the wording):

| Term | Note |
|---|---|
| 99th percentile | 99 of 100 calls were faster than this value. It shows the slow calls that a median hides. |
| Access rule | A rule that says which company group may use which models and which tools. Without a rule, a call is refused. |
| AI agent | A program or a hosted assistant that calls AI models and company tools by itself, for example a chat bot for the sales team or a nightly script. |
| AI gateway | One entry point that every call to AI models and AI tools passes through, so the company can check each call against its rules and record it. |
| Alpha | An early stage of the software. It works and is tested, but its API and settings can still change between releases. |
| Attack test | A test that sends a request an attacker would send, and checks that Ambit refuses it, records it or detects it. |
| Audit trail | A record of who called which model or tool, when, and with what result. Auditors and security teams read it after an incident. |
| CNCF | The Cloud Native Computing Foundation, part of the Linux Foundation. It hosts Kubernetes and many related open-source projects. |
| CodeQL | GitHub's code scanner. It reads the source code and looks for patterns of security bugs. |
| Conformance tests | The official tests that check whether a product follows a standard correctly. |
| Container image | A packaged program with everything it needs to run. Kubernetes starts containers from images. |
| cosign | Sigstore's tool to sign container images and Helm charts, and to check those signatures. |
| CRD | Custom resource definition: a new kind of Kubernetes object that a project adds, for example the Gateway API's routes. |
| CVE | A public ID for one known vulnerability, for example CVE-2026-12345. Scanners report findings by CVE. |
| Denied unless allowed | Nothing is allowed until a rule allows it. A new person, key or agent reaches no model and no tool. |
| Dex | An open-source sign-in service. It connects Ambit to your identity provider (OIDC, SAML, LDAP or GitHub). |
| Experimental | A feature that works and is tested, but that may change in a later release. Every change comes with an upgrade note. |
| Gateway API | The Kubernetes standard objects for routing traffic into a cluster. agentgateway reads them. |
| GitHub-hosted runner | A fresh virtual machine that GitHub provides for one workflow run. Every release is measured on the same kind of machine, so releases can be compared. |
| govulncheck | The Go team's vulnerability checker. It reports a vulnerability only when the program actually calls the affected code. |
| Grype | A second free vulnerability scanner, from Anchore. Ambit uses it as a second opinion next to Trivy. |
| Helm chart | A package that installs an application on Kubernetes, with settings you can change in one file (values.yaml). |
| Identity provider | The system that holds your company accounts and signs people in, for example Okta, Microsoft Entra ID or Google Workspace. |
| Key (API key) | A secret string that a program sends with each call to prove who it is. In Ambit each person and each agent has its own key, with an end date. |
| Kill switch | A way to stop one agent at once. In Ambit, the agent's keys are deleted and every gateway refuses its calls. The console shows Stopped only after every gateway has confirmed it. |
| kind | Kubernetes in Docker: a test cluster that runs on one machine. Ambit's tests and the local install use it. |
| Kubernetes | Open-source software that runs and restarts containers on a group of servers. The group is called a cluster. Ambit installs into a Kubernetes cluster that you run. |
| Kubernetes cluster | A group of servers that Kubernetes manages as one. Ambit runs in your cluster, in your own cloud account or data center. |
| Kubescape | A free, open-source tool (a CNCF project) that checks Kubernetes settings against security hardening guides. |
| Masking | Replacing personal data (for example an email address or a phone number) with a placeholder before the agent sees it. |
| MCP (Model Context Protocol) | An open standard that AI agents use to call tools, for example a tool that reads GitHub issues or queries a database. |
| MCP server | A program that offers tools to AI agents over MCP. Each company tool (GitHub, Jira, a database) is usually one MCP server. |
| Median | The middle value: half of the calls were faster, half were slower. |
| Minor and patch releases | Ambit uses version numbers like 0.9.0. A minor release (0.9.0, 0.10.0) adds features. A patch release (0.9.1) only fixes problems. |
| MITRE ATLAS | A public knowledge base of attack techniques against AI systems, kept by MITRE, a US non-profit. |
| Network policy | A Kubernetes rule that says which pods may talk to which. Ambit's chart gives each part its own rule. |
| NSA/CISA hardening guide | The Kubernetes Hardening Guide by two US government security agencies, NSA and CISA. Kubescape turns it into automatic checks. |
| OpenSSF | The Open Source Security Foundation, part of the Linux Foundation. It maintains free tools and standards for the security of open-source software. |
| OpenSSF Best Practices badge | A public list of good practices. The project answers each one with a link to evidence, and anyone can read the answers. |
| OpenSSF Scorecard | A free, automated check that reads a project's GitHub repository and scores how safely it is maintained, from 0 to 10. |
| OTLP | The OpenTelemetry protocol: a standard way to send logs and traces to another system, for example your SIEM. |
| OWASP | A non-profit foundation that publishes free, widely used lists of the most common security risks, for example the OWASP Top 10. |
| OWASP Top 10 for Agentic Applications | OWASP's list of the ten biggest security risks of AI agents, for example an agent that misuses a tool or an identity. |
| Owner of an agent | The person or team that is responsible for an agent. Every agent key in Ambit names its owner. |
| Pinned by digest | An image named by a fingerprint of its exact content (sha256:...), not only by a version name. The same digest always means the same bytes. |
| Pod | The smallest unit that Kubernetes runs: one or more containers that start and stop together. |
| Pod Security: restricted | Kubernetes has three built-in security levels for pods. Restricted is the strictest: no root user, no extra privileges, no access to the server's own files. |
| Provenance | A signed record that says where a file was built, from which source code and by which build workflow. |
| Reachable | The program actually calls the affected function. A vulnerability in code that is never called cannot be used through the program. |
| Requests per second | How many calls are sent to the gateway each second during a test. |
| Rollback | Going back from a new release to the previous one, for example when an upgrade causes a problem. |
| SBOM (software bill of materials) | A list of every component and version inside a file or image, like the list of ingredients on food. Ambit writes it in the SPDX format. |
| SCIM | A standard way for your identity provider to tell other systems that a person joined, changed team or left the company. |
| Scope | The list of MCP servers and tools that one agent may use. A new agent has an empty scope, which means no tool. |
| Security advisory | A public notice from a project about a vulnerability: what is affected, how serious it is, and which version fixes it. |
| Service account | An account for a program, not a person. An itself-mode agent calls as its own service account. |
| Severity | How serious a vulnerability is: Critical, High, Medium or Low, as rated by the project or by the vulnerability database. |
| SIEM | The security team's system that collects logs from many systems and raises alerts, for example Splunk or Microsoft Sentinel. |
| Sigstore | A free public signing service from the OpenSSF. A file is signed with the build workflow's identity, and every signature is written to a public log that anyone can search. |
| SLSA Build level 3 | SLSA (say "salsa") is a public standard for builds. At level 3 the build service, not the build script, writes a signed record of what was built, from which source code and by which workflow. |
| Source address range | A list of network addresses that a key works from. A stolen key does not work from another network. |
| Trivy | A free, open-source scanner from Aqua Security. It looks for known vulnerabilities (CVEs) in container images. |
| Upstream | The original open-source project that Ambit includes, for example agentgateway or Dex. Upstream publishes new versions and security fixes. |
| VEX file | A file that says, for each vulnerability a scanner found, whether it affects the product and why. Ambit's VEX file is reviewed and public. |

## 7. Decisions for you

Each decision has three options and my recommendation first.

**D1. How to explain technical words on every page.**
- **A. Term note (recommended).** Dotted underline; tap, click or hover opens one plain sentence. Example: the home mark
  "SLSA · Build L3" stays five words; a reader who does not know SLSA taps it and reads: "SLSA (say 'salsa') is a public standard for builds. At level 3 the build service, not the build
  script, writes a signed record of what was built, from which source code and by which workflow."
- B. Plain words inside the sentence. Always visible, but every page gets longer, and it does not fit in marks and tables:
  "SLSA Build level 3 (a public standard: the build service writes a signed record of how each file was built)".
- C. A "What is this?" box at the end of each section, listing the section's terms. The explanation is far from the word,
  and the same box repeats on many pages.

**D2. What the address `/proven` shows.**
- **A. The overview; each report keeps `/proven/v0.9.0` (recommended).** The home marks link to `/proven#slsa` and land on
  the explanation of SLSA, with the newest result. `/proven` enters the sitemap as its own page.
- B. The overview at `/proven/about`; `/proven` stays an alias of the newest report. Two addresses for "Ambit Proven"
  confuse readers and links.
- C. No overview; add the explanations to every report page. Each report repeats the same explanations, and a reader who
  wants "what is Trivy?" lands on a page full of numbers.

**D3. Which "time Ambit adds" numbers the site pages show.** Today the home says "About 1.3 ms added" (laptop kind cluster,
November 2026) and the Proven report says "0.8 ms added to a model call" (GitHub-hosted runner, 2026-12-20).
- **A. Only the numbers of the Ambit Proven run (recommended),** shown as a range: "0.8 to 1.5 ms added to a model call,
  median, measured on a GitHub-hosted runner". The laptop method stays in `/docs/performance`. The report's single value
  0.8 ms is the lowest of four model-call medians; the range is the honest form. The stop timing (0.92 s, 8.3 s) is
  measured only on the laptop today, so `/agent-control` keeps it with its label until the stop test runs in the Ambit Proven run.
- B. Show both, each with its own label. Readers see two numbers for one claim.
- C. Keep the laptop number on the home. It is from November 2026 and is not measured again for each release.

**D4. The sentence about Ambit Proven after the minor-only rule.** Ambit Proven runs only for minor and major releases (your rule of 2026-12-21).
- **A. "Every minor and major release is Ambit Proven." (recommended)** with the line "Patch releases are still signed,
  get an SBOM and are scanned; their notes link to the report of their minor release."
- B. Keep "Every release is Ambit Proven". When 0.9.1 is released, this sentence is false for 0.9.1.
- C. No sentence; only the badge "Ambit Proven · v0.9.0". Shorter, but a visitor does not learn what the badge means.

**D5. How many subject pages.**
- **A. 5 product pages plus Security and status (recommended):** Agent control; Models, tools and budgets; Audit trail;
  Sign-in and offboarding; The stack. Each has enough content for the seven blocks.
- B. 8 pages: also Budgets, MCP servers and Content capture as their own pages. Budgets alone has about four facts; the
  page would be thin.
- C. 3 pages that follow the tagline (Agents, Allowed tools, Audit). Sign-in and offboarding, a main reason to buy, would
  have no page.

**D6. Obot in the home comparison table.**
- **A. Keep Obot in the home table (recommended).** It is the closest project (also a stack, with SCIM and audit logs).
  Leaving it out looks like hiding the closest competitor.
- B. Home shows ToolHive, agentgateway, LiteLLM and the cloud gateways; Obot only on `/compare`. The table is one column
  smaller.
- C. Home shows three generic columns (A part / A stack / A cloud service) and no names. Simple, but it does not answer
  "and ToolHive?".

**D7. Addresses of the subject pages.**
- **A. Short addresses at the top level (recommended):** `/agent-control`, `/access`, `/audit-trail`, `/sign-in`,
  `/stack`, `/security`, `/compare`. Easy to say and to link; they do not collide with `/docs/*`.
- B. Under one folder: `/product/agent-control`. Longer; the folder adds nothing for a reader.
- C. No new pages; the Product menu links to the docs (`/docs/agents`). No build work, but the docs page opens with
  configuration detail, not with what the feature is for.

**D8. Term notes in the docs.**
- **A. Website pages first, the docs next, with the same terms file (recommended).** A small build step marks the first use
  of each term on each docs page, so nobody has to edit 60 docs pages by hand.
- B. All pages at once. One larger change; the docs step delays the new home.
- C. Website pages only; the docs link to `/glossary`. The docs readers, who see the most terms, get no notes.

## 8. What I found while reading

- The site is Docusaurus 3 (React), not Astro. The build reuses `site/src/css/home.css` (the mockups copy its colors and fonts).
- "New in 0.8.0" is still on the live home after 0.9.0.
- The live home says "Every release is Ambit Proven"; after your rule of 2026-12-21 this is not true for patch releases (D4).
- Two numbers for the same claim: 1.3 ms (home, laptop) and 0.8 ms (report, runner) (D3).
- The report labels Gateway API CRDs "Behind" although they are on the newest release (section 5).

## 9. Build plan after your approval (not started)

```
1. terms.ts, <Term>, /glossary          → check: build fails on an unknown term and on a term inside a link (unit test);
                                            (round 2) a closed note is never visible (CSS rule + browser test)
2. Feature page layout + 4 feature pages, → check: npm run build with onBrokenLinks: 'throw'; every moved block has a home
   /stack, /security, /compare (round 2)
3. New home (HomeSections.tsx shortened)  → check: home tests updated; (round 2) visible words on the home 650 or fewer,
                                            100 or fewer on the first screen at 1440 × 900 (the script of home-research.md)
4. /proven overview (plugin route change)  → check: proven-pages.test.mjs; /proven in the sitemap; reports unchanged
5. Navigation (A or B, decision D9) and   → check: broken-link check; the mockup screenshots compared with the build
   footer (round 2: five columns)
```

Risks: the home loses text that search engines read today; the subject pages add pages that can each rank for one subject
("AI agent kill switch", "MCP audit trail"), and the home keeps the title "Open-source enterprise AI gateway stack for
Kubernetes". A term note is hidden until opened; `/glossary` shows all of them in plain text.
