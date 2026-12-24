import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, readdirSync, readFileSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {load} from 'cheerio';
import {FEED_LIMIT, POSTS_PER_PAGE, readBlogPosts, readReleasePosts} from './blog-posts.mjs';
import {extractFaq} from './blog-content.mjs';
import {readReleaseSummaries} from './releases-pages.mjs';
import {stackVersions, stackVersionsTable} from './stack-versions.mjs';

// These checks read the Docusaurus build output. CI runs this file after `npm run build` (site.yml); `npm test`
// before the build skips it. Run locally after a build to check the built HTML, feeds, sitemap and release pages.
const siteDir = fileURLToPath(new URL('../', import.meta.url));
const buildDir = join(siteDir, 'build');
const hasBuild = existsSync(join(buildDir, 'index.html'));
const posts = readBlogPosts(join(siteDir, 'blog')).filter((p) => !p.draft);
const releasePosts = readReleasePosts(join(siteDir, 'blog')).filter((p) => !p.draft);

function htmlFile(permalink) {
  return join(buildDir, `${permalink.replace(/^\//, '')}.html`);
}

// URLs found in a page, feed, sitemap or text file. Compare whole extracted URLs, not substrings of the file.
function urlsIn(text) {
  return new Set([...text.matchAll(/https?:\/\/[^\s)\]"'<>]+/g)].map((m) => m[0].replace(/[.,;:]+$/, '')));
}

function jsonLd(html) {
  return [...html.matchAll(/<script[^>]*type="application\/ld\+json"[^>]*>([\s\S]*?)<\/script>/gi)]
    .flatMap((m) => {
      const data = JSON.parse(m[1].trim());
      return data['@graph'] ? [data, ...data['@graph']] : [data];
    });
}

function paragraphTexts(html) {
  const $ = load(html);
  return $('.markdown p').toArray().map((el) => $(el).text().replace(/\s+/g, ' ').trim());
}

function canonicalLinks(html) {
  return [...html.matchAll(/<link[^>]+rel="canonical"[^>]+href="([^"]+)"/g)].map((m) => m[1]);
}

function listPageFiles() {
  const first = existsSync(join(buildDir, 'blog.html')) ? join(buildDir, 'blog.html') : join(buildDir, 'blog', 'index.html');
  const files = [first];
  const pageDir = join(buildDir, 'blog', 'page');
  if (existsSync(pageDir)) {
    const numbered = readdirSync(pageDir).filter((f) => /^\d+\.html$/.test(f))
      .map((f) => [Number(f.match(/\d+/)[0]), join(pageDir, f)]).sort((a, b) => a[0] - b[0]);
    for (const [, file] of numbered) files.push(file);
  }
  return files;
}

function scrollRegionTags(html) {
  return [...html.matchAll(/<div\b[^>]*class="table-scroll"[^>]*>/g)].map((m) => m[0]);
}

test('built pages of Blog posts exist, have BlogPosting with an Organization author, one canonical and FAQPage only where there are questions', {skip: !hasBuild && 'run npm run build first'}, () => {
  const site = 'https://ambitproject.dev';
  assert.ok(posts.length >= 4);
  for (const post of posts) {
    const file = htmlFile(post.permalink);
    assert.ok(existsSync(file), `missing built page ${post.permalink}`);
    const html = readFileSync(file, 'utf8');
    const data = jsonLd(html);
    const posting = data.find((x) => x['@type'] === 'BlogPosting');
    assert.ok(posting, `${post.permalink}: no BlogPosting structured data`);
    assert.equal(posting.author?.['@type'], 'Organization', `${post.permalink}: author is not Organization`);
    assert.equal(posting.author.name, 'The Ambit project');
    assert.ok(posting.author.logo.url.endsWith('/brand/ambit-icon.svg'));
    assert.equal(posting.headline, post.title);
    assert.equal(posting.description, post.description);
    assert.equal(posting.url, `${site}${post.permalink}`);
    assert.ok(posting.image.url.startsWith(`${site}/img/blog/`), `${post.permalink}: no absolute image`);
    const faqs = data.filter((x) => x['@type'] === 'FAQPage');
    const expected = extractFaq(post.body);
    assert.equal(faqs.length, expected.length ? 1 : 0, `${post.permalink}: FAQPage structured data`);
    if (expected.length) {
      assert.equal(faqs[0].mainEntity.length, expected.length);
      assert.deepEqual(faqs[0].mainEntity.map((x) => x.name), expected.map((x) => x.q));
      const paragraphs = paragraphTexts(html);
      for (const [i, item] of expected.entries()) {
        assert.equal(faqs[0].mainEntity[i].acceptedAnswer.text, item.a);
        assert.ok(paragraphs.some((p) => p.includes(item.a)), `${post.permalink}: FAQ answer "${item.q}" is not in the rendered page`);
      }
    }
    assert.ok(html.includes('By the Ambit project'), `${post.permalink}: no "By the Ambit project" byline`);
    assert.ok(html.includes(post.title), `${post.permalink}: no title in page text`);
    assert.deepEqual(canonicalLinks(html), [`${site}${post.permalink}`], `${post.permalink}: canonical`);
  }
});

test('every Blog list page has one h1 Blog, card h2s, and all cards newest first across pages, with Organization authors in Blog data', {skip: !hasBuild && 'run npm run build first'}, () => {
  const files = listPageFiles();
  assert.equal(files.length, Math.max(1, Math.ceil(posts.length / POSTS_PER_PAGE)), 'number of list pages');
  const cardLinks = [];
  for (const file of files) {
    const html = readFileSync(file, 'utf8');
    assert.match(html, /<h1[^>]*>\s*Blog\s*<\/h1>/, `${file}: no visible h1 Blog`);
    const list = jsonLd(html).find((x) => x['@type'] === 'Blog');
    assert.ok(list, `${file}: no Blog structured data on the list`);
    for (const entry of list.blogPost ?? []) {
      assert.equal(entry.author?.['@type'], 'Organization');
      assert.equal(entry.author.name, 'The Ambit project');
    }
    const articles = [...html.matchAll(/<article class="blog-card">([\s\S]*?)<\/article>/g)].map((m) => m[1]);
    assert.ok(articles.length > 0, `${file}: no cards on the list page`);
    assert.ok(articles.length <= POSTS_PER_PAGE, `${file}: more cards than the configured page size`);
    for (const article of articles) {
      const link = article.match(/<h2 class="blog-card-title"><a[^>]*href="([^"]+)"/);
      assert.ok(link, `${file}: a card has no h2 title link`);
      const post = posts.find((p) => p.permalink === link[1]);
      assert.ok(post, `${file}: card link ${link[1]} is not a published post`);
      cardLinks.push(post.permalink);
      assert.ok(article.includes(post.description), `${post.permalink}: card does not show the description`);
      assert.ok(article.includes('href="/blog/tags/'), `${post.permalink}: card does not show its tags`);
    }
  }
  assert.deepEqual(cardLinks, posts.length ? [...cardLinks].sort((a, b) => {
    const pa = posts.find((p) => p.permalink === a), pb = posts.find((p) => p.permalink === b);
    return new Date(pb.date) - new Date(pa.date);
  }) : []);
  assert.equal(cardLinks.length, posts.length, 'every published post is on a list page once');
  assert.equal(new Set(cardLinks).size, posts.length, 'no post is on two list pages');
});

test('/blog/rss.xml and /blog/atom.xml exist in the build and match the configured feed limit and post order', {skip: !hasBuild && 'run npm run build first'}, () => {
  const listFiles = listPageFiles();
  const ordered = [];
  for (const file of listFiles) {
    const html = readFileSync(file, 'utf8');
    for (const m of html.matchAll(/<h2 class="blog-card-title"><a[^>]*href="([^"]+)"/g)) ordered.push(m[1]);
  }
  const expected = ordered.slice(0, FEED_LIMIT).map((p) => `https://ambitproject.dev${p}`);
  assert.equal(expected.length, Math.min(posts.length, FEED_LIMIT));

  const rss = load(readFileSync(join(buildDir, 'blog', 'rss.xml'), 'utf8'), {xmlMode: true});
  assert.equal(rss('rss').length, 1, 'RSS root <rss> missing');
  assert.equal(rss('rss > channel').length, 1, 'RSS <channel> missing under <rss>');
  assert.equal(rss('rss > item').length, 0, 'RSS items must be inside channel');
  const rssItems = rss('rss > channel > item').toArray().map((item) => rss(item).children('link').first().text().trim());
  assert.deepEqual(rssItems, expected, 'RSS items differ from the latest posts within the feed limit');
  assert.equal(rss('rss > channel > item').length, Math.min(posts.length, FEED_LIMIT), 'RSS item count');

  const atom = load(readFileSync(join(buildDir, 'blog', 'atom.xml'), 'utf8'), {xmlMode: true});
  assert.equal(atom('feed').length, 1, 'Atom root <feed> missing');
  const atomItems = atom('feed > entry').toArray().map((entry) => atom(entry).children('link').first().attr('href'));
  assert.deepEqual(atomItems, expected, 'Atom entries differ from the latest posts within the feed limit');
  assert.equal(atom('feed > entry').length, Math.min(posts.length, FEED_LIMIT), 'Atom entry count');
  assert.equal(atom('entry').length, atom('feed > entry').length, 'Atom entries must be inside feed');
});

test('every release page in the build links to its Blog release post and keeps the changelog', {skip: !hasBuild && 'run npm run build first'}, () => {
  assert.ok(releasePosts.length >= 4);
  for (const post of releasePosts) {
    const file = join(buildDir, 'releases', `v${post.release_version}.html`);
    assert.ok(existsSync(file), `missing release page ${post.release_version}`);
    const html = readFileSync(file, 'utf8');
    assert.ok(html.includes('Read the release post:'), `v${post.release_version}: no release post line`);
    assert.ok(html.includes(`href="${post.permalink}"`), `v${post.release_version}: no link to ${post.permalink}`);
    assert.ok(html.includes(post.title), `v${post.release_version}: link does not name the post`);
    assert.ok(html.includes('What is new'), `v${post.release_version}: changelog missing`);
  }
});

test('a release with a summary shows the Objective line on the Releases list, a Better than table and its full notes folded on the page', {skip: !hasBuild && 'run npm run build first'}, () => {
  const summaries = readReleaseSummaries();
  assert.ok(Object.keys(summaries).length >= 2);
  const versions = [...readFileSync(join(siteDir, '..', 'CHANGELOG.md'), 'utf8').matchAll(/^## (\S+) \(\d{4}-\d{2}-\d{2}\)$/gm)].map((m) => m[1]);
  const listFiles = [join(buildDir, 'releases.html')];
  const pageDir = join(buildDir, 'releases', 'page');
  if (existsSync(pageDir)) {
    for (const f of readdirSync(pageDir).filter((x) => /^\d+\.html$/.test(x)).sort()) listFiles.push(join(pageDir, f));
  }
  const cards = new Map();
  for (const file of listFiles) {
    const $ = load(readFileSync(file, 'utf8'));
    $('main article').each((_, el) => {
      const href = $(el).find('h2 a').attr('href');
      if (href) cards.set(href, $(el));
    });
  }
  for (const [version, summary] of Object.entries(summaries)) {
    const previous = versions[versions.indexOf(version) + 1];
    if (summary.better) assert.ok(previous, `v${version}: no previous release`);
    const file = join(buildDir, 'releases', `v${version}.html`);
    assert.ok(existsSync(file), `missing release page ${version}`);
    const $ = load(readFileSync(file, 'utf8'));
    const details = $('.markdown details');
    assert.equal(details.length, 1, `v${version}: no details block`);
    assert.equal(details.find('summary').first().text().trim(), 'Full release notes', `v${version}: summary label`);
    assert.ok(details.text().length > 100, `v${version}: the full notes are missing from the details block`);
    const visible = $('.markdown').clone();
    visible.find('details').remove();
    const table = visible.find('table');
    if (summary.better) {
      assert.equal(table.length, 1, `v${version}: no Better than table`);
      assert.deepEqual(table.find('thead th').map((_, el) => $(el).text().trim()).get(), [`Before in ${previous}`, `Now in ${version}`], `v${version}: table header`);
      assert.equal(table.find('tbody tr').length, summary.better.length, `v${version}: table rows`);
    } else {
      assert.equal(table.length, 0, `v${version}: unexpected table`);
    }
    const visibleText = `${visible.text()} Full release notes`.replace(/\s+/g, ' ').trim();
    assert.ok(visibleText.split(' ').length <= 300, `v${version}: ${visibleText.split(' ').length} visible words`);
    assert.ok(visibleText.includes(summary.objective.replace(/[`*]/g, '')), `v${version}: the Objective is not visible at the top`);
    const card = cards.get(`/releases/v${version}`);
    assert.ok(card, `v${version}: no card on the Releases list`);
    const cardText = card.text().replace(/\s+/g, ' ').trim();
    assert.ok(cardText.includes(summary.objective.replace(/[`*]/g, '')), `v${version}: the list card does not show the Objective`);
    assert.ok(!cardText.includes('What is new'), `v${version}: the list card shows the full notes`);
    assert.equal(card.find('table').length, 0, `v${version}: the list card shows the table`);
    assert.ok(card.find(`a[href="/releases/v${version}"]`).length >= 2, `v${version}: the list card has no link to the page`);
  }
});

test('/why is a small page with a link and exactly one canonical to What we believe', {skip: !hasBuild && 'run npm run build first'}, () => {
  const file = join(buildDir, 'why.html');
  assert.ok(existsSync(file), 'build/why.html missing');
  const html = readFileSync(file, 'utf8');
  assert.ok(html.includes('href="/blog/what-we-believe"'));
  const canon = canonicalLinks(html);
  assert.equal(canon.length, 1, `/why must have exactly one canonical, found ${canon.join(', ')}`);
  const canonical = new URL(canon[0]);
  assert.equal(canonical.origin, 'https://ambitproject.dev');
  assert.equal(canonical.pathname, '/blog/what-we-believe');
  assert.ok(!html.includes('The Ambit project believes that an AI gateway for a company is seven jobs'), '/why repeats the post text');
});

test('/blog, the What we believe post and /why have descriptive HTML titles, and the post H1 stays short', {skip: !hasBuild && 'run npm run build first'}, () => {
  const titleOf = (file) => /<title[^>]*>([^<]*)<\/title>/i.exec(readFileSync(join(buildDir, file), 'utf8'))?.[1]?.trim();
  assert.equal(titleOf('blog.html'), 'Ambit blog: the AI gateway stack, essays and releases | Ambit');
  assert.equal(titleOf('blog/what-we-believe.html'), 'What we believe about AI gateways and open source | Ambit');
  assert.equal(titleOf('why.html'), 'What we believe about AI gateways and open source | Ambit');
  assert.match(readFileSync(join(buildDir, 'blog/what-we-believe.html'), 'utf8'), /<h1[^>]*>What we believe<\/h1>/);
});

test('wide tables on E4 and the stack page are focusable labelled scroll regions, and other docs tables are unchanged', {skip: !hasBuild && 'run npm run build first'}, () => {
  for (const [file, label] of [
    [htmlFile('/blog/a-part-or-a-stack'), 'E4'],
    [join(buildDir, 'docs', 'ai-gateway-stack.html'), 'stack page'],
  ]) {
    const html = readFileSync(file, 'utf8');
    const tables = (html.match(/<table\b/g) ?? []).length;
    assert.ok(tables > 0, `${label}: no tables`);
    const tags = scrollRegionTags(html);
    assert.equal(tags.length, tables, `${label}: not every table is in a scroll region`);
    for (const tag of tags) {
      assert.match(tag, /role="region"/, `${label}: ${tag}`);
      assert.match(tag, /tabindex="0"/, `${label}: ${tag}`);
      assert.match(tag, /aria-label="Table: [^"]+"/, `${label}: ${tag}`);
    }
    const wrapped = (html.match(/<div\b[^>]*class="table-scroll"[^>]*>\s*<table\b/g) ?? []).length;
    assert.equal(wrapped, tables, `${label}: a scroll region does not wrap a table`);
  }
  const other = readFileSync(join(buildDir, 'docs', 'agents.html'), 'utf8');
  assert.ok((other.match(/<table\b/g) ?? []).length > 0, 'docs/agents.html should still have a table');
  assert.equal((other.match(/class="table-scroll"/g) ?? []).length, 0, 'the scroll plugin must be scoped to Blog posts and the stack page');
});

test('docs/ai-gateway-stack is built with exact versions cells taken from the charts of this build, with no release number', {skip: !hasBuild && 'run npm run build first'}, () => {
  const file = join(buildDir, 'docs', 'ai-gateway-stack.html');
  assert.ok(existsSync(file), 'build/docs/ai-gateway-stack.html missing');
  const html = readFileSync(file, 'utf8');
  assert.ok(html.includes('The AI gateway stack on Kubernetes, layer by layer'));
  assert.ok(html.includes('pinned in the charts of this build'));
  assert.ok(!html.includes('The versions table is generated from charts/ambit'), 'the versions-table placeholder stayed in the page');
  const $ = load(html);
  const table = $('table').toArray().find((t) => {
    const heads = $(t).find('th').toArray().map((th) => $(th).text().trim());
    return heads.includes('Layer') && heads.includes('Part') && heads.includes('Version');
  });
  assert.ok(table, 'no versions table in the stack page');
  const rendered = $(table).find('tr').toArray()
    .map((tr) => $(tr).children('th,td').toArray().map((cell) => $(cell).text().trim()));
  const expected = stackVersionsTable(stackVersions()).children
    .map((row) => row.children.map((cell) => cell.children[0].value));
  assert.deepEqual(rendered, expected);
  assert.ok(!rendered.some((row) => row.some((cell) => /\b\d+\.\d+\.\d+ \(\d{4}-\d{2}-\d{2}\)/.test(cell))), 'a release number appeared in the versions table');
});

test('the sitemap has every published post and hides the Blog lists and /why, and has the pages of the site structure and the Proven overview; llms.txt in the build lists every post, the Proven report and the attack tests', {skip: !hasBuild && 'run npm run build first'}, () => {
  const sitemap = readFileSync(join(buildDir, 'sitemap.xml'), 'utf8');
  const locs = new Set([...sitemap.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]));
  for (const post of posts) assert.ok(locs.has(`https://ambitproject.dev${post.permalink}`), `sitemap misses ${post.permalink}`);
  const paths = [...locs].map((u) => new URL(u).pathname);
  for (const hidden of ['/blog/tags', '/blog/archive', '/blog/page', '/blog/authors', '/releases/archive', '/releases/page', '/search', '/why']) {
    assert.ok(!paths.some((p) => p === hidden || p.startsWith(`${hidden}/`)), `sitemap includes ${hidden}`);
  }
  for (const page of ['/proven', '/agent-control', '/access', '/audit-trail', '/sign-in', '/stack', '/compare', '/security', '/servers-tested', '/glossary']) assert.ok(paths.includes(page), `sitemap misses ${page}`);
  assert.ok(paths.includes('/proven/v0.9.0'), 'sitemap misses /proven/v0.9.0');
  const llmsText = readFileSync(join(buildDir, 'llms.txt'), 'utf8');
  const llms = urlsIn(llmsText);
  for (const post of posts) assert.ok(llms.has(`https://ambitproject.dev${post.permalink}`), `llms.txt misses ${post.permalink}`);
  assert.ok(llms.has('https://ambitproject.dev/docs/ai-gateway-stack'));
  assert.ok(llms.has('https://ambitproject.dev/why'));
  assert.ok(llms.has('https://ambitproject.dev/docs/attack-tests'), 'llms.txt misses the attack tests page');
  assert.ok(llmsText.includes('[Ambit Proven report](https://ambitproject.dev/proven):'), 'llms.txt misses the link to the newest Proven report');
  assert.ok(![...llms].some((u) => u.includes('/proven/v')), 'llms.txt names the Proven report of one version');
  assert.ok(llms.has('https://ambitproject.dev/servers-tested'), 'llms.txt misses the servers-tested page');
});

test('the servers-tested page has the exact answer, one canonical, and one table generated from its data file with counts that match the text', {skip: !hasBuild && 'run npm run build first'}, () => {
  const file = join(buildDir, 'servers-tested.html');
  assert.ok(existsSync(file), 'build/servers-tested.html missing');
  const html = readFileSync(file, 'utf8');
  assert.deepEqual(canonicalLinks(html), ['https://ambitproject.dev/servers-tested'], 'canonical');
  const servers = JSON.parse(readFileSync(join(siteDir, 'src', 'data', 'servers-tested.json'), 'utf8'));
  const counts = servers.reduce((n, s) => ({...n, [s.result]: (n[s.result] ?? 0) + 1}), {});
  const total = servers.length;
  const callWorks = counts['tool call works'] ?? 0;
  const working = callWorks + (counts['shows its tools'] ?? 0);
  const notWorking = (counts['needs your settings or account'] ?? 0) + (counts['does not start'] ?? 0);
  const requiresSettings = servers.filter((s) => s.settingsRequired).length;
  const YOUR_SETTINGS = 'Your own settings (the list marks them as required)';
  const $ = load(html);
  const text = $('main').text().replace(/\s+/g, ' ').trim();
  assert.ok(text.includes(`${working} of the ${total} container servers in ToolHive's public list start and show their tools through Ambit 0.10.0.`), 'the exact opening answer is missing');
  assert.ok(text.includes(`for ${callWorks} servers a tool call`), 'the tool call count is missing');
  assert.ok(text.includes(`${notWorking} do not start`), 'the not-start count is missing');
  assert.ok(text.includes(`The list marks settings as required for ${requiresSettings} servers`), 'the settings-required count is missing in How we tested');
  assert.ok(text.includes(`For the ${requiresSettings} servers whose list entry marks settings as required`), 'the settings-required count is missing in No real accounts');
  assert.equal(requiresSettings, 24);
  const noExtra = servers.filter((s) => !s.setting && !s.settingsRequired).length;
  assert.equal(noExtra, 29);
  assert.ok(text.includes(`${noExtra} were tested with no extra setting. Of all ${total} servers, ${notWorking} do not start`), 'the no-extra-setting and not-start counts are missing');
  assert.ok(!text.includes('29 ran with no extra setting. The other 14 do not start'), 'the old no-extra-setting sentence is present');
  assert.ok(text.includes('The test ran on 2026-12-24 with the 0.10.0 code before its release (commit 16cc1db1)'), 'the pre-release test commit is missing');
  assert.equal((text.match(/before its release/g) ?? []).length, 1, 'the pre-release test is stated more than once');
  assert.equal($('main table').length, 1, 'one table of servers expected');
  const table = $('main table').first();
  assert.deepEqual(table.find('thead th').map((_, el) => $(el).text().trim()).get(), ['Server', 'Result', 'Setting needed', 'Note']);
  const rows = table.find('tbody tr').toArray().map((tr) => $(tr).children('th,td').toArray().map((c) => $(c).text().trim()));
  assert.deepEqual(rows, servers.map((s) => [s.name, s.result, s.setting || (s.settingsRequired ? YOUR_SETTINGS : 'None'), s.note || '']));
  assert.equal(rows.filter((r) => r[2] === YOUR_SETTINGS).length, 24);
  const shown = rows.reduce((n, r) => ({...n, [r[1]]: (n[r[1]] ?? 0) + 1}), {});
  assert.deepEqual(shown, counts);
  assert.equal(shown['tool call works'], 6);
  assert.equal(shown['shows its tools'], 39);
  assert.equal(shown['needs your settings or account'], 9);
  assert.equal(shown['does not start'], 5);
  assert.equal(working, 45);
  assert.equal(notWorking, 14);
  const lower = text.toLowerCase();
  for (const bad of ['supports 108 servers', 'certified', 'compatible with all', 'supports mcp 2026-07-28']) assert.ok(!lower.includes(bad), `page includes "${bad}"`);
  assert.ok(!text.includes('in this checkout'), 'the page still says "in this checkout"');
  assert.ok(!text.includes('servers-tested.json'), 'the page still names the data file path');
  assert.ok(text.includes('ToolHive is an open-source project that runs MCP servers as containers in your cluster. Ambit uses it to run container servers'), 'the ToolHive definition is missing');
  assert.ok(text.includes('for a server that did not start, no setting of this test made it start'), 'the meaning of None for a failed server is missing');
});
