import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {OLD_HOME_ANCHORS} from '../src/data/home-anchors.ts';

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

test('the old anchors that the old home used are all mapped', () => {
  for (const id of ['stack', 'why-ambit', 'by-hand', 'proof', 'problems', 'fit', 'quick-start', 'install', 'faq', 'new', 'agents', 'control', 'prove', 'console', 'deploy', 'numbers', 'security']) {
    assert.ok(id in OLD_HOME_ANCHORS, id);
  }
});
