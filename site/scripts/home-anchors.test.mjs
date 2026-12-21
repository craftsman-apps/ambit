import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {OLD_HOME_ANCHORS, oldHomeTarget} from '../src/data/home-anchors.ts';

const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8');
const PAGES = ['/stack', '/proven', '/compare', '/faq', '/audit-trail', '/agent-control', '/access', '/security', '/'];

test('every old home anchor goes to a page of the new site, and to an id that the new page has', () => {
  const home = read('../src/components/home/HomeSections.tsx');
  const stack = read('../src/pages/stack.tsx');
  for (const [old, target] of Object.entries(OLD_HOME_ANCHORS)) {
    const [path, id] = target.split('#');
    assert.ok(PAGES.includes(path || '/'), `${old} -> ${target}`);
    if (path === '/' && id !== 'top') assert.ok(home.includes(`id="${id}"`), `the home has no #${id}`);
    if (path === '/stack' && id) assert.ok(stack.includes(`id="${id}"`), `the stack page has no #${id}`);
    assert.ok(!(path === '/' && home.includes(`id="${old}"`) && old !== id), `${old} is still an id of the home`);
  }
});

// Every id that the old home had (HomeSections.tsx before the new structure), except `top`, which the new home still has.
const OLD_IDS = ['agents', 'by-hand', 'console', 'control', 'deploy', 'faq', 'fit', 'flow-title', 'grow-h', 'install', 'marks-h', 'n-a', 'n-b', 'n-c', 'n-ta', 'n-tb', 'n-tc',
  'new', 'numbers', 'p1-a', 'p1-b', 'p1-ta', 'p1-tb', 'p2-a', 'p2-b', 'p2-ta', 'p2-tb', 'p3-a', 'p3-b', 'p3-ta', 'p3-tb', 'problems', 'proof', 'prove', 'quick-start',
  's1', 's2', 's3', 's4', 'security', 'stack', 'ts1', 'ts2', 'ts3', 'ts4', 'why-ambit'];

test('every id of the old home is mapped', () => {
  for (const id of OLD_IDS) assert.ok(id in OLD_HOME_ANCHORS, id);
  assert.equal(oldHomeTarget('#faq'), '/faq');
  assert.equal(oldHomeTarget('#start'), undefined);
  assert.equal(oldHomeTarget('#constructor'), undefined);
});

test('the home listens to a change of the hash, and the Proven overview keeps the anchors of the old report page', () => {
  assert.match(read('../src/pages/index.tsx'), /addEventListener\('hashchange'/);
  const overview = read('../src/components/proven/ProvenOverview.tsx');
  assert.match(overview, /OLD_REPORT_ANCHORS = \['marks', 'compare'\]/);
  for (const id of ['top', 'runner', 'secure', 'measured', 'reliable', 'current', 'notyet']) assert.ok(overview.includes(`'${id}'`) || overview.includes(`id="${id}"`) || overview.includes('id={g.group}'), id);
});
