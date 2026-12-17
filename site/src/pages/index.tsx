import type {ReactNode} from 'react';
import {useEffect, useRef} from 'react';
import Head from '@docusaurus/Head';
import Layout from '@theme/Layout';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import '../css/home.css';
import Sprite from '../components/home/Sprite';
import HomeSections, {type StackVersions} from '../components/home/HomeSections';
import {attach} from '../components/home/behavior';

// The title and description keep the phrase "enterprise AI gateway". The headline stays
// "The AI gateway stack for enterprises. Assembled, tested and security-reviewed."
const TITLE = 'Open-source enterprise AI gateway stack for Kubernetes';
const DESCRIPTION = 'Ambit is an open-source enterprise AI gateway stack for Kubernetes: agentgateway, ToolHive, Dex, Valkey and ClickHouse, assembled, tested and security-reviewed. Give each agent an owner, allowed tools, an audit trail, and a kill switch. No paid edition.';
// The same sentences as the definition paragraph and sub-line under the headline (HomeSections.tsx). Structured data must match the page text.
const DEFINITION = 'Ambit is an open-source enterprise AI gateway stack for Kubernetes. It installs and joins agentgateway for model and MCP traffic, ToolHive for MCP servers, Dex for company sign-in, Valkey for budgets and ClickHouse for audit. Give each agent an owner, allowed tools, an audit trail (on by default) and a kill switch (experimental). No paid edition.';
const SITE = 'https://ambitproject.dev';
const REPO = 'https://github.com/craftsman-apps/ambit';
const NAME = 'Ambit (ambitproject.dev)';

export default function Home(): ReactNode {
  const {version, released, stack} = useDocusaurusContext().siteConfig.customFields as {version: string; released: string; stack: StackVersions};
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
        <HomeSections version={version} released={released} stack={stack} />
      </main>
    </Layout>
  );
}
