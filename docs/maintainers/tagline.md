# The tagline

Headline: **The enterprise control proxy for AI agents**
Sub-line: **Give each agent an owner, allowed tools, an audit trail, and a kill switch.**

Do not bring back the old tagline.

Definition sentence (search and answer engines read this one; it keeps the headline word and adds "MCP gateway" and
"LLM gateway", and each claim keeps its condition in the same sentence):

> Ambit is an open-source control proxy for AI agents, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (off by default) and a kill switch (experimental).

Homepage title: **Open-source MCP gateway for AI agents on Kubernetes** (the site adds " | Ambit").
Homepage description: **Open-source MCP and LLM gateway for Kubernetes. Each agent gets an owner, allowed tools, an audit trail (off by default) and a kill switch (experimental).**
The headline and the sub-line do not change. In structured data and listings the name is "Ambit (ambitproject.dev)".

## Where it lives

Change all of these in one pull request:

- `README.md`: the centered headline and sub-line at the top, and the first paragraph under "What Ambit is" (the definition sentence).
- `docs/index.md`: the `title`, the `description`, the first line and the first paragraph (the definition sentence).
- `site/docusaurus.config.ts`: `tagline`, and the `description` metadata (the homepage description).
- `site/src/pages/index.tsx`: `TITLE` and `DESCRIPTION` (the page title and description, `twitter:*`), and `DEFINITION` (the `description` in the structured data); `site/src/components/home/HomeSections.tsx`: the `h1`, the sub-line under it and the definition sentence (`p.def`).
- `site/static/llms.txt`: the definition sentence (the line that starts with ">").
- `docs/assets/brand/ambit-social.svg`, and the PNG made from it: `docs/assets/brand/ambit-social.png` and `site/static/img/ambit-social.png` (same file).
  To make the PNG, open the SVG in Chrome at 1280 × 640 with Hanken Grotesk 600 and Martian Mono 400 loaded
  (`site/node_modules/@fontsource/*/files/*-latin-*-normal.woff2`) and take a screenshot; without those fonts the text
  falls back to a system font.
- `charts/ambit/Chart.yaml`: `description`.
- `scripts/npm/publish.mjs`, `scripts/homebrew/formula.mjs`, `scripts/scoop/manifest.mjs` (and its test), `scripts/winget/manifest.mjs`: the package descriptions.
- The GitHub repository description: `gh repo edit craftsman-apps/ambit --description "<headline>. <sub-line>"`.

## Planned change

When a live test with Grok Bot passes (a real account, not only the request shape on a test cluster), the headline
becomes **The enterprise control proxy for Grok Bot and AI agents**. Name only platforms that passed a live test.
Until then the README paragraph names Grok Bot and Copilot Studio only as examples and says they are not yet tested
with a live account (see [the public front door](../front-door.md#connect-a-platform)).
