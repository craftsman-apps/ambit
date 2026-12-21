import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';

// The blocks that the feature pages and the other subject pages share. The CSS is in src/css/site-feature.css (.pg-feature).

// The release line of the newest release, for example "0.9.x", taken from CHANGELOG.md like the version of the home page.
export function useReleaseLine(): string {
  const {version} = useDocusaurusContext().siteConfig.customFields as {version: string};
  const [major, minor] = version.split('.');
  return `${major}.${minor}.x`;
}

// One block of a page: a small label, a headline, an optional paragraph, then the content. Blocks alternate plain and tinted.
export function Block({id, alt, mk, title, lede, children}: {id?: string; alt?: boolean; mk: string; title: string; lede?: ReactNode; children?: ReactNode}): ReactNode {
  return (
    <section className={`s${alt ? ' alt' : ''}`} id={id}><div className="wrap">
      <p className="mk">{mk}</p>
      <h2>{title}</h2>
      {lede ? <p className="lede">{lede}</p> : null}
      {children}
    </div></section>
  );
}

// "The problem": a question that a named role asks, today against with Ambit.
export function Problems({items}: {items: {who: string; q: string; today: ReactNode; ambit: ReactNode}[]}): ReactNode {
  return (
    <div className="qs">
      {items.map((p) => (
        <article className="card q" key={p.q}>
          <p className="who">{p.who}</p>
          <h3>{p.q}</h3>
          <p className="st bad"><em>today</em>{p.today}</p>
          <p className="st good"><em>with Ambit</em>{p.ambit}</p>
        </article>
      ))}
    </div>
  );
}

export function Steps({items}: {items: ReactNode[]}): ReactNode {
  return <ol className="steps">{items.map((s, i) => <li key={i}><span className="n">{i + 1}</span><span>{s}</span></li>)}</ol>;
}

// "What it does not do": the limits, in plain words.
export function Limits({items}: {items: ReactNode[]}): ReactNode {
  return <ul className="lim">{items.map((s, i) => <li key={i}>{s}</li>)}</ul>;
}

// "Try it": three links to the docs, then the related pages.
export function TryIt({links, related}: {links: {to: string; title: string; text: ReactNode}[]; related: {to: string; label: string}[]}): ReactNode {
  return (
    <>
      <div className="try">
        {links.map((l) => <Link key={l.to} to={l.to}><b>{l.title}</b><span>{l.text}</span></Link>)}
      </div>
      <p className="rel">Related pages: {related.map((r, i) => <span key={r.to}>{i ? ' · ' : ''}<Link to={r.to}>{r.label}</Link></span>)}</p>
    </>
  );
}

// A table in a focusable, labelled box that scrolls sideways on a narrow screen.
export function TableBox({label, head, rows, wide}: {label: string; head: ReactNode[]; rows: ReactNode[][]; wide?: boolean}): ReactNode {
  return (
    <div className="tbox" tabIndex={0} role="region" aria-label={label}>
      <table style={wide ? {minWidth: 900} : undefined}>
        <thead><tr>{head.map((h, i) => <th key={i} scope="col">{h}</th>)}</tr></thead>
        <tbody>{rows.map((r, i) => <tr key={i}>{r.map((c, j) => (j === 0 ? <th key={j} scope="row">{c}</th> : <td key={j}>{c}</td>))}</tr>)}</tbody>
      </table>
    </div>
  );
}

// A console picture: the whole window, taken in the dark and the light mode. The pictures of the home folder are
// docs/assets/home/<name>-dark.png and -light.png (served as /home/...); those of the console folder are <name>.png (light) and
// <name>-dark.png (served as /console/...); some console pictures have <name>-light.png and <name>-dark.png ('console-pair'). The CSS shows the one of the page's mode.
export function Shot({name, w, h, alt, url, tag = 'Sample data', cap, dir = 'home'}: {name: string; w: number; h: number; alt: string; url: string; tag?: string; cap: ReactNode; dir?: 'home' | 'console' | 'console-pair'}): ReactNode {
  const light = dir === 'console' ? `/console/${name}.png` : `/${dir === 'home' ? 'home' : 'console'}/${name}-light.png`;
  return (
    <figure className="shot">
      <div className="wb"><span>{url}</span><span>{tag}</span></div>
      <img className="dk" src={`/${dir === 'home' ? 'home' : 'console'}/${name}-dark.png`} width={w} height={h} alt={alt} loading="lazy" />
      <img className="lt" src={light} width={w} height={h} alt={alt} loading="lazy" />
      <figcaption>{cap}</figcaption>
    </figure>
  );
}

export type ProvenFacts = {
  version: string; date: string; result: string; passed: number; warned: number; failed: number; notRun: number;
  modelMs: {min: number; max: number} | null; mcpMs: {min: number; max: number} | null; rps: number | null; vcpu: number | null; runner: string | null;
};

// The numbers of the newest Ambit Proven report (docusaurus.config.ts reads them from src/data/proven).
export function useProven(): ProvenFacts {
  const {proven} = useDocusaurusContext().siteConfig.customFields as {proven: ProvenFacts | null};
  if (!proven) throw new Error('The site has no Ambit Proven report in src/data/proven');
  return proven;
}

export const range = (r: {min: number; max: number}): string => `${r.min.toFixed(1)} to ${r.max.toFixed(1)} ms`;
