import type {Config} from '@docusaurus/types';
import type * as Preset from '@docusaurus/preset-classic';
import {readFileSync} from 'node:fs';
import {latestRelease, latestReleaseDate} from './scripts/check-install-version.mjs';

const config: Config = {
  title: 'Ambit',
  tagline: 'The enterprise control proxy for AI agents.',
  url: 'https://ambitproject.dev',
  baseUrl: '/',
  trailingSlash: false,
  favicon: 'brand/ambit-icon.svg',
  // The homepage shows the newest released version and its date. CHANGELOG.md gets its "## x.y.z (date)" heading in the release PR.
  customFields: (cl => ({version: latestRelease(cl), released: latestReleaseDate(cl)}))(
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
        editUrl: ({docPath}) => `https://github.com/craftsman-apps/ambit/edit/main/docs/${docPath}`,
      },
      blog: {
        path: './generated-releases',   // made from CHANGELOG.md by scripts/releases-pages.mjs
        routeBasePath: 'releases',
        blogTitle: 'Releases',
        blogSidebarTitle: 'Releases',
        blogSidebarCount: 'ALL',
        showReadingTime: false,
        onUntruncatedBlogPosts: 'ignore',   // no truncate marker: the list page shows each version in full
        feedOptions: {type: ['rss', 'atom'], title: 'Ambit releases', description: 'Ambit release notes'},
      },
      theme: {customCss: './src/css/custom.css'},
      sitemap: {changefreq: 'weekly'},
    } satisfies Preset.Options,
  ]],
  themes: [[
    '@easyops-cn/docusaurus-search-local',
    {hashed: true, docsDir: '../docs', docsRouteBasePath: 'docs', indexBlog: false, indexPages: true},
  ]],
  themeConfig: {
    image: 'img/ambit-social.png',
    metadata: [{name: 'description', content: 'The enterprise control proxy for AI agents. Give each agent an owner, allowed tools, an audit trail, and a kill switch.'}],
    colorMode: {respectPrefersColorScheme: true, disableSwitch: false},   // owner: dark mode with a switch
    navbar: {
      logo: {alt: 'Ambit', src: 'brand/ambit-logo.svg', srcDark: 'brand/ambit-logo-dark.svg'},
      items: [
        {type: 'docSidebar', sidebarId: 'docs', position: 'left', label: 'Docs'},
        {to: '/releases', label: 'Releases', position: 'left'},
        {href: 'https://github.com/craftsman-apps/ambit', label: 'GitHub', position: 'right'},
      ],
    },
    footer: {
      style: 'light',
      links: [
        {title: 'Project', items: [
          {label: 'GitHub', href: 'https://github.com/craftsman-apps/ambit'},
          {label: 'Security policy', href: 'https://github.com/craftsman-apps/ambit/security/policy'},
          {label: 'License (Apache-2.0)', href: 'https://github.com/craftsman-apps/ambit/blob/main/LICENSE'},
        ]},
      ],
      copyright: 'Ambit is Alpha software. Apache-2.0.',
    },
  } satisfies Preset.ThemeConfig,
};
export default config;
