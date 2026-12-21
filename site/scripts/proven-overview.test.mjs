import {test} from 'node:test';
import assert from 'node:assert/strict';
import {bestPracticesText, count, currency, ownImage, rollbackState, sentence, waitingOnUpstream} from '../src/components/proven/logic.ts';

const part = (over) => ({name: 'Part', kind: 'image', pinned: 'v1', line: '1', sameLine: '1', newest: '1', advisories: [], status: 'current', ...over});
const adv = (over) => ({id: 'GHSA-x', severity: 'High', fixedVersion: null, days: null, waiting: '2026-12-18', url: null, ...over});
const check = (over) => ({id: 'bestpractices', group: 'secure', title: 'Best Practices', status: 'pass', gate: false, value: 'Passing', summary: 'A summary.', reason: '', detail: {}, raw: null, ...over});

test('the Best Practices check is shown by its real status', () => {
  assert.equal(bestPracticesText(check({status: 'pass', value: 'Passing'})), 'Passing');
  assert.equal(bestPracticesText(check({status: 'fail', value: 'Failed: 2 of 10'})), 'Failed: 2 of 10');
  assert.equal(bestPracticesText(check({status: 'not_run', value: null, reason: 'no project', allowedReason: 'Not submitted yet.'})), 'Not run: no project. Not submitted yet.');
  assert.equal(bestPracticesText(check({status: 'pass', value: null, summary: 'It ran.'})), 'It ran.');
});

test('a count that a report does not have is null, never 0', () => {
  assert.equal(count(0), 0);
  assert.equal(count(undefined), null);
  assert.equal(count('3'), null);
  assert.deepEqual(ownImage({}), {critical: null, high: null});
  assert.deepEqual(ownImage({ownImage: {critical: 0, high: 2}}), {critical: 0, high: 2});
});

test('the rollback needs every phase, and no phases is not a pass', () => {
  assert.equal(rollbackState({before_upgrade: true, after_upgrade: true, after_rollback: true}), 'passed');
  assert.equal(rollbackState({before_upgrade: true, after_upgrade: false, after_rollback: true}), 'failed');
  assert.equal(rollbackState({}), 'unknown');
  assert.equal(rollbackState(undefined), 'unknown');
});

test('a part with an open advisory and no fix waits on upstream; version currency is counted apart from advisories', () => {
  const waiting = part({name: 'Gateway API CRDs', status: 'behind', advisories: [adv()]});
  assert.equal(waitingOnUpstream(waiting), true);
  assert.equal(waitingOnUpstream(part({status: 'behind', advisories: [adv({fixedVersion: '1.7.2'})]})), false);
  assert.equal(waitingOnUpstream(part({status: 'behind'})), false);
  const behind = part({name: 'Old', status: 'behind'});
  const rows = [part(), part(), waiting, behind, part({status: 'not_checked'})];
  assert.deepEqual(currency(rows), {checked: 4, current: 2, waiting: ['Gateway API CRDs'], behind: ['Old']});
  assert.deepEqual(currency(null), {checked: 0, current: 0, waiting: [], behind: []});
});

test('sentence adds a full stop only when there is none', () => {
  assert.equal(sentence('no project'), 'no project.');
  assert.equal(sentence('done.'), 'done.');
});
