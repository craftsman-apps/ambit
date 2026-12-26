# The tagline

Headline: **The AI gateway stack for enterprises.**
Second line of the headline: **Assembled, tested and security-reviewed.**
Under it: **Open source. No paid edition.**
Sub-line: **Give each agent an owner, allowed tools, an audit trail, and a kill switch.**

Do not bring back an old tagline.

Definition sentence (search and answer engines read this one; it keeps the headline words and adds "MCP gateway" and
"LLM gateway", and each claim keeps its condition in the same sentence):

> Ambit is an open-source AI gateway stack for enterprises, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (on by default) and a kill switch (experimental).

Homepage title: **Open-source enterprise AI gateway stack for Kubernetes** (the site adds " | Ambit").
Homepage description: **Ambit is an open-source enterprise AI gateway stack for Kubernetes. Give each agent an owner, allowed tools, an audit trail, and a kill switch.**
The headline and the sub-line do not change. In structured data and listings the name is "Ambit (ambitproject.dev)".

Name a platform as tested only after it passed a live test (a real account, not only the request shape on a test
cluster). Until then the README names Grok Bot and Copilot Studio only as examples and says they are not yet tested
with a live account (see [the public front door](../front-door.md#connect-a-platform)).

## Where it lives

Change all of these in one pull request.

These have the current headline:

- `README.md`: the centered headline and sub-line at the top, and the first paragraph under "What Ambit is" (the definition sentence).
- `site/docusaurus.config.ts`: `tagline` (the two lines of the headline), and the `description` metadata (the homepage description).
- `site/src/pages/index.tsx`: `TITLE` and `DESCRIPTION` (the page title and description, `twitter:*`), and `DEFINITION` (the `description` in the structured data, made of sentences on the page); `site/src/components/home/HomeSections.tsx`: the `h1`, the lines under it (`p.oss`, `p.sub`) and `p.flow-cap`.
- `site/static/llms.txt`: the summary (the line that starts with ">").
- The GitHub repository description: `gh repo edit craftsman-apps/ambit --description "<text>"`.
- `docs/index.md`: the `title`, the `description`, the lines under the first heading, and the first paragraph under "What Ambit is" (the definition sentence).
- `site/src/data/faq.ts`: the answer to "What is Ambit?" (the definition sentence).
- `docs/assets/brand/ambit-social.svg`, and the PNG made from it: `docs/assets/brand/ambit-social.png` and `site/static/img/ambit-social.png` (same file).
  To make the PNG, open the SVG in Chrome at 1280 × 640 with Hanken Grotesk 600 and Martian Mono 400 loaded
  (`site/node_modules/@fontsource/*/files/*-latin-*-normal.woff2`) and take a screenshot; without those fonts the text
  falls back to a system font.

These still have the old headline "The enterprise control proxy for AI agents" (they change in the 0.11.0 release pull request; remove a place from this list when you change it):

- `charts/ambit/Chart.yaml`: `description`.
- `scripts/npm/publish.mjs`, `scripts/homebrew/formula.mjs`, `scripts/scoop/manifest.mjs` (and its test), `scripts/winget/manifest.mjs`: the package descriptions.
