import type {Config} from '@docusaurus/types';
import type * as Preset from '@docusaurus/preset-classic';
import {existsSync, readFileSync, readdirSync} from 'node:fs';
import {latestRelease, latestReleaseDate} from './scripts/check-install-version.mjs';
import {attachBlogFaq} from './scripts/blog-content.mjs';
import remarkStackVersions from './scripts/stack-versions.mjs';
import {POSTS_PER_PAGE, FEED_LIMIT} from './scripts/blog-posts.mjs';
import {readReports, provenNumbers} from './scripts/proven-lib.mjs';
import rehypeScrollTables from './scripts/scroll-tables.mjs';

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');
const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

// The homepage stack table shows the version each part is pinned to in the charts of this build, so it cannot go out of date.
function stackVersions() {
  const chart = read('../charts/ambit/Chart.yaml');
  const values = read('../charts/ambit/values.yaml');
  const dep = (name: string) => chart.match(new RegExp(`- name: ${escapeRe(name)}\\n\\s+version: (\\S+)`))?.[1] ?? '';
  const tag = (repo: string) => values.match(new RegExp(`${escapeRe(repo)}:([^@\\s]+)`))?.[1] ?? '';
  const dex = values.match(/repository: ghcr\.io\/dexidp\/dex\n\s+tag: ([^@\s]+)/)?.[1] ?? '';
  const gatewayApiFile = readdirSync(new URL('../deploy/crds/', import.meta.url)).find((f) => /^gateway-api-standard-v\d/.test(f)) ?? '';
  return {
    agentgateway: dep('agentgateway'),
    toolhive: dep('toolhive-operator'),
    dex,
    hydra: tag('oryd/hydra'),
    ratelimit: tag('envoyproxy/ratelimit'),
    valkey: tag('valkey/valkey'),
    otel: tag('otel/opentelemetry-collector-contrib'),
    clickhouse: tag('clickhouse/clickhouse-server'),
    gatewayApi: gatewayApiFile.replace(/^gateway-api-standard-/, '').replace(/\.yaml$/, ''),
  };
}

// The numbers of the newest Ambit Proven report (src/data/proven), for the home and the feature pages.
function provenFacts() {
  const dir = new URL('./src/data/proven/', import.meta.url);
  const [newest] = existsSync(dir) ? readReports(dir.pathname) : [];
  return newest ? provenNumbers(newest.report) : null;
}

const newestReport: string | undefined = provenFacts()?.version;

const config: Config = {
  title: 'Ambit',
  tagline: 'The AI gateway stack for enterprises. Assembled, tested and security-reviewed.',
  url: 'https://ambitproject.dev',
  baseUrl: '/',
  trailingSlash: false,
  favicon: 'brand/ambit-icon.svg',
  // The homepage shows the newest released version and its date. CHANGELOG.md gets its "## x.y.z (date)" heading in the release PR.
  customFields: (cl => ({version: latestRelease(cl), released: latestReleaseDate(cl), stack: stackVersions(), proven: provenFacts()}))(
    readFileSync(new URL('../CHANGELOG.md', import.meta.url), 'utf8')),
  organizationName: 'craftsman-apps',
  projectName: 'ambit',
  onBrokenLinks: 'throw',
  onBrokenAnchors: 'throw',
  markdown: {format: 'detect', hooks: {onBrokenMarkdownLinks: 'throw'}},   // .md files are plain CommonMark: the docs contain <vendor>-style text MDX rejects
  staticDirectories: ['static', '../docs/assets'],   // serves /brand/*.svg for the landing page
  i18n: {defaultLocale: 'en', locales: ['en']},
  clientModules: ['./src/analytics.mjs'],   // PostHog page views, production host only
  presets: [[
    'classic',
    {
      docs: {
        path: '../docs',
        routeBasePath: 'docs',
        sidebarPath: './sidebars.ts',
        exclude: ['maintainers/**', 'superpowers/**', 'assets/**'],
        remarkPlugins: [remarkStackVersions],   // fills the versions table in docs/ai-gateway-stack.md from charts/ambit
        rehypePlugins: [[rehypeScrollTables, {files: ['/docs/ai-gateway-stack.md']}]],   // wide tables on the stack page only
        editUrl: ({docPath}) => `https://github.com/craftsman-apps/ambit/edit/main/docs/${docPath}`,
      },
      blog: {
        path: './generated-releases',   // made from CHANGELOG.md by scripts/releases-pages.mjs
        routeBasePath: 'releases',
        blogTitle: 'Ambit releases: notes for each version',
        blogDescription: 'Release notes of Ambit, the open-source MCP gateway and LLM gateway for Kubernetes: what is new in each version and what to do when you upgrade.',
        blogSidebarTitle: 'Releases',
        blogSidebarCount: 'ALL',
        showReadingTime: false,
        onUntruncatedBlogPosts: 'throw',   // the list page shows the Objective line only (scripts/releases-pages.mjs adds the marker)
        feedOptions: {type: ['rss', 'atom'], title: 'Ambit releases', description: 'Ambit release notes'},
      },
      theme: {customCss: './src/css/custom.css'},
      // The search page, the paged and archive lists of releases and the Blog, and /why are not pages to find in a search
      // engine: /why is an alias whose canonical link points to the post. /proven is the Ambit Proven overview, a page of its own.
      // The lastmod date of each page comes from git history; site.yml checks out the full history (fetch-depth: 0) for it.
      sitemap: {changefreq: 'weekly', lastmod: 'date', ignorePatterns: ['/search', '/releases/page/**', '/releases/archive', '/blog/page/**', '/blog/tags/**', '/blog/tags', '/blog/archive', '/blog/authors/**', '/why']},
    } satisfies Preset.Options,
  ]],
  plugins: [
    './plugins/proven.mjs',   // /proven and /proven/v<version> from src/data/proven/*.json (AP10)
    [
      '@docusaurus/plugin-content-blog',
      {
        id: 'blog',
        path: './blog',
        routeBasePath: 'blog',
        blogTitle: 'Ambit blog: the AI gateway stack, essays and releases',
        blogDescription: 'The Ambit project\'s point of view on AI gateways, open-source stacks, audit and releases.',
        blogSidebarCount: 0,
        postsPerPage: POSTS_PER_PAGE,
        showReadingTime: false,
        onUntruncatedBlogPosts: 'ignore',   // the list shows each post's description, not its full text
        authorsMapPath: 'authors.yml',      // one entry: The Ambit project, with the Ambit logo
        tags: 'tags.yml',                   // the fixed tag set; a tag not in this file fails the build
        onInlineTags: 'throw',
        processBlogPosts: attachBlogFaq,    // adds metadata.faq for posts with a Questions section (FAQPage structured data)
        rehypePlugins: [[rehypeScrollTables, {files: ['/site/blog/']}]],   // wide tables on Blog posts only
        feedOptions: {type: ['rss', 'atom'], title: 'Ambit blog', description: 'Posts of the Ambit project', limit: FEED_LIMIT},
      },
    ],
  ],
  themes: [[
    '@easyops-cn/docusaurus-search-local',
    {hashed: true, docsDir: '../docs', docsRouteBasePath: 'docs', indexBlog: false, indexPages: true},
  ]],
  themeConfig: {
    image: 'img/ambit-social.png',
    metadata: [
      {name: 'description', content: 'Ambit is an open-source enterprise AI gateway stack for Kubernetes. Give each agent an owner, allowed tools, an audit trail, and a kill switch.'},
      {property: 'og:type', content: 'website'},
      {property: 'og:site_name', content: 'Ambit (ambitproject.dev)'},
    ],
    colorMode: {defaultMode: 'dark', respectPrefersColorScheme: true, disableSwitch: false},   // owner: dark first, with a switch
    navbar: {
      logo: {alt: 'Ambit', src: 'brand/ambit-logo.svg', srcDark: 'brand/ambit-logo-dark.svg'},
      items: [
        {type: 'html', position: 'left', value: '<span class="navbar-alpha">alpha</span>'},
        // One Product menu with two groups; custom.css lays the groups out as two columns.
        {type: 'dropdown', label: 'Product', position: 'left', className: 'navbar-product', items: [
          {type: 'html', value: '<span class="nav-group">Features</span>', className: 'nav-group-item'},
          {to: '/agent-control', label: 'Agent control'},
          {to: '/access', label: 'Models, tools and budgets'},
          {to: '/audit-trail', label: 'Audit trail'},
          {to: '/sign-in', label: 'Sign-in and offboarding'},
          {type: 'html', value: '<span class="nav-group">What Ambit is</span>', className: 'nav-group-item'},
          {to: '/stack', label: 'The stack'},
          {to: '/compare', label: 'Compare'},
          {to: '/security', label: 'Security and status'},
          {to: '/servers-tested', label: 'Servers we tested'},
        ]},
        {to: '/proven', label: 'Ambit Proven', position: 'left', activeBasePath: '/proven'},
        {type: 'docSidebar', sidebarId: 'docs', position: 'left', label: 'Docs'},
        {to: '/releases', label: 'Releases', position: 'left'},
        {to: '/blog', label: 'Blog', position: 'left'},
        {href: 'https://github.com/craftsman-apps/ambit', label: 'GitHub', position: 'right'},
        {to: '/docs/quick-start', label: 'Get started', position: 'right', className: 'navbar-go'},
      ],
    },
    footer: {
      style: 'light',
      links: [
        {title: 'Product', items: [
          {label: 'The stack', to: '/stack'},
          {label: 'Compare', to: '/compare'},
          {label: 'Security and status', to: '/security'},
          {label: 'Servers we tested', to: '/servers-tested'},
        ]},
        {title: 'Features', items: [
          {label: 'Agent control', to: '/agent-control'},
          {label: 'Models, tools and budgets', to: '/access'},
          {label: 'Audit trail', to: '/audit-trail'},
          {label: 'Sign-in and offboarding', to: '/sign-in'},
        ]},
        {title: 'Proof', items: [
          {label: 'Ambit Proven', to: '/proven'},
          ...(newestReport ? [{label: `Ambit Proven report: v${newestReport}`, to: `/proven/v${newestReport}`}] : []),
          {label: 'Compliance mapping', to: '/docs/compliance'},
        ]},
        {title: 'Learn', items: [
          {label: 'Quick start', to: '/docs/quick-start'},
          {label: 'Docs', to: '/docs'},
          {label: 'What is an MCP gateway?', to: '/docs/mcp-gateway'},
          {label: 'Blog', to: '/blog'},
          {label: 'FAQ', to: '/faq'},
          {label: 'Glossary', to: '/glossary'},
        ]},
        {title: 'Project', items: [
          {label: 'GitHub', href: 'https://github.com/craftsman-apps/ambit'},
          {label: 'Releases', to: '/releases'},
          {label: 'Changelog', href: 'https://github.com/craftsman-apps/ambit/blob/main/CHANGELOG.md'},
          {label: 'License (Apache-2.0)', href: 'https://github.com/craftsman-apps/ambit/blob/main/LICENSE'},
          {label: 'Security policy', href: 'https://github.com/craftsman-apps/ambit/security/policy'},
        ]},
      ],
      copyright: 'The AI gateway stack for enterprises. Ambit is Alpha software. Apache-2.0.',
    },
  } satisfies Preset.ThemeConfig,
};
export default config;
