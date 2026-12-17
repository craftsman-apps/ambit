import {test} from 'node:test';
import assert from 'node:assert/strict';
import {checkAttackTestsPage, declaresCheck} from './attack-tests-cases.mjs';

test('every case ID and list item in the mapping page exists in the registry and in a test file', () => {
  const {problems, caseCount, itemCount} = checkAttackTestsPage();
  assert.deepEqual(problems, []);
  assert.equal(caseCount, 54);
  assert.equal(itemCount, 77);
});

test('a declared check must match the actual at_case / pass line in the file', () => {
  const shell = 'at_case AT-A\npass "1 one"\nat_case_where 1b AT-B\npass "2 two"\n';
  assert.equal(declaresCheck(shell, 'test/step.sh', 'AT-A', '1'), true);
  assert.equal(declaresCheck(shell, 'test/step.sh', 'AT-A', '2'), false);
  assert.equal(declaresCheck(shell, 'test/step.sh', 'AT-B', '1b'), true);
  assert.equal(declaresCheck(shell, 'test/step.sh', 'AT-B', '1'), false);
  const py = 'record(["AT-C"], "19", ok)\n';
  assert.equal(declaresCheck(py, 'test/oauthtest/limits.py', 'AT-C', '19'), true);
  assert.equal(declaresCheck(py, 'test/oauthtest/limits.py', 'AT-C', '20'), false);
});
