import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import {parts} from '../data/faq';

// An answer of the FAQ as elements: text, links ([text](address)) and code (`code`). The same marks give the plain text of the structured data.
export default function Answer({text}: {text: string}): ReactNode {
  return (
    <>
      {parts(text).map((p, i) =>
        p.code ? <code key={i}>{p.text}</code>
        : p.href?.startsWith('/') ? <Link key={i} to={p.href}>{p.text}</Link>
        : p.href ? <a key={i} href={p.href}>{p.text}</a>
        : p.text)}
    </>
  );
}
