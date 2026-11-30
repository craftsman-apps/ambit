# The tagline

Headline: **The enterprise control proxy for AI agents**
Sub-line: **Give each agent an owner, allowed tools, an audit trail, and a kill switch.**

Do not bring back the old tagline.

## Where it lives

Change all of these in one pull request:

- `README.md`: the centered headline and sub-line at the top, and the first paragraph under "What Ambit is".
- `docs/index.md`: the `description`, the first line and the first paragraph.
- `site/docusaurus.config.ts`: `tagline` and the `description` metadata.
- `site/src/pages/index.tsx`: `title` and `description`; `site/src/components/home/HomeSections.tsx`: the `h1` and the sub-line under it.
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
