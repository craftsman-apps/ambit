import type {ReactNode} from 'react';
import {useEffect, useRef} from 'react';
import Layout from '@theme/Layout';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import '../css/home.css';
import Sprite from '../components/home/Sprite';
import HomeSections from '../components/home/HomeSections';
import {attach} from '../components/home/behavior';

export default function Home(): ReactNode {
  const {version, released} = useDocusaurusContext().siteConfig.customFields as {version: string; released: string};
  const root = useRef<HTMLElement>(null);
  useEffect(() => (root.current ? attach(root.current) : undefined), []);
  return (
    <Layout
      title="The enterprise control proxy for AI agents"
      description="The enterprise control proxy for AI agents. Give each agent an owner, allowed tools, an audit trail, and a kill switch.">
      <main className="ah" ref={root}>
        <Sprite />
        <HomeSections version={version} released={released} />
      </main>
    </Layout>
  );
}
