# The tagline

Headline: **The enterprise control proxy for AI agents**
Sub-line: **Each agent has an owner, allowed tools, an audit record of every call, and a kill switch.**

Do not use the old tagline wording ("access layer").

## Where it lives

Change all of these in one pull request:

- `README.md`: the centered headline and sub-line at the top, and the first paragraph under "What Ambit is".
- `docs/index.md`: the `description`, the first line and the first paragraph.
- `site/docusaurus.config.ts`: `tagline` and the `description` metadata.
- `site/src/pages/index.tsx`: `title`, `description`, the `h1` and the lead paragraph.
- `docs/assets/brand/ambit-social.svg`, and the PNG made from it: `docs/assets/brand/ambit-social.png` and `site/static/img/ambit-social.png` (same file).
- `charts/ambit/Chart.yaml`: `description`.
- `scripts/npm/publish.mjs`, `scripts/homebrew/formula.mjs`, `scripts/scoop/manifest.mjs` (and its test), `scripts/winget/manifest.mjs`: the package descriptions.
- The GitHub repository description: `gh repo edit craftsman-apps/ambit --description "<headline>. <sub-line>"`.

## Planned change

When a live test with Grok Bot passes (a real account, not only the request shape on a test cluster), the headline
becomes **The enterprise control proxy for Grok Bot and AI agents**. Name only platforms that passed a live test.
Until then the README paragraph names Grok Bot and Copilot Studio only as examples and says they are not yet tested
with a live account (see [the public front door](../front-door.md#connect-a-platform)).
