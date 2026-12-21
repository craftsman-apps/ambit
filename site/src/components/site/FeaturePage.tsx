import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import Page from './Page';
import '../../css/site-feature.css';

export type FeaturePageProps = {
  title: string;                 // the <title> (the site adds " | Ambit")
  description: string;           // the meta description, 50 to 160 characters
  name: string;                  // the name in the breadcrumb and above the headline
  group?: string;                // "Features" for a feature page; none for The stack, Compare, Security
  tags?: ReactNode;
  h1: string;
  lede: ReactNode;
  points?: ReactNode[];          // the main points of the header
  ctas?: ReactNode;
  figure?: ReactNode;            // one picture beside the header text
  children: ReactNode;           // the blocks below the header
};

// The frame of a page that explains one subject: breadcrumb, the header (headline, one paragraph, the main points, one
// picture), then the blocks of the page. Every feature page uses the same blocks in the same order: the problem, how it
// works, the main task step by step, the details a buyer compares, what it does not do, and how to try it.
export default function FeaturePage({title, description, name, group, tags, h1, lede, points, ctas, figure, children}: FeaturePageProps): ReactNode {
  return (
    <Page title={title} description={description} page="feature">
      <header className="top"><div className="wrap">
        <p className="crumb"><Link to="/">Ambit</Link> / {group ? `${group} / ` : ''}{name}</p>
        <div className={figure ? 'g' : 'g one'}>
          <div>
            <div className="tags"><span className="mk">{name}</span>{tags}</div>
            <h1>{h1}</h1>
            <p className="lede">{lede}</p>
            {points ? <ul className="four">{points.map((p, i) => <li key={i}><i></i><span>{p}</span></li>)}</ul> : null}
            {ctas ? <div className="ctas">{ctas}</div> : null}
          </div>
          {figure}
        </div>
      </div></header>
      {children}
    </Page>
  );
}
