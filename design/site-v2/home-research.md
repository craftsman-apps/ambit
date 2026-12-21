# Home pages of 10 developer infrastructure products

Round 2 of the site-structure study. The owner said about the round-1 home: "Too much text and hard to read.
Research other solution homes." This file measures 10 home pages and says what the Ambit home takes from them.

## Method

- Each page was loaded in Chrome at 1440 × 900 on 2026-12-21, scrolled to the end (so lazy parts load), with the
  cookie banner removed. A script then counted the visible words.
- **Total words** = visible words outside the top menu and the footer. **First screen** = visible words inside the
  first 900 pixels, without the top menu.
- **Sections** = the visible blocks from top to bottom, counted on the full-page screenshot (a heading with its
  content, a logo strip, a final call to action).
- The counts are approximate (about ± 10 %). Three things make them larger than the text a reader sees: product
  screenshots built from HTML text (Linear), carousels that repeat their items (LiteLLM testimonials, the Kong news
  ticker), and closed tab panels. Lazy parts can also be missed (Vercel).
- The Ambit pages were counted with the same script. For the mockups, the yellow mockup notes and the closed term
  notes are not counted.
- Screenshots: `research-shots/<name>-first-screen.jpg` (the first screen, 960 px wide) and
  `research-shots/<name>-full-page.jpg` (the whole page, 360 px wide).

## The table

| Product (page) | Sections | Words: first screen / total | What the first screen says | Proof | How it links to details | Top menu |
|---|---|---|---|---|---|---|
| [Supabase](https://supabase.com/) | 10 | 89 / 1,061 | "Build in a weekend. Scale to millions." One sentence lists the parts (Postgres, Auth, Data APIs, Edge Functions, Realtime, Storage, Vector). Two buttons. The product grid starts on the first screen. | Logo strip, customer stories, community posts, GitHub stars in the menu (116.2K) | Each product tile links to its product page | Product ▾, Developers ▾, Solutions ▾, Pricing, Docs, Blog |
| [Grafana](https://grafana.com/) | 11 | 65 / 655 | "AI for observability. Observability for AI. One platform for both." Two plan buttons and an AI search box. | Logo strip; a row of compliance badges headed "Secure. Compliant. Proven."; Gartner; customer stories | One link at the end of each section; a large footer site map | Grafana Cloud ▾, Solutions ▾, Pricing, Open Source, Learn, Docs, Company |
| [Tailscale](https://tailscale.com/) | 7 | 118 / 1,240 | "Maybe don't put it on the public internet." One long sentence: a Zero Trust connectivity platform that replaces your VPN and PAM. Two buttons, five use-case tabs. | "60,000 businesses choose Tailscale", three outcome numbers, logos, developer posts, 100+ integration logos | Use-case tabs link to product pages | Platform ▾, Solutions ▾, Customers, Community, Partnerships, Pricing; small top bar: Blog, Docs, Download, Contact sales |
| [Vercel](https://vercel.com/) | 5 | 32 / 196 | "Agentic Infrastructure." Three short lines, two buttons. | Logo strip; two named customer cases (Notion, Zapier) | Each case links to its story | Products ▾, Resources ▾, Enterprise, Pricing |
| [Linear](https://linear.app/) | 9 | 79 / 552, both with the text inside the product picture (about 27 on the first screen without it) | "Where your teams plan, build, and review software." Two buttons, then a large product picture. | Logo strip, customer quotes | Each feature section links to its feature page | Product ▾, Resources ▾, Customers, Pricing, Now, Contact |
| [Cloudflare AI Gateway](https://www.cloudflare.com/products/ai-gateway/) | 8 | 86 / 1,026 | "An intelligent control plane for your AI applications." One sentence: connect to any model, route requests, manage usage, billing and logs. "Start building for free" and "View docs". Three benefit tiles. | Two customer quotes | "View docs"; a list of capabilities | Products ▾, Solutions ▾, Resources ▾, Pricing (the Cloudflare-wide menu) |
| [Kong](https://konghq.com/) | 11 | 89 / 844 | "AI Connectivity for multi-modal traffic." One sentence: secure, manage, speed up, monetize and cost-control every LLM, MCP, event and API request. Two buttons. | Logos; "Gartner names Kong a Leader for 7th year"; customer numbers; FAQ | Each product card links to its product page | Why Kong, Products & Agents ▾, Solutions ▾, Pricing, Resources ▾ |
| [Portkey](https://portkey.ai/) | 15 | 44 / about 1,300 | An announcement ("Portkey is now PRISMA AIRS AI Gateway"), then "Production Stack for Gen AI Builders" and a dashboard picture. | Logos; usage numbers (2Tn+, 11,700+, 3,000+); Gartner and press; many quotes | One link per feature section; a code sample | Product ▾, Solutions ▾, Developers ▾, Resources ▾, Rankings, Pricing |
| [LiteLLM](https://www.litellm.ai/) | 12 | about 65 in the hero, 356 with the testimonial strip / 2,178 | "The AI Gateway for platform teams." One sentence: one key for the whole AI stack, see spend, cap it, route each request. Two buttons, "Open source. Self-hosted.", a diagram (your AI app → gateway → LLMs, MCPs, agents), a one-line install command. | GitHub stars in the menu (65.4k); logos with quotes; benchmark tiles (0.66 ms overhead, about 22 MB, 2,800+ requests per second, "Read the benchmark"); usage numbers; a security list "Your keys, your infra, your audit trail" | Feature rows with links; FAQ | AI Gateway, Docs, Product ▾, Careers, Blog, Learn, Security |
| [Temporal](https://temporal.io/) | 14 | 76 / 992 | "The world's best AI runs on Temporal." Two sentences; the first names OpenAI, Lovable, Cursor and Retool. Two buttons, then an interactive demo. | Logos; customer videos; "Fully battle tested, 9 years in production"; "100% open-source" | One link per section; a use-case grid | Platform ▾, Docs, Pricing, Use Cases ▾, Resources ▾; small top bar: About, Careers, Talk to Sales |
| **Ambit, live home** | 18 | 379 / 6,078 | Release line, headline, "Open source. No paid edition.", sub-line, a paragraph that names the five parts, an audience line, two buttons, a fine-print line and terminal output. | Ambit Proven strip (7 marks), growth charts, two comparison tables | 7 detail sections on the home itself | Docs, Agents, Compliance, Releases, Blog, GitHub, Get started |
| **Ambit, round 1 mockup** | 6 | 182 / 1,599 | Release line, headline, "Open source. No paid edition.", sub-line, a definition paragraph, a parts paragraph, two buttons, a fine-print line, the Ambit Proven card. | 7 Ambit Proven marks with one line each; compact table | 8 link cards | Product ▾, Ambit Proven, Compare, Docs, Blog |
| **Ambit, round 2 mockup** | 5 | 96 / 592 | Release line, headline, "Open source. No paid edition.", sub-line, two buttons, the Ambit Proven result in one line, and the call diagram (labels only; 38 of the 96 words). | 7 Ambit Proven marks (label and value), 2 runner numbers, compact table | One link per feature card and per section | Navigation A: Product ▾, Ambit Proven, Docs, Releases, Blog |

Middle values of the 10 products: about 70 words on the first screen, about 1,000 words in total, about 10
sections.

## What the 10 pages have in common

1. **The first screen is a headline, one sentence, two buttons and one picture.** The headline has 2 to 10 words.
   The sentence has 6 to 30 words. The picture is the product (Linear, Portkey), a diagram (LiteLLM, Cloudflare), a
   demo (Temporal) or code (LiteLLM's install command). None of the 10 has a definition paragraph, a list of parts,
   or fine print on the first screen. The live Ambit home has 379 words there; round 1 had 182.
2. **Many sections, few words in each.** They have 5 to 15 sections, more than the round-1 Ambit home. Each section
   is one heading (usually under 10 words), at most one or two sentences, one picture or list, and one link. The
   pages are long because of pictures, not text.
3. **Proof is shown, not told.**
   - Logos: 9 of 10. Named third parties (Gartner): Grafana, Kong, Portkey.
   - Large numbers: Tailscale, Kong, Portkey, LiteLLM.
   - Badge rows: Grafana ("Secure. Compliant. Proven.").
   - Benchmark tiles: LiteLLM ("0.66 ms overhead", with "Read the benchmark").
   - GitHub stars: Supabase, LiteLLM.

   Ambit has no customer logos to show, and must not invent any. Its proof is the Ambit Proven marks and the runner
   numbers. The two nearest patterns are Grafana's badge row and LiteLLM's benchmark tiles, so the round-2 home uses
   both.
4. **One link per section leads to the details.** Every page sends the reader to a product or feature page, a
   story or the docs. None explains a feature in full on the home.
5. **Menu names.**
   - None of the 10 has a top-level "Features" menu.
   - Companies with one product name one menu "Product" (Linear, Portkey, LiteLLM) or "Platform" (Tailscale,
     Temporal). They list the feature pages inside it, under group headings:
     - Linear: Plan, Build, Review.
     - Tailscale: "Meet Tailscale", which holds "Features", "Integrations" and "Compare Tailscale", next to
       "Products".
   - Companies with several products use "Products" (Vercel, Cloudflare, Kong).
   - "Pricing" is a top-level item on 9 of 10 sites. Ambit has no price, and "No paid edition." is on the home
     instead.
   - "Docs" is a top-level item on 5 of 10 sites (Supabase, Grafana, Tailscale, LiteLLM, Temporal).
   - "Blog" is a top-level item on Supabase, Tailscale (small top bar) and LiteLLM. Vercel and Linear put the
     changelog under Resources.

## What this means for the Ambit home

| | Best examples (Linear, Grafana) | Ambit round 1 | Ambit round 2 |
|---|---|---|---|
| Words, total | about 550 to 655 | 1,599 | **592** |
| Words, first screen | 65 (Grafana), 79 (Linear; about 27 without its product picture) | 182 | **96** (58 without the diagram labels) |
| Sections | 9 to 11 | 6 | 5 |
| Sentences per section | 0 to 2 | 2 to 6 | 0 to 2 |

- **Target:** about 600 words in total, as Linear and Grafana use. These two read most easily and still explain a
  technical product. Vercel uses fewer words (196), but it relies on a known brand: a new project cannot say only
  "Agentic Infrastructure". The AI-gateway products in the list use more words (Kong 844, Cloudflare 1,026,
  Portkey about 1,300, LiteLLM 2,178), and the owner's feedback is against that.
- **Result:** 592 words, 63 % fewer than round 1 and 90 % fewer than the live home.
- Each removed sentence moves to a feature page, /stack, /compare or /proven (see proposal.md, "Round 2").
- The navigation proposal is in proposal.md, "Round 2". It follows the pattern above: one "Product" menu with a
  "Features" group. Two menus, "Product" and "Features", is the alternative, and the mockups show both.
