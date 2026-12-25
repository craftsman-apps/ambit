import type {ReactNode} from 'react';
import Head from '@docusaurus/Head';
import Layout from '@theme/Layout';
import Answer from '../components/Answer';
import {faqGroups, faqJsonLd} from '../data/faq';
import {useProven} from '../components/site/blocks';

const SITE = 'https://ambitproject.dev';
const DESCRIPTION = 'Questions and answers about Ambit, an open-source MCP gateway and LLM gateway for Kubernetes: security, install, how it compares, and what is experimental.';

export default function Faq(): ReactNode {
  const p = useProven();
  const groups = faqGroups(p);
  return (
    <Layout title="FAQ about the Ambit MCP gateway" description={DESCRIPTION}>
      <Head>
        <script type="application/ld+json">{JSON.stringify(faqJsonLd(SITE, p))}</script>
      </Head>
      <main className="container margin-vert--lg">
        <div className="row">
          <div className="col col--8 col--offset-2">
            <article className="markdown">
              <h1>Questions people ask about Ambit</h1>
              <p>Short answers. Ambit is alpha software, and each answer says what is experimental or measured on a test cluster. The <a href="/docs">documentation</a> has the detail.</p>
              {groups.map((g) => (
                <section key={g.id}>
                  <h2 id={g.id}>{g.title}</h2>
                  {g.items.map((i) => (
                    <div key={i.id}>
                      <h3 id={i.id}>{i.q}</h3>
                      {i.a.map((p, n) => <p key={n}><Answer text={p} /></p>)}
                    </div>
                  ))}
                </section>
              ))}
            </article>
          </div>
        </div>
      </main>
    </Layout>
  );
}
