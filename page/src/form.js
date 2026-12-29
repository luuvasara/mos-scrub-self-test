// The form's handling of what it reads and sends, apart from the view, so it can be tested.

// What the program assumes for a setting that was never saved.
export const DEFAULTS = { scrub: 0, short: 0, long: 0, start: '02:00', leave_asleep: true };

export const load = async (get) => ({ ...DEFAULTS, ...(await get()) });

// Returns what was sent, to be marked as saved: the form may change while the request runs.
export async function send(form, put) {
  const sent = JSON.stringify(form);
  await put(JSON.parse(sent));
  return sent;
}

// Saved and in effect: when setting the schedule fails, the form stays unsaved,
// so it can be saved again.
export async function save(form, put, apply) {
  const sent = await send(form, put);
  await apply();
  return sent;
}
