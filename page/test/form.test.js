import assert from 'node:assert/strict';
import { test } from 'node:test';
import { load, send, save } from '../src/form.js';

test('a change made while the save runs stays unsaved', async () => {
  const form = { scrub: 1 };
  let sent;
  const saved = await send(form, async (s) => { form.scrub = 2; sent = s; });
  assert.equal(sent.scrub, 1);
  assert.equal(saved, '{"scrub":1}');
  assert.notEqual(saved, JSON.stringify(form));
});

test('settings never saved show what the program assumes', async () => {
  const form = await load(async () => ({ scrub: 1 }));
  assert.equal(form.leave_asleep, true);
  assert.equal(form.start, '02:00');
  assert.equal(form.scrub, 1);
});

test('a page instead of data is an error, not an answer', async () => {
  globalThis.__NAME__ = 'x';
  globalThis.localStorage = { getItem: () => 'x' };
  globalThis.fetch = async () => new Response('<html>502</html>', { status: 502, statusText: 'Bad Gateway' });
  const { program } = await import('../src/api.js');
  await assert.rejects(program('status'), /502 Bad Gateway/);
});

test('a schedule that could not be set leaves the form unsaved', async () => {
  const failing = async () => { throw new Error('mos-cron_update failed'); };
  await assert.rejects(save({ scrub: 1 }, async () => {}, failing), /mos-cron_update/);
  assert.equal(await save({ scrub: 1 }, async () => {}, async () => {}), '{"scrub":1}');
});
