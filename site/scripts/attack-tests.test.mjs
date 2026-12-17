import {test} from 'node:test';
import assert from 'node:assert/strict';
import {checkAttackTestsPage} from './attack-tests-cases.mjs';

test('every case ID and list item in the mapping page exists in the registry and in a test file', () => {
  const {problems, caseCount, itemCount} = checkAttackTestsPage();
  assert.deepEqual(problems, []);
  assert.equal(caseCount, 53);
  assert.equal(itemCount, 77);
});
