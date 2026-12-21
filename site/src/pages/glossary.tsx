import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import Page from '../components/site/Page';
import {TERMS} from '../data/terms.ts';

const TITLE = 'Glossary: the technical terms on the Ambit site';
const DESCRIPTION = 'Every technical term that the Ambit site explains with a note, from access rule to VEX file, in plain words and in alphabetical order.';

// Every note of src/data/terms.ts in full, A to Z. Each note on another page links here, to the term's own entry.
export default function Glossary(): ReactNode {
  const sorted = Object.entries(TERMS).sort(([, a], [, b]) => a.title.localeCompare(b.title, 'en', {sensitivity: 'base'}));
  const letters = [...new Set(sorted.map(([, t]) => t.title[0].toUpperCase()))];
  return (
    <Page title={TITLE} description={DESCRIPTION} page="glossary">
      <header className="top"><div className="wrap">
        <p className="crumb"><Link to="/">Ambit</Link> / Glossary</p>
        <h1>Glossary</h1>
        <p className="lede">Each technical word on the Ambit site has a dotted underline where it first appears on a page. Its note is here too, in alphabetical order.</p>
        <nav className="az" aria-label="Letters">{letters.map((l) => <a key={l} href={`#letter-${l}`}>{l}</a>)}</nav>
      </div></header>
      <div className="wrap">
        {letters.map((l) => (
          <section key={l} id={`letter-${l}`}>
            <h2>{l}</h2>
            <dl>
              {sorted.filter(([, t]) => t.title[0].toUpperCase() === l).map(([id, t]) => (
                <div key={id} id={id}><dt>{t.title}</dt><dd>{t.text}</dd></div>
              ))}
            </dl>
          </section>
        ))}
      </div>
    </Page>
  );
}
