// Check the public attack-test mapping page (docs/attack-tests.md) against the registry (test/attack/cases.json and
// lists.json): every case ID on the page exists in cases.json and in a test file, and every case, list item and reason
// is on the page. Used by attack-tests.test.mjs.
import {existsSync, readFileSync} from 'node:fs';

const read = (url) => readFileSync(new URL(url, import.meta.url), 'utf8');
const json = (url) => JSON.parse(read(url));

const checkOf = (message) => {
  const c = message.match(/^[^ :]*/)[0].replace(/[^A-Za-z0-9._/-]/g, '_');
  return c || 'unknown';
};

const shellTokens = (line) => {
  const out = [];
  for (const m of line.matchAll(/"([^"]*)"|'([^']*)'|(\S+)/g)) out.push(m[1] ?? m[2] ?? m[3]);
  return out;
};

// Does a shell test file declare caseId at check? at_case_where names the check itself; at_case uses the first word of
// the message of the next pass/fail line. Matches the validation in hack/attack-report.py.
export function declaresCheck(text, path, caseId, check) {
  if (path.endsWith('.py')) {
    for (const m of text.matchAll(/record\(\s*\[([^\]]*)\]\s*,\s*["']([^"']+)["']/g)) {
      const ids = [...m[1].matchAll(/["'](AT-[A-Za-z0-9-]+)["']/g)].map((x) => x[1]);
      if (ids.includes(caseId) && m[2] === check) return true;
    }
    return false;
  }
  const lines = text.split('\n');
  for (let i = 0; i < lines.length; i++) {
    const m = lines[i].match(/^[ \t]*(at_case_where|at_case)\b(.*)$/);
    if (!m) continue;
    const args = shellTokens(m[2].replace(/#.*$/, ''));
    let explicit = null;
    let ids = args;
    if (m[1] === 'at_case_where') {
      explicit = args[0];
      ids = args.slice(1);
    }
    if (!ids.includes(caseId)) continue;
    if (explicit !== null) {
      if (explicit === check) return true;
      continue;
    }
    for (let j = i + 1; j < lines.length; j++) {
      const pm = lines[j].match(/^[ \t]*(pass|fail)\b[ \t]+(?:"([^"]*)"|'([^']*)'|(\S+))/);
      if (!pm) continue;
      if (checkOf(pm[2] ?? pm[3] ?? pm[4]) === check) return true;
      break;
    }
  }
  return false;
}

export function checkAttackTestsPage() {
  const page = read('../../docs/attack-tests.md');
  const cases = json('../../test/attack/cases.json').cases;
  const lists = json('../../test/attack/lists.json').lists;
  const advisories = json('../../test/attack/advisories.json').advisories;
  const problems = [];

  const caseIds = new Set(cases.map((c) => c.id));
  for (const cid of caseIds) {
    if (!page.includes(`\`${cid}\``)) problems.push(`case ${cid} is not on the page`);
  }
  // Every AT-... ID that appears as a case ID on the page must be in cases.json.
  for (const m of page.matchAll(/\bAT-[A-Za-z0-9-]+/g)) {
    if (!caseIds.has(m[0])) problems.push(`case ID ${m[0]} on the page is not in cases.json`);
  }
  // Every case's where entry is a real test file or a real Go test; the full tag check is in hack/attack-report.py
  // (run by the release join) and in hack/attack-report_test.py.
  for (const c of cases) {
    for (const w of c.where) {
      const i = w.indexOf('#');
      const j = w.indexOf(':');
      if (i >= 0) {
        const file = w.slice(0, i);
        const check = w.slice(i + 1);
        const path = new URL(`../../${file}`, import.meta.url);
        if (!existsSync(path)) {
          problems.push(`case ${c.id} names a missing test file ${file}`);
        } else if (declaresCheck(readFileSync(path, 'utf8'), file, c.id, check)) {
          // declared at this check
        } else if (c.package === 'AP7' || /^[ \t]*at_case/m.test(readFileSync(path, 'utf8'))) {
          problems.push(`case ${c.id} has no at_case or record for it at ${file}#${check}`);
        }
      } else if (j >= 0) {
        const file = w.slice(0, j);
        const test = w.slice(j + 1);
        const path = new URL(`../../${file}`, import.meta.url);
        if (!existsSync(path)) {
          problems.push(`case ${c.id} names a missing Go test file ${file}`);
        } else if (!new RegExp(`^func ${test}\\(`, 'm').test(readFileSync(path, 'utf8'))) {
          problems.push(`case ${c.id} names Go test ${test} which is not in ${file}`);
        }
      } else {
        problems.push(`case ${c.id} has a malformed where entry ${w}`);
      }
    }
    for (const adv of c.advisories) {
      if (!page.includes(`\`${adv}\``)) problems.push(`advisory ${adv} for ${c.id} is not on the page`);
      if (!advisories.includes(adv)) problems.push(`advisory ${adv} for ${c.id} is not in advisories.json`);
    }
  }
  // All 77 list items, their titles/ids, and every out-of-scope reason are on the page.
  const mdCell = (s) => s.replace(/\\/g, '\\\\').replace(/\|/g, '\\|');
  for (const [name, l] of Object.entries(lists)) {
    for (const it of l.items) {
      if (!page.includes(`\`${it.id}\``)) problems.push(`item ${name}/${it.id} is not on the page`);
      const title = mdCell(it.title);
      if (!page.includes(title)) problems.push(`title of ${name}/${it.id} is not on the page`);
      if (it.reason) {
        const reason = mdCell(it.reason);
        if (!page.includes(reason)) problems.push(`reason of ${name}/${it.id} is not on the page`);
      }
    }
  }
  // The published lists and their versions are named, and the known accepted limits are listed.
  for (const l of Object.values(lists)) {
    if (!page.includes(l.name)) problems.push(`list ${l.name} is not on the page`);
    if (l.commit && !page.includes(l.commit)) problems.push(`commit of ${l.name} is not on the page`);
  }
  for (const gap of ['#333', '#82', '#385', '#401', '#943', 'FX14']) {
    if (!page.includes(`\`${gap}\``)) problems.push(`known limit ${gap} is not on the page`);
  }
  return {problems, caseCount: cases.length, itemCount: Object.values(lists).reduce((n, l) => n + l.items.length, 0)};
}
