import type {ReactNode} from 'react';
import Layout from '@theme/Layout';
import {TermPage} from '../terms/Term.ts';
import '../../css/site.css';

// The frame of the pages of the site structure: the Docusaurus layout, the term notes of the page (the first use of a
// term on the page is a note) and the style scope .sx. A page adds its own class with `page`.
export default function Page({title, description, page, children}: {title: string; description: string; page: string; children: ReactNode}): ReactNode {
  return (
    <Layout title={title} description={description}>
      <TermPage>
        <main className={`sx pg-${page}`}>{children}</main>
      </TermPage>
    </Layout>
  );
}
