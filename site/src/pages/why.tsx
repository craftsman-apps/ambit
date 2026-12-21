import type {ReactNode} from 'react';
import Head from '@docusaurus/Head';
import Link from '@docusaurus/Link';
import Layout from '@theme/Layout';

const SITE = 'https://ambitproject.dev';
const POST = '/blog/what-we-believe';
const DESCRIPTION = 'What the Ambit project believes about AI gateways, open source and the work of joining the parts.';

// /why is a small signpost to the post "What we believe". The page does not repeat the post: search engines see the
// post as the one copy (rel=canonical), and a reader gets a link to it.
export default function Why(): ReactNode {
  return (
    <Layout title="What we believe about AI gateways and open source" description={DESCRIPTION}>
      <Head>
        <link rel="canonical" href={`${SITE}${POST}`} />
      </Head>
      <main className="container margin-vert--lg">
        <div className="row">
          <article className="col col--8 col--offset-2 markdown">
            <h1>What we believe</h1>
            <p>{DESCRIPTION}</p>
            <p><Link to={POST}>Read the post: What we believe</Link></p>
          </article>
        </div>
      </main>
    </Layout>
  );
}
