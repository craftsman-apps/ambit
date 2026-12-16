import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, readFileSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {readBlogPosts, readReleasePosts} from './blog-posts.mjs';
import {extractFaq} from './blog-content.mjs';
import {stackVersions} from './stack-versions.mjs';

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

test('built pages of Blog posts exist, have BlogPosting with an Organization author, canonical and FAQPage only where there are questions', {skip: !hasBuild && 'run npm run build first'}, () => {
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
    }
    assert.ok(html.includes('By the Ambit project'), `${post.permalink}: no "By the Ambit project" byline`);
    assert.ok(html.includes(post.title), `${post.permalink}: no title in page text`);
    const canon = [...html.matchAll(/<link[^>]+rel="canonical"[^>]+href="([^"]+)"/g)].map((m) => m[1]);
    assert.deepEqual(canon, [`${site}${post.permalink}`], `${post.permalink}: canonical`);
  }
});

test('the Blog list shows title, date, description and tags newest first, with Organization authors in its Blog data', {skip: !hasBuild && 'run npm run build first'}, () => {
  const file = existsSync(join(buildDir, 'blog.html')) ? join(buildDir, 'blog.html') : join(buildDir, 'blog', 'index.html');
  assert.ok(existsSync(file), 'missing built /blog list page');
  const html = readFileSync(file, 'utf8');
  const list = jsonLd(html).find((x) => x['@type'] === 'Blog');
  assert.ok(list, 'no Blog structured data on the list');
  for (const entry of list.blogPost ?? []) {
    assert.equal(entry.author?.['@type'], 'Organization');
    assert.equal(entry.author.name, 'The Ambit project');
  }
  const ordered = [...posts].sort((a, b) => new Date(b.date) - new Date(a.date));
  let last = -1;
  for (const post of ordered) {
    const at = html.indexOf(`href="${post.permalink}"`);
    assert.ok(at >= 0, `the list does not link to ${post.permalink}`);
    assert.ok(at > last, `the list is not newest first at ${post.permalink}`);
    last = at;
    assert.ok(html.includes(post.description), `the list does not show the description of ${post.permalink}`);
  }
});

test('/blog/rss.xml and /blog/atom.xml exist in the build and list every published post', {skip: !hasBuild && 'run npm run build first'}, () => {
  for (const f of ['rss.xml', 'atom.xml']) {
    const file = join(buildDir, 'blog', f);
    assert.ok(existsSync(file), `build/blog/${f} missing`);
    const xml = readFileSync(file, 'utf8');
    assert.ok(xml.includes('<feed') || xml.includes('<rss'), f);
    const urls = urlsIn(xml);
    for (const post of posts) {
      assert.ok(urls.has(`https://ambitproject.dev${post.permalink}`), `${f} misses ${post.permalink}`);
    }
  }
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

test('/why is a small page with a link and a canonical to What we believe', {skip: !hasBuild && 'run npm run build first'}, () => {
  const file = join(buildDir, 'why.html');
  assert.ok(existsSync(file), 'build/why.html missing');
  const html = readFileSync(file, 'utf8');
  assert.ok(html.includes('href="/blog/what-we-believe"'));
  const canon = [...html.matchAll(/<link[^>]+rel="canonical"[^>]+href="([^"]+)"/g)].map((m) => m[1]);
  const canonical = canon.map((href) => new URL(href)).find((u) => u.origin === 'https://ambitproject.dev' && u.pathname === '/blog/what-we-believe');
  assert.ok(canonical, `/why canonical is ${canon.join(', ')}`);
  assert.ok(!html.includes('The Ambit project believes that an AI gateway for a company is seven jobs'), '/why repeats the post text');
});

test('docs/ai-gateway-stack is built with the versions table generated from the chart', {skip: !hasBuild && 'run npm run build first'}, () => {
  const file = join(buildDir, 'docs', 'ai-gateway-stack.html');
  assert.ok(existsSync(file), 'build/docs/ai-gateway-stack.html missing');
  const html = readFileSync(file, 'utf8');
  const v = stackVersions();
  assert.ok(html.includes('The AI gateway stack on Kubernetes, layer by layer'));
  assert.ok(!html.includes('The versions table is generated from charts/ambit'), 'the versions-table placeholder stayed in the page');
  for (const value of [v.agentgateway, v.toolhive, v.dex, v.hydra, v.valkey, v.otel, v.gatewayApi, v.ambit].filter(Boolean)) {
    assert.ok(html.includes(value), `versions table misses ${value}`);
  }
});

test('the sitemap has every published post and hides the Blog lists; llms.txt in the build lists every post', {skip: !hasBuild && 'run npm run build first'}, () => {
  const sitemap = readFileSync(join(buildDir, 'sitemap.xml'), 'utf8');
  const locs = new Set([...sitemap.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]));
  for (const post of posts) assert.ok(locs.has(`https://ambitproject.dev${post.permalink}`), `sitemap misses ${post.permalink}`);
  const paths = [...locs].map((u) => new URL(u).pathname);
  for (const hidden of ['/blog/tags', '/blog/archive', '/blog/page', '/blog/authors', '/releases/archive', '/releases/page', '/search']) {
    assert.ok(!paths.some((p) => p === hidden || p.startsWith(`${hidden}/`)), `sitemap includes ${hidden}`);
  }
  const llms = urlsIn(readFileSync(join(buildDir, 'llms.txt'), 'utf8'));
  for (const post of posts) assert.ok(llms.has(`https://ambitproject.dev${post.permalink}`), `llms.txt misses ${post.permalink}`);
  assert.ok(llms.has('https://ambitproject.dev/docs/ai-gateway-stack'));
  assert.ok(llms.has('https://ambitproject.dev/why'));
});
