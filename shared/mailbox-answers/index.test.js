import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { ACTION_ANSWERS, actionAnswerCode } from './index.js';

const { answers } = JSON.parse(readFileSync(new URL('./vectors.json', import.meta.url), 'utf8'));

test('the sentences are the ones the consumer writes, and no two are alike', () => {
  assert.deepEqual({ ...ACTION_ANSWERS }, answers);
  assert.equal(new Set(Object.values(answers)).size, Object.keys(answers).length);
});

test('an answer to this action is read by its whole text', () => {
  for (const [code, text] of Object.entries(answers)) {
    assert.equal(actionAnswerCode({ kind: 'answer', reply_to: 'm-1', text }, 'm-1'), code);
  }
});

test('anything else is no code', () => {
  const text = answers.cancelled;
  assert.equal(actionAnswerCode({ kind: 'answer', reply_to: 'm-2', text }, 'm-1'), null);
  assert.equal(actionAnswerCode({ kind: 'message', reply_to: 'm-1', text }, 'm-1'), null);
  assert.equal(actionAnswerCode({ kind: 'answer', reply_to: 'm-1', text: `${text} ` }, 'm-1'), null);
  assert.equal(actionAnswerCode(undefined, 'm-1'), null);
});
