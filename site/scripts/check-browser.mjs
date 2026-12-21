// After `npm run build`: checks that need a browser, run in headless Chrome at 1440 x 900 on the built site (no dependency: Chrome is driven over
// the DevTools protocol with Node's WebSocket). Usage: node scripts/check-browser.mjs [build]
//  1. The home has at most 100 visible words on the first screen and at most 650 in all (owner decision 2026-12-22).
//  2. A closed term note is never visible, and an opened one is.
//  3. The links to the old home sections and to the old anchors of /proven go where the sections are now, also when only the hash changes.
// Chrome is found in CHROME_BIN or in the usual places. Without Chrome the check is skipped on a computer, and fails when CI is set.
import {spawn} from 'node:child_process';
import {existsSync, mkdtempSync, readFileSync, rmSync, statSync} from 'node:fs';
import {createServer} from 'node:http';
import {tmpdir} from 'node:os';
import {extname, join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {readReports} from './proven-lib.mjs';

const FIRST_SCREEN_MAX = 100;
const TOTAL_MAX = 650;
const TYPES = {'.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.json': 'application/json', '.svg': 'image/svg+xml', '.png': 'image/png', '.woff2': 'font/woff2', '.woff': 'font/woff', '.txt': 'text/plain', '.xml': 'application/xml'};

function findChrome() {
  const candidates = [process.env.CHROME_BIN, '/usr/bin/google-chrome', '/usr/bin/google-chrome-stable', '/usr/bin/chromium', '/usr/bin/chromium-browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'];
  return candidates.find((c) => c && existsSync(c));
}

// A static server for the build folder, with the clean addresses of the site (/agent-control is agent-control.html).
function serve(dir) {
  const server = createServer((req, res) => {
    const path = decodeURIComponent(new URL(req.url, 'http://x').pathname);
    const file = [join(dir, path), join(dir, `${path}.html`), join(dir, path, 'index.html')].find((f) => existsSync(f) && statSync(f).isFile());
    if (!file) { res.writeHead(404); res.end('not found'); return; }
    res.writeHead(200, {'content-type': TYPES[extname(file)] ?? 'application/octet-stream'});
    res.end(readFileSync(file));
  });
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server)));
}

async function launch(chrome) {
  const profile = mkdtempSync(join(tmpdir(), 'check-browser-'));
  const proc = spawn(chrome, ['--headless=new', '--no-sandbox', '--disable-gpu', '--hide-scrollbars', '--remote-debugging-port=0', `--user-data-dir=${profile}`, '--window-size=1440,900', 'about:blank'], {stdio: ['ignore', 'ignore', 'pipe']});
  const port = await new Promise((resolve, reject) => {
    let log = '';
    proc.stderr.on('data', (d) => { log += d; const m = /DevTools listening on ws:\/\/127\.0\.0\.1:(\d+)\//.exec(log); if (m) resolve(Number(m[1])); });
    proc.once('exit', () => reject(new Error(`Chrome did not start: ${log.slice(-300)}`)));
  });
  const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
  const ws = new WebSocket(targets.find((t) => t.type === 'page').webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  let id = 0;
  const pending = new Map();
  ws.onmessage = (m) => { const msg = JSON.parse(m.data); if (msg.id && pending.has(msg.id)) { pending.get(msg.id)(msg); pending.delete(msg.id); } };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const n = ++id;
    pending.set(n, (msg) => (msg.error ? reject(new Error(`${method}: ${msg.error.message}`)) : resolve(msg.result)));
    ws.send(JSON.stringify({id: n, method, params}));
  });
  const evaluate = async (expression) => {
    const r = await send('Runtime.evaluate', {expression, awaitPromise: true, returnByValue: true});
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.text + ' ' + (r.exceptionDetails.exception?.description ?? ''));
    return r.result.value;
  };
  await send('Emulation.setDeviceMetricsOverride', {width: 1440, height: 900, deviceScaleFactor: 1, mobile: false});
  const close = async () => {
    ws.close();
    const exited = new Promise((resolve) => proc.once('exit', resolve));
    proc.kill();
    await exited;
    try { rmSync(profile, {recursive: true, force: true, maxRetries: 5, retryDelay: 200}); } catch { /* a temporary folder that Chrome still holds is left to the system */ }
  };
  return {send, evaluate, close};
}

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
async function until(evaluate, expression, ms = 8000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { if (await evaluate(expression).catch(() => false)) return true; await wait(100); }
  return false;
}

// The words of the visible text of <main>, and of the part that is inside the first 900 pixels.
const COUNT = `(() => {
  window.scrollTo(0, 0);
  const walker = document.createTreeWalker(document.querySelector('main.sx'), NodeFilter.SHOW_TEXT);
  let total = 0, first = 0, node;
  while ((node = walker.nextNode())) {
    const el = node.parentElement, cs = getComputedStyle(el);
    if (cs.display === 'none' || cs.visibility === 'hidden' || el.closest('.tn') || el.closest('.sr')) continue;
    const range = document.createRange(); range.selectNodeContents(node);
    const rect = range.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) continue;
    const words = node.textContent.split(/\\s+/).filter((w) => /[\\p{L}\\p{N}]/u.test(w)).length;
    total += words;
    if (rect.top < 900) first += words;
  }
  return {total, first};
})()`;

export async function run(buildDir) {
  const chrome = findChrome();
  if (!chrome) {
    if (process.env.CI) throw new Error('no Chrome found (set CHROME_BIN)');
    console.log('skipped: no Chrome found (set CHROME_BIN)');
    return [];
  }
  const server = await serve(buildDir);
  const base = `http://127.0.0.1:${server.address().port}`;
  const browser = await launch(chrome);
  const problems = [];
  const open = async (path) => { await browser.send('Page.navigate', {url: `${base}${path}`}); await until(browser.evaluate, `document.readyState === 'complete' && !!document.querySelector('main.sx, main')`); await wait(800); await browser.evaluate('document.fonts.ready.then(() => true)'); };
  try {
    await open('/');
    const {total, first} = await browser.evaluate(COUNT);
    console.log(`home: ${first} words on the first screen, ${total} in all`);
    if (first > FIRST_SCREEN_MAX) problems.push(`the home has ${first} words on the first screen at 1440 x 900 (limit ${FIRST_SCREEN_MAX})`);
    if (total > TOTAL_MAX) problems.push(`the home has ${total} visible words (limit ${TOTAL_MAX})`);

    const closed = await browser.evaluate(`[...document.querySelectorAll('.tn')].filter((n) => getComputedStyle(n).display !== 'none').length`);
    if (closed !== 0) problems.push(`${closed} closed term notes are visible`);
    const opened = await browser.evaluate(`(async () => { const b = document.querySelector('button.term'); b.click(); await new Promise((r) => setTimeout(r, 200)); const n = document.getElementById(b.getAttribute('popovertarget')); const shown = n.matches(':popover-open') && getComputedStyle(n).display !== 'none'; b.click(); return shown; })()`);
    if (!opened) problems.push('an opened term note is not visible');

    const [newest] = existsSync(join(buildDir, '..', 'src', 'data', 'proven')) ? readReports(join(buildDir, '..', 'src', 'data', 'proven')) : [];
    const goes = async (from, wantPath, wantHash) => {
      await open(from);
      const ok = await until(browser.evaluate, `location.pathname === ${JSON.stringify(wantPath)}${wantHash ? ` && location.hash === ${JSON.stringify(wantHash)}` : ''}`, 6000);
      if (!ok) problems.push(`${from} does not go to ${wantPath}${wantHash ?? ''} (it is at ${await browser.evaluate('location.pathname + location.hash')})`);
    };
    await goes('/#stack', '/stack');
    await goes('/#faq', '/faq');
    await goes('/#n-b', '/audit-trail');
    await goes('/#grow-h', '/proven', '#releases');
    await open('/');
    await browser.evaluate(`location.hash = '#fit'`);
    if (!(await until(browser.evaluate, `location.pathname === '/compare'`, 6000))) problems.push('a change of the hash to #fit does not go to /compare');
    if (newest) {
      await goes('/proven#marks', `/proven/v${newest.version}`, '#marks');
      await goes('/proven#compare', `/proven/v${newest.version}`, '#compare');
      for (const id of ['top', 'runner', 'secure', 'measured', 'reliable', 'current', 'notyet', 'releases', 'upstream']) {
        await open(`/proven#${id}`);
        if (!(await browser.evaluate(`!!document.getElementById(${JSON.stringify(id)}) && location.pathname === '/proven'`))) problems.push(`/proven#${id} has no target on the overview`);
      }
    }
  } finally {
    await browser.close();
    server.close();
  }
  return problems;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const buildDir = fileURLToPath(new URL(`../${process.argv[2] ?? 'build'}/`, import.meta.url)).replace(/\/$/, '');
  const problems = await run(buildDir);
  if (problems.length) {
    console.error(problems.join('\n'));
    process.exit(1);
  }
  console.log('browser checks passed');
}
