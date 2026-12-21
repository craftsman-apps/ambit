import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, readdirSync, readFileSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {normalizeTags} from '@docusaurus/utils';
import {getTagsFile} from '@docusaurus/utils-validation';
import siteConfig from '../docusaurus.config.ts';
import {FEED_LIMIT, FIXED_TAGS, POSTS_PER_PAGE, parseFrontMatter, readBlogPosts, readReleasePosts, sentenceCount} from './blog-posts.mjs';
import {extractFaq} from './blog-content.mjs';
import {releasePages} from './releases-pages.mjs';
import {blogPostingLd, faqPageLd} from '../src/data/blog.ts';

const siteDir = fileURLToPath(new URL('../', import.meta.url));
const blogDir = join(siteDir, 'blog');
const staticDir = join(siteDir, 'static');
const config = readFileSync(join(siteDir, 'docusaurus.config.ts'), 'utf8');
const changelog = readFileSync(join(siteDir, '..', 'CHANGELOG.md'), 'utf8');
const posts = readBlogPosts(blogDir);
const llms = readFileSync(join(staticDir, 'llms.txt'), 'utf8');

test('every post has a title, a description of at most two sentences, a date, an image, tags of the fixed set and the one author', () => {
  assert.ok(posts.length >= 4);
  const images = new Set();
  for (const p of posts) {
    assert.ok(p.title?.trim(), `${p.file}: no title`);
    assert.ok(p.description?.trim(), `${p.file}: no description`);
    assert.ok(sentenceCount(p.description) >= 1 && sentenceCount(p.description) <= 2,
      `${p.file}: description has ${sentenceCount(p.description)} sentences`);
    assert.match(String(p.date), /^\d{4}-\d{2}-\d{2}/, `${p.file}: date`);
    assert.ok(!Number.isNaN(new Date(p.date).getTime()), `${p.file}: invalid date`);
    const fileDate = p.file.match(/^(\d{4}-\d{2}-\d{2})-/)?.[1];
    assert.equal(fileDate, String(p.date).slice(0, 10), `${p.file}: filename date and front matter date differ`);
    assert.match(p.image ?? '', /^\/img\/blog\/[A-Za-z0-9._-]+$/, `${p.file}: image`);
    assert.ok(existsSync(join(staticDir, p.image)), `${p.file}: image file ${p.image} missing`);
    assert.ok(!images.has(p.image), `${p.file}: image ${p.image} is shared with another post`);
    images.add(p.image);
    assert.ok(Array.isArray(p.tags) && p.tags.length > 0, `${p.file}: no tags`);
    for (const tag of p.tags) assert.ok(FIXED_TAGS.includes(tag), `${p.file}: tag ${tag} is not in the fixed set`);
    assert.deepEqual(p.authors, ['ambit'], `${p.file}: author must be the one entry "The Ambit project"`);
    assert.ok(!('author' in p) && !('author_url' in p) && !('author_image_url' in p), `${p.file}: legacy author field`);
    assert.ok(!p.draft || p.draft === true, `${p.file}: draft must be boolean`);
  }
});

test('every image under site/static/img/blog is used by a post', () => {
  const dir = join(staticDir, 'img', 'blog');
  assert.ok(existsSync(dir), 'site/static/img/blog missing');
  const used = posts.map((p) => p.image.replace(/^\/img\/blog\//, ''));
  assert.equal(new Set(used).size, used.length);
  for (const f of readdirSync(dir)) assert.ok(used.includes(f), `site/static/img/blog/${f} is not used by any post`);
});

test('the author map has one entry: The Ambit project with the Ambit logo and no personal link', () => {
  const authors = readFileSync(join(blogDir, 'authors.yml'), 'utf8');
  const keys = authors.split('\n').filter((l) => /^[A-Za-z0-9_-]+:\s*$/.test(l));
  assert.deepEqual(keys, ['ambit:']);
  assert.ok(authors.includes('name: The Ambit project'));
  assert.ok(authors.includes('image_url: /brand/ambit-icon.svg'));
  assert.ok(existsSync(join(siteDir, '..', 'docs', 'assets', 'brand', 'ambit-icon.svg')));
  assert.ok(!/https?:\/\/|^\s+(url|email|socials):|twitter|linkedin|github\.com\//im.test(authors));
});

test('the tags file holds exactly the fixed tag set', () => {
  const tags = readFileSync(join(blogDir, 'tags.yml'), 'utf8');
  const keys = tags.split('\n').filter((l) => /^[a-z0-9-]+:\s*$/.test(l)).map((l) => l.replace(':', ''));
  assert.deepEqual([...keys].sort(), [...FIXED_TAGS].sort());
});

test('the blog plugin, navbar, sitemap and search settings are the ones the task asks for', () => {
  assert.ok(config.includes("id: 'blog'"));
  assert.ok(config.includes("path: './blog'"));
  assert.ok(config.includes("routeBasePath: 'blog'"));
  assert.ok(/feedOptions: \{type: \['rss', 'atom'\]/.test(config));
  assert.ok(config.includes("authorsMapPath: 'authors.yml'"));
  assert.ok(config.includes("tags: 'tags.yml'"));
  assert.ok(config.includes("onInlineTags: 'throw'"));
  assert.ok(config.includes("path: './generated-releases'"));
  assert.ok(config.includes("routeBasePath: 'releases'"));
  assert.ok(config.includes('indexBlog: false'), 'local search stays as it is');
  assert.ok(config.includes('postsPerPage: POSTS_PER_PAGE'));
  assert.ok(config.includes('limit: FEED_LIMIT'));
  assert.equal(POSTS_PER_PAGE, 10);
  assert.equal(FEED_LIMIT, 20);
  const releasesAt = config.indexOf("to: '/releases'");
  const blogAt = config.indexOf("to: '/blog'");
  const githubAt = config.indexOf("href: 'https://github.com/craftsman-apps/ambit', label: 'GitHub'");
  assert.ok(releasesAt > 0 && blogAt > releasesAt && githubAt > blogAt, 'Blog must be in the navbar after Releases');
  for (const pattern of ["'/blog/page/**'", "'/blog/tags/**'", "'/blog/archive'", "'/why'"]) assert.ok(config.includes(pattern), pattern);
});

test('a fixture post with a tag outside the fixed set fails the Docusaurus tag check with the real plugin options', async () => {
  const pluginEntry = (siteConfig.plugins ?? []).find((p) => Array.isArray(p) && p[0] === '@docusaurus/plugin-content-blog');
  assert.ok(pluginEntry, 'the Blog plugin entry is missing from docusaurus.config.ts');
  const options = pluginEntry[1];
  assert.equal(options.onInlineTags, 'throw');
  assert.equal(options.tags, 'tags.yml');
  const fixture = join(siteDir, 'scripts', 'fixtures', 'blog-unknown-tag.md');
  const {data} = parseFrontMatter(readFileSync(fixture, 'utf8'));
  assert.deepEqual(data.tags, ['quick-tips']);
  assert.ok(!FIXED_TAGS.includes(data.tags[0]));
  const contentPath = join(siteDir, options.path);
  const tagsFile = await getTagsFile({tags: options.tags, contentPaths: {contentPath}});
  assert.throws(() => normalizeTags({
    options,
    source: 'fixtures/blog-unknown-tag.md',
    frontMatterTags: data.tags,
    tagsBaseRoutePath: '/blog/tags',
    tagsFile,
  }), /not defined in tags\.yml/);
});

test('FAQ extraction strips marks and reads an independent fixture', () => {
  const md = '## Questions\n\n**What is it?**\nIt is a [thing](/docs/x) with `code`.\n\n**Why?**\nBecause **yes**.\n';
  assert.deepEqual(extractFaq(md), [
    {q: 'What is it?', a: 'It is a thing with code.'},
    {q: 'Why?', a: 'Because yes.'},
  ]);
  assert.deepEqual(extractFaq('## Sources\n\nNo questions here.\n'), []);
});

test('a description of more than two sentences is reported by the helper', () => {
  assert.equal(sentenceCount('One. Two.'), 2);
  assert.equal(sentenceCount('Ambit 0.7.0 is small. It fixes one thing.'), 2);
  assert.equal(sentenceCount('One. Two. Three.'), 3);
});

test('a post with a Questions section has FAQ items; posts without one have none', () => {
  const withFaq = posts.filter((p) => extractFaq(p.body).length > 0).map((p) => p.file);
  assert.ok(withFaq.length >= 3);
  for (const post of posts) {
    const items = extractFaq(post.body);
    const hasSection = /^##\s+Questions\s*$/im.test(post.body);
    assert.equal(items.length > 0, hasSection, `${post.file}: FAQ data and Questions section differ`);
    for (const item of items) {
      assert.ok(item.q.endsWith('?'), `${post.file}: question "${item.q}"`);
      assert.ok(item.a.length > 10, `${post.file}: answer for "${item.q}"`);
      assert.ok(!/\]\(|\*\*|`/.test(item.q + item.a), `${post.file}: marks left in FAQ text`);
    }
  }
});

test('structured data helpers write a BlogPosting with an Organization author and FAQPage for questions', () => {
  const posting = blogPostingLd({
    url: 'https://ambitproject.dev/blog/what-we-believe',
    title: 'What we believe',
    description: 'Description.',
    datePublished: '2026-12-14T00:00:00.000Z',
    imageUrl: 'https://ambitproject.dev/img/blog/what-we-believe.png',
    keywords: ['Point of view'],
  });
  assert.equal(posting['@type'], 'BlogPosting');
  assert.equal(posting.author['@type'], 'Organization');
  assert.equal(posting.author.name, 'The Ambit project');
  assert.ok(posting.author.logo.url.endsWith('/brand/ambit-icon.svg'));
  assert.equal(posting.image.url, 'https://ambitproject.dev/img/blog/what-we-believe.png');
  const faq = faqPageLd([{q: 'What is it?', a: 'A thing.'}]);
  assert.equal(faq['@type'], 'FAQPage');
  assert.equal(faq.mainEntity[0].acceptedAnswer.text, 'A thing.');
});

test('opinion posts start with the short answer and have dated sources and related docs', () => {
  const opinion = posts.filter((p) => !p.tags.includes('release'));
  assert.ok(opinion.length >= 4);
  for (const p of opinion) {
    assert.ok(p.body.trimStart().startsWith('**Short answer.**'), `${p.file}: no short answer at the top`);
    assert.match(p.body, /^## Sources$/m, `${p.file}: no Sources section`);
    assert.match(p.body, /read on \d{4}-\d{2}-\d{2}/i, `${p.file}: sources have no date`);
    assert.match(p.body, /^## Related docs$/m, `${p.file}: no Related docs section`);
    assert.match(p.body, /\]\(\/docs\//, `${p.file}: no link to a docs page`);
    assert.match(p.body, /https:\/\//, `${p.file}: sources have no URL`);
  }
});

test('every release post has the tag release, a version in the front matter that matches its release date, and its version page links to it', () => {
  const dates = Object.fromEntries([...changelog.matchAll(/^## (\S+) \((\d{4}-\d{2}-\d{2})\)$/gm)].map(([, v, d]) => [v, d]));
  const releasePosts = readReleasePosts(blogDir);
  assert.ok(releasePosts.length >= 4);
  for (const p of releasePosts) {
    assert.deepEqual(p.tags, ['release'], `${p.file}: release tag`);
    assert.ok(String(p.release_version) in dates, `${p.file}: version ${p.release_version} not in CHANGELOG.md`);
    assert.equal(String(p.date), dates[p.release_version], `${p.file}: release date differs from CHANGELOG.md`);
  }
  const pages = releasePages(changelog);
  for (const p of releasePosts.filter((x) => !x.draft)) {
    const page = pages.find((x) => x.version === p.release_version);
    assert.ok(page, `no release page for ${p.release_version}`);
    assert.ok(page.content.includes(`Read the release post: [${p.title}](${p.permalink})`), `${p.file}: release page does not link to the post`);
    assert.ok(page.content.includes(`description: ${JSON.stringify(p.description)}`), `${p.file}: release page does not use the post description`);
    assert.ok(!page.content.includes('## Ambit '), `${p.file}: release page repeats the post heading`);
  }
});

test('llms.txt lists every published post, the stack page and /why', () => {
  const urls = new Set([...llms.matchAll(/https?:\/\/[^\s)\]"'<>]+/g)].map((m) => m[0].replace(/[.,;:]+$/, '')));
  for (const p of posts.filter((x) => !x.draft)) {
    assert.ok(urls.has(`https://ambitproject.dev${p.permalink}`), `llms.txt does not list ${p.permalink}`);
    assert.ok(llms.includes(p.title), `llms.txt does not name ${p.title}`);
  }
  assert.ok(urls.has('https://ambitproject.dev/docs/ai-gateway-stack'));
  assert.ok(urls.has('https://ambitproject.dev/why'));
});
