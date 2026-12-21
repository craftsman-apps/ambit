import type {ReactNode} from 'react';
import {useEffect} from 'react';
import Head from '@docusaurus/Head';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import Page from '../components/site/Page';
import {oldHomeTarget} from '../data/home-anchors.ts';
import HomeSections from '../components/home/HomeSections';
import '../css/site-home.css';

// The title and description keep the phrase "enterprise AI gateway". The headline stays
// "The AI gateway stack for enterprises. Assembled, tested and security-reviewed."
const TITLE = 'Open-source enterprise AI gateway stack for Kubernetes';
const DESCRIPTION = 'Ambit is an open-source enterprise AI gateway stack for Kubernetes. Give each agent an owner, allowed tools, an audit trail, and a kill switch.';
// The same sentences as the headline, the sub-line and the line under the call diagram (HomeSections.tsx). Structured data must match the page text.
const DEFINITION = 'The AI gateway stack for enterprises. Open source. No paid edition. Give each agent an owner, allowed tools, an audit trail (on by default) and a kill switch (experimental). Ambit installs agentgateway, ToolHive, Dex, Valkey and ClickHouse in your cluster and joins them.';
const SITE = 'https://ambitproject.dev';
const REPO = 'https://github.com/craftsman-apps/ambit';
const NAME = 'Ambit (ambitproject.dev)';

export default function Home(): ReactNode {
  const {version} = useDocusaurusContext().siteConfig.customFields as {version: string};
  // A link to a section of the old home page (#stack, #faq, ...) goes to where the section is now, also when only the hash changes.
  useEffect(() => {
    const go = () => { const target = oldHomeTarget(window.location.hash); if (target) window.location.replace(target); };
    go();
    window.addEventListener('hashchange', go);
    return () => window.removeEventListener('hashchange', go);
  }, []);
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
    <Page title={TITLE} description={DESCRIPTION} page="home">
      <Head>
        <meta name="twitter:title" content={`${TITLE} | Ambit`} />
        <meta name="twitter:description" content={DESCRIPTION} />
        <script type="application/ld+json">{JSON.stringify(structuredData)}</script>
      </Head>
      <HomeSections />
    </Page>
  );
}
