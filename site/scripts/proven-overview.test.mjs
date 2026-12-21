import {test} from 'node:test';
import assert from 'node:assert/strict';
import {count, currency, notRunText, onNewestPatch, ownImage, partState, rollbackState, sentence, shownValue, waitingOnUpstream} from '../src/components/proven/logic.ts';

const part = (over) => ({name: 'Part', kind: 'image', pinned: 'v1.0.0', line: '1.0', sameLine: '1.0.0', newest: '1.0.0', advisories: [], status: 'current', ...over});
const adv = (over) => ({id: 'GHSA-x', severity: 'High', fixedVersion: null, days: null, waiting: '2026-12-18', url: null, ...over});
const check = (over) => ({id: 'codeql', group: 'secure', title: 'CodeQL', status: 'pass', gate: true, value: '0 open alerts', summary: 'A summary.', reason: '', detail: {}, raw: null, ...over});

test('a check that did not run shows why, for every check, and no value', () => {
  for (const id of ['bestpractices', 'codeql', 'sigstore', 'trivy', 'rollback', 'versions']) {
    const skipped = check({id, status: 'not_run', value: null, reason: 'the scanner was skipped', allowedReason: 'Allowed for this report.'});
    assert.equal(notRunText(skipped), 'Not run: the scanner was skipped. Allowed for this report.', id);
    assert.equal(shownValue(skipped, []), 'No value', id);
  }
  assert.equal(notRunText(check({status: 'pass'})), null);
  assert.equal(notRunText(check({status: 'fail', value: '3 open alerts'})), null);
  assert.equal(notRunText(check({status: 'not_run', value: null, reason: 'x.'})), 'Not run: x.');
});

test('a count that a report does not have is null, never 0', () => {
  assert.equal(count(0), 0);
  assert.equal(count(undefined), null);
  assert.equal(count('3'), null);
  assert.deepEqual(ownImage({}), {critical: null, high: null});
  assert.deepEqual(ownImage({ownImage: {critical: 0, high: 2}}), {critical: 0, high: 2});
});

test('the rollback needs the three phases, all true', () => {
  const all = {before_upgrade: true, after_upgrade: true, after_rollback: true};
  assert.equal(rollbackState(all), 'passed');
  assert.equal(rollbackState({...all, after_upgrade: false}), 'failed');
  assert.equal(rollbackState({before_upgrade: true}), 'unknown', 'a missing phase is not a pass');
  assert.equal(rollbackState({before_upgrade: true, after_upgrade: true}), 'unknown');
  assert.equal(rollbackState({...all, extra_phase: true}), 'passed', 'an extra phase that passed changes nothing');
  assert.equal(rollbackState({...all, extra_phase: false}), 'failed', 'an extra phase that failed fails');
  assert.equal(rollbackState({}), 'unknown');
  assert.equal(rollbackState(undefined), 'unknown');
});

test('version currency is read from the versions, apart from the advisories', () => {
  const newestWithAdvisory = part({name: 'Gateway API CRDs', status: 'waiting_on_upstream', pinned: 'v1.7.1', sameLine: '1.7.1', advisories: [adv()]});
  const outdatedWithAdvisory = part({name: 'Outdated', status: 'behind', pinned: 'v1.0.0', sameLine: '1.0.3', advisories: [adv()]});
  const outdated = part({name: 'Old', status: 'behind', pinned: 'v1.0.0', sameLine: '1.0.3'});
  const tagWithSuffix = part({name: 'Valkey', status: 'current', pinned: '9.1.5-alpine', sameLine: '9.1.5'});
  assert.equal(onNewestPatch(newestWithAdvisory), true, 'on the newest version, only an advisory is open');
  assert.equal(onNewestPatch(outdatedWithAdvisory), false, 'outdated with an unfixed advisory is not on the newest version');
  assert.equal(onNewestPatch(outdated), false);
  assert.equal(onNewestPatch(tagWithSuffix), true);
  assert.equal(partState(newestWithAdvisory), 'waiting');
  assert.equal(partState(outdatedWithAdvisory), 'behind');
  assert.equal(partState(outdated), 'behind');
  assert.equal(partState(part({status: 'not_checked'})), 'not_checked');
  assert.equal(waitingOnUpstream(part({advisories: [adv({fixedVersion: '1.7.2'})]})), false);
  const rows = [part(), part(), newestWithAdvisory, outdatedWithAdvisory, outdated, part({status: 'not_checked'})];
  assert.deepEqual(currency(rows), {checked: 5, onNewest: 3, outdated: ['Outdated', 'Old'], unfixedAdvisory: ['Gateway API CRDs', 'Outdated']});
  assert.deepEqual(currency(null), {checked: 0, onNewest: 0, outdated: [], unfixedAdvisory: []});
});

test('the versions card shows the corrected count, and every other card the value of the report', () => {
  const rows = [part(), part({name: 'Gateway API CRDs', status: 'waiting_on_upstream', pinned: 'v1.7.1', sameLine: '1.7.1', advisories: [adv()]})];
  const versions = check({id: 'versions', status: 'warn', value: '1 of 2 checked parts on the newest patch of their line'});
  assert.equal(shownValue(versions, rows), '2 of 2 checked parts on the newest patch of their line');
  assert.equal(shownValue(check({value: '0 open alerts'}), rows), '0 open alerts');
});

test('sentence adds a full stop only when there is none', () => {
  assert.equal(sentence('no project'), 'no project.');
  assert.equal(sentence('done.'), 'done.');
});
