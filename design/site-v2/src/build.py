#!/usr/bin/env python3
"""Builds the mockups from src/*.src.html: adds the shared style, the proposed navigation and footer, the mockup bar,
and turns [[term]] or [[term|label]] into a term note (first use on a page only; later uses are plain text).
Run: python3 -I src/build.py   (writes ../home.html, ../proven.html, ../subject.html, ../index.html)."""
import json, re, html
from pathlib import Path

SRC = Path(__file__).resolve().parent
OUT = SRC.parent
TERMS = json.loads((SRC / 'terms.json').read_text())
CSS = (SRC / 'base.css').read_text()
LIVE = 'https://ambitproject.dev'
MOCKED = {'/': 'home.html', '/proven': 'proven.html', '/agent-control': 'subject.html', '/index': 'index.html'}
LIVE_PREFIXES = ('/docs', '/blog', '/releases', '/faq', '/proven/v', '/home/', '/brand/')

MARK = ('<svg viewBox="0 0 32 32" aria-hidden="true"><path d="M25.53 21.50A11 11 0 1 1 25.53 10.50" fill="none" '
        'stroke="currentColor" stroke-width="3" stroke-linecap="round"/><path d="M16 16H30" fill="none" stroke="var(--logo)" '
        'stroke-width="3" stroke-linecap="round"/><circle cx="16" cy="16" r="3.5" fill="var(--logo)"/></svg>')

FEATURES = [
    ('/agent-control', 'Agent control', 'An owner, a key and allowed tools for each agent; stop it'),
    ('/access', 'Models, tools and budgets', 'Access rules, MCP servers, approval, daily budgets'),
    ('/audit-trail', 'Audit trail', 'Every call recorded, refusals too; no prompts stored'),
    ('/sign-in', 'Sign-in and offboarding', 'Company sign-in; leavers lose keys and agents'),
]
ABOUT = [
    ('/stack', 'The stack', 'The open-source parts, their versions, how Ambit joins them'),
    ('/compare', 'Compare', 'Ambit next to ToolHive, agentgateway, LiteLLM, Obot, cloud gateways'),
    ('/security', 'Security and status', 'Alpha status, verify a release, report a problem'),
]


def nav(active):
    """Two proposed navigations. A (recommended): one Product menu with a Features group, as Linear and Tailscale do.
    B: separate Product and Features menus, as the owner suggested. The mockup bar switches between them."""
    links = lambda rows: ''.join(f'<a href="{h}"><b>{t}</b><span>{d}</span></a>' for h, t, d in rows)
    on = lambda k: ' class="on"' if active == k else ''
    dd = lambda label, menu, is_on, cls='menu': (f'<div class="dd{" on" if is_on else ""}"><button type="button">{label}</button>'
                                               f'<div class="{cls}">{menu}</div></div>')
    rest = (f'<a href="/proven"{on("proven")}>Ambit Proven</a><a href="/docs">Docs</a>'
            f'<a href="/releases">Releases</a><a href="/blog">Blog</a></nav>'
            f'<div class="right"><a href="https://github.com/craftsman-apps/ambit">GitHub</a><a class="go" href="/docs/quick-start">Get started</a></div></div></header>')
    head = lambda v: f'<header class="nav nav-{v}"><div class="wrap"><a class="logo" href="/">{MARK}Ambit</a><span class="alpha">alpha</span><nav class="items" aria-label="Main">'
    a = head('a') + dd('Product', f'<div class="col"><p class="mh">Features</p>{links(FEATURES)}</div>'
                                  f'<div class="col"><p class="mh">What Ambit is</p>{links(ABOUT)}</div>',
                       active in ('features', 'product'), 'menu two') + rest
    b = (head('b') + dd('Product', links(ABOUT), active == 'product') + dd('Features', links(FEATURES), active == 'features') + rest)
    return a + b


FOOT = '''<footer class="foot"><div class="wrap"><div class="cols">
<div><h4>Product</h4><ul><li><a href="/stack">The stack</a></li><li><a href="/compare">Compare</a></li><li><a href="/security">Security and status</a></li></ul></div>
<div><h4>Features</h4><ul><li><a href="/agent-control">Agent control</a></li><li><a href="/access">Models, tools and budgets</a></li><li><a href="/audit-trail">Audit trail</a></li><li><a href="/sign-in">Sign-in and offboarding</a></li></ul></div>
<div><h4>Proof</h4><ul><li><a href="/proven">Ambit Proven</a></li><li><a href="/proven/v0.9.0">Ambit Proven report: v0.9.0</a></li><li><a href="/docs/compliance">Compliance mapping</a></li></ul></div>
<div><h4>Learn</h4><ul><li><a href="/docs/quick-start">Quick start</a></li><li><a href="/docs">Docs</a></li><li><a href="/docs/mcp-gateway">What is an MCP gateway?</a></li><li><a href="/blog">Blog</a></li><li><a href="/faq">FAQ</a></li><li><a href="/glossary">Glossary</a></li></ul></div>
<div><h4>Project</h4><ul><li><a href="https://github.com/craftsman-apps/ambit">GitHub</a></li><li><a href="/releases">Releases</a></li><li><a href="https://github.com/craftsman-apps/ambit/blob/main/CHANGELOG.md">Changelog</a></li><li><a href="https://github.com/craftsman-apps/ambit/blob/main/LICENSE">License (Apache-2.0)</a></li><li><a href="https://github.com/craftsman-apps/ambit/security/policy">Security policy</a></li></ul></div>
</div><p class="cr">The AI gateway stack for enterprises. Ambit is Alpha software. Apache-2.0.</p></div></footer>'''

JS = '''<script>
(() => {
  const root = document.documentElement, KEY = 'ambit-mock-theme';
  root.dataset.theme = localStorage.getItem(KEY) || 'dark';
  document.querySelector('[data-theme-btn]').onclick = () => { root.dataset.theme = root.dataset.theme === 'dark' ? 'light' : 'dark'; localStorage.setItem(KEY, root.dataset.theme); };
  const NAV = 'ambit-mock-nav', nb = document.querySelector('[data-nav-btn]');
  const showNav = (v) => { document.body.classList.toggle('show-nav-b', v === 'b'); if (nb) nb.textContent = v === 'b' ? 'Navigation B: Product + Features menus' : 'Navigation A: one Product menu (recommended)'; };
  showNav(localStorage.getItem(NAV) || 'a');
  if (nb) nb.onclick = () => { const v = document.body.classList.contains('show-nav-b') ? 'a' : 'b'; localStorage.setItem(NAV, v); showNav(v); };
  document.querySelector('[data-notes-btn]').onclick = (e) => { document.body.classList.toggle('no-notes'); e.target.textContent = document.body.classList.contains('no-notes') ? 'Show mockup notes' : 'Hide mockup notes'; };
  // Term notes: native popover (tap, click, Enter, Esc, click outside). Placed under the word; hover opens it with a mouse.
  const place = (b, p) => { const r = b.getBoundingClientRect(); p.style.top = Math.min(r.bottom + 6, innerHeight - p.offsetHeight - 8) + 'px'; p.style.left = Math.max(8, Math.min(r.left, innerWidth - p.offsetWidth - 8)) + 'px'; };
  document.querySelectorAll('.term').forEach((b) => {
    const p = document.getElementById(b.getAttribute('popovertarget'));
    p.addEventListener('toggle', (e) => { if (e.newState === 'open') place(b, p); else delete p.dataset.hover; });
    b.addEventListener('pointerenter', (e) => { if (e.pointerType === 'mouse' && !p.matches(':popover-open')) { p.dataset.hover = '1'; p.showPopover(); } });
    b.addEventListener('pointerleave', () => { if (p.dataset.hover) p.hidePopover(); });
    b.addEventListener('click', (e) => { if (p.dataset.hover) { delete p.dataset.hover; e.preventDefault(); } });
  });
  addEventListener('scroll', () => document.querySelectorAll('.tn:popover-open').forEach((p) => p.hidePopover()), {passive: true});
})();
</script>'''


def terms(body, page):
    seen, n = set(), [0]

    def rep(m):
        key, label = m.group(1), m.group(2)
        if key not in TERMS:
            raise SystemExit(f'{page}: unknown term {key}')
        title, text = TERMS[key]
        label = label or title
        if key in seen:
            return label
        seen.add(key)
        n[0] += 1
        tid = f'tn-{n[0]}'
        return (f'<button type="button" class="term" popovertarget="{tid}" aria-describedby="{tid}">{label}</button>'
                f'<span class="tn" id="{tid}" popover role="note"><b>{html.escape(title)}</b>{html.escape(text)} '
                f'<a href="/glossary#{key}">All terms</a></span>')

    return re.sub(r'\[\[([a-z0-9-]+)(?:\|([^\]]+))?\]\]', rep, body), seen


def links(page_html):
    def rep(m):
        href = m.group(1)
        path = href.split('#')[0] or None
        frag = '#' + href.split('#', 1)[1] if '#' in href else ''
        if path is None:
            return m.group(0)
        if path in MOCKED:
            return f'href="{MOCKED[path]}{frag}"'
        if path.startswith(LIVE_PREFIXES) or path == '/docs':
            return f'href="{LIVE}{href}"'
        return f'href="#proposed-{path.strip("/")}" title="Proposed page {path}: not part of this mockup"'
    page_html = re.sub(r'href="(/[^"]*)"', rep, page_html)
    return re.sub(r'src="(/[^"]*)"', lambda m: f'src="{LIVE}{m.group(1)}"', page_html)


def build(name, title, active, mock):
    body = (SRC / f'{name}.src.html').read_text()
    nested = re.findall(r'<a\s[^>]*>[^<]*\[\[', body)
    if nested:
        raise SystemExit(f'{name}: a term note inside a link is invalid HTML: {nested}')
    body, used = terms(body, name)
    frame = (f'<div class="mbar"><div class="wrap"><span>MOCKUP · {mock} · Ambit site-structure study · 2026-12-21, round 2 2026-12-22</span>'
             f'<a href="index.html">All mockups</a><a href="proposal.md">proposal.md</a>'
             f'<span class="sp">{"<button type=button data-nav-btn></button>" if active else ""}<button type="button" data-notes-btn>Hide mockup notes</button><button type="button" data-theme-btn>Dark / light</button></span></div></div>')
    doc = (f'<!doctype html><html lang="en" data-theme="dark"><head><meta charset="utf-8">'
           f'<meta name="viewport" content="width=device-width, initial-scale=1"><title>{title}</title>'
           f'<link rel="preconnect" href="https://fonts.googleapis.com"><link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>'
           f'<link rel="stylesheet" href="https://fonts.googleapis.com/css2?family=Hanken+Grotesk:wght@400;500;600;700&family=Martian+Mono:wght@400;500;600&display=swap">'
           f'<style>{CSS}</style></head><body>{frame}{nav(active) if active else ""}{body}{FOOT if active else ""}{JS}</body></html>')
    (OUT / f'{name}.html').write_text(links(doc))
    print(f'{name}.html: {len(used)} terms explained')


if __name__ == '__main__':
    build('home', 'Mockup: Ambit home', 'home', 'Home ( / )')
    build('proven', 'Mockup: Ambit Proven', 'proven', 'Ambit Proven overview ( /proven )')
    build('subject', 'Mockup: Agent control', 'features', 'Feature page: Agent control ( /agent-control )')
    build('index', 'Ambit site-structure study: mockups', None, 'Index')
