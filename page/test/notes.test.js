import assert from 'node:assert/strict';
import { test } from 'node:test';
import { shortNote } from '../src/notes.js';

test('the short test note follows the sleeping switch', () => {
  assert.match(shortNote({ leave_asleep: true }), /not woken/);
  assert.match(shortNote({ leave_asleep: false }), /is woken when its test is due/);
});
