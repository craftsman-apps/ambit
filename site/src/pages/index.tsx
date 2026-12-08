import type {ReactNode} from 'react';
import {useEffect, useRef} from 'react';
import Head from '@docusaurus/Head';
import Layout from '@theme/Layout';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import '../css/home.css';
import Sprite from '../components/home/Sprite';
import HomeSections from '../components/home/HomeSections';
import {attach} from '../components/home/behavior';

// The title and description say what Ambit is in the words people search ("MCP gateway", "LLM gateway"). The headline
// stays "The enterprise control proxy for AI agents" (docs/maintainers/tagline.md lists every place that must change together).
const TITLE = 'Open-source MCP gateway for AI agents on Kubernetes';
const DESCRIPTION = 'Open-source MCP and LLM gateway for Kubernetes. Each agent gets an owner, allowed tools, an audit trail (off by default) and a kill switch (experimental).';
// The same sentence as the paragraph under the headline (HomeSections.tsx). Structured data must match the page text.
const DEFINITION = 'Ambit is an open-source control proxy for AI agents, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (off by default) and a kill switch (experimental).';
const SITE = 'https://ambitproject.dev';
const REPO = 'https://github.com/craftsman-apps/ambit';
const NAME = 'Ambit (ambitproject.dev)';

export default function Home(): ReactNode {
  const {version, released} = useDocusaurusContext().siteConfig.customFields as {version: string; released: string};
  const root = useRef<HTMLElement>(null);
  useEffect(() => (root.current ? attach(root.current) : undefined), []);
  // No ratings or reviews: there are none. The version comes from CHANGELOG.md, like the text on the page.
  const structuredData = {
    '@context': 'https://schema.org',
    '@graph': [
      {'@type': 'WebSite', '@id': `${SITE}/#website`, url: SITE, name: NAME, description: DESCRIPTION, inLanguage: 'en'},
      {'@type': 'Organization', '@id': `${SITE}/#project`, name: NAME, url: SITE, sameAs: [REPO]},
      {
        '@type': ['SoftwareApplication', 'SoftwareSourceCode'],
        '@id': `${SITE}/#software`,
        name: NAME,
        description: DEFINITION,
        url: SITE,
        applicationCategory: 'DeveloperApplication',
        operatingSystem: 'Kubernetes',
        runtimePlatform: 'Kubernetes',
        softwareVersion: version,
        releaseNotes: `${SITE}/releases`,
        license: 'https://www.apache.org/licenses/LICENSE-2.0',
        codeRepository: REPO,
        sameAs: [REPO],
        installUrl: `${SITE}/docs/install`,
        offers: {'@type': 'Offer', price: '0', priceCurrency: 'USD'},
        publisher: {'@id': `${SITE}/#project`},
      },
    ],
  };
  return (
    <Layout title={TITLE} description={DESCRIPTION}>
      <Head>
        <meta name="twitter:title" content={`${TITLE} | Ambit`} />
        <meta name="twitter:description" content={DESCRIPTION} />
        <script type="application/ld+json">{JSON.stringify(structuredData)}</script>
      </Head>
      <main className="ah" ref={root}>
        <Sprite />
        <HomeSections version={version} released={released} />
      </main>
    </Layout>
  );
}
