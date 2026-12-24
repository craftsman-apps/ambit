import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import FeaturePage from '../components/site/FeaturePage';
import {Block, Limits, Steps, TableBox, TryIt} from '../components/site/blocks';
import {Term} from '../components/terms/Term.ts';
import data from '../data/servers-tested.json';

type TestedServer = {name: string; result: string; settingsRequired: boolean; setting: string; note: string};
const SERVERS = data as TestedServer[];

export default function ServersTested(): ReactNode {
  return (
    <FeaturePage
      title="Servers we tested: ToolHive's list in Ambit 0.10.0"
      description="45 of the 59 container servers in ToolHive's public list start and show their tools through Ambit 0.10.0. See each server and the setting some need."
      name="Servers we tested"
      h1="What works in Ambit, server by server."
      lede={<>
        45 of the 59 container servers in ToolHive's public list start and show their tools through Ambit 0.10.0.{' '}
        Works here means the server started with Ambit's default limits (read-only root disk, non-root user, no added rights), an <Term id="mcp">MCP</Term> client saw its tools, and for 6 servers a tool call (one request to a tool) was made and succeeded.{' '}
        The test ran on 2026-12-24 with the 0.10.0 code before its release (commit 16cc1db1). It used ToolHive's public list at commit <code>ff8121f098abd57fead1cf282b117fded8ee0dfc</code>.
      </>}
    >
      <Block alt mk="How we tested" title="Each server started in Ambit with the default limits."
        lede={<><Link to="/docs/compare/toolhive">ToolHive</Link> is an open-source project that runs MCP servers as containers in your cluster. Ambit uses it to run container servers, and adds approvals, checks, the audit log and the console around them.</>}>
        <Steps items={[
          <><b>Start.</b> Ambit started each <Term id="container-image">container image</Term> from ToolHive's list, pinned by digest, in a test cluster.</>,
          <><b>List tools.</b> An MCP client connected through Ambit and asked each server for its list of tools. 45 servers answered.</>,
          <><b>Call one tool.</b> For 6 servers, a harmless read-only tool call was made and succeeded.</>,
        ]} />
        <p className="tfoot">The list marks settings as required for 24 servers; the test supplied invented placeholder values for them, for example a token that is not real. Of the other 35 servers, 6 needed the temporary folder setting below and 29 were tested with no extra setting. Of all 59 servers, 14 do not start: 9 need your settings or an account, and 5 stopped for another reason. The result and note in each row say which.</p>
      </Block>

      <Block mk="The table" title="The 59 container servers, one row each."
        lede={<>
          Results are in plain words: <code>tool call works</code> means the server listed its tools and a tool call succeeded; <code>shows its tools</code> means it started and listed its tools; <code>needs your settings or account</code> means it did not start without a config file, credentials or an outside system; <code>does not start</code> means it stopped for another reason and the note says which. Setting needed shows the temporary folder for the 6 servers that needed it and Your own settings (the list marks them as required) for the 24 servers whose list entry requires settings. All other rows show None: those servers started with no extra setting, or, for a server that did not start, no setting of this test made it start.
        </>}>
        <TableBox
          wide
          label="The 59 container servers from ToolHive's public list"
          head={['Server', 'Result', 'Setting needed', 'Note']}
          rows={SERVERS.map((s) => [s.name, s.result, s.setting || (s.settingsRequired ? 'Your own settings (the list marks them as required)' : 'None'), s.note || ''])}
        />
        <p className="tfoot">Rows are sorted by server name. Tested on 2026-12-24 with ToolHive's list at commit <code>ff8121f098abd57fead1cf282b117fded8ee0dfc</code>.</p>
      </Block>

      <Block alt mk="The setting" title="One Server with a temporary folder."
        lede={<>A container image starts with a read-only root disk. <code>temporaryFolder</code> adds one folder the server can write to, with a size limit. The folder is temporary: files are gone when the server restarts, and all people who use the server share them.</>}>
        <figure className="nterm" aria-label="A Server with a temporary folder">
          <div className="bar"><span>a Server with a temporary folder</span></div>
          <pre>{`apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: playwright }
spec:
  image: mcr.microsoft.com/playwright/mcp@sha256:e2b408bd18452f9fcdbdda0d00c8377c430aaa6525cdc647e06557e4ec240fd3
  env: [{ name: HOME, value: /tmp }]
  temporaryFolder: { sizeMiB: 128 }`}</pre>
        </figure>
        <p className="tfoot">This is the exact setting tested for <code>playwright</code>: 128 MiB at the default <code>/tmp</code> path, with <code>HOME=/tmp</code> so the image writes its cache under its home folder inside the folder. <code>sizeMiB</code> is required and is 1 to 1024. <code>mountPath</code> defaults to <code>/tmp</code>; <code>azure</code> and <code>dockerhub</code> set it to <code>/home/mcp</code> and <code>/app/logs</code>, and their rows show it. An admin sets the folder when they add the server or in GitOps; a server request cannot carry it. The field names and rules are in <Link to="/docs/presets#temporary-folder-for-a-server-that-saves-files">Temporary folder for a server that saves files</Link>.</p>
      </Block>

      <Block mk="What we did not test" title="What the table does not tell you.">
        <Limits items={[
          <><b>No real accounts or keys.</b> We used no real accounts, keys or vendor data. For the 24 servers whose list entry marks settings as required, the test supplied invented placeholder values, for example a token that is not real. For most servers, no tool call was made; for 6 servers a harmless read-only tool call succeeded.</>,
          <><b>Servers at a vendor's address.</b> The 49 servers at a vendor's address were only looked at without a sign-in, so this page gives no result for them. They are not in the table.</>,
          <><b>Newer images can behave differently.</b> These results are for the image digests in the list at commit <code>ff8121f098abd57fead1cf282b117fded8ee0dfc</code>, tested on 2026-12-24. A newer image or a changed list can give another result.</>,
          <><b>Only the temporary folder setting was tried.</b> We did not supply real config files, databases, accounts or keys. A server marked needs your settings or account was not started with yours; it may start with them.</>,
        ]} />
      </Block>

      <Block alt mk="Try it" title="Run the same check in your cluster.">
        <TryIt links={[
          {to: '/docs/presets#temporary-folder-for-a-server-that-saves-files', title: 'MCP servers and apps', text: 'Add an image server, set a temporary folder and read its tools.'},
          {to: '/docs/compare/toolhive', title: 'Ambit and ToolHive', text: 'What ToolHive runs, and what Ambit adds around it.'},
          {to: '/docs/concepts', title: 'Concepts', text: 'The Server object, the default limits and the tool guard.'},
        ]} related={[{to: '/compare', label: 'Compare'}, {to: '/security', label: 'Security and status'}, {to: '/docs/compare/toolhive', label: 'Ambit and ToolHive'}]} />
      </Block>
    </FeaturePage>
  );
}
