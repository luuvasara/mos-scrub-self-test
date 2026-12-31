// The calls the page makes. All of them are MOS's own API with the signed-in admin's token.
async function call(path, body) {
  const res = await fetch(`/api/v1/mos/plugins${path}`, {
    method: body === undefined ? 'GET' : 'POST',
    headers: { Authorization: `Bearer ${localStorage.getItem('authToken')}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data;
  try {
    data = await res.json();
  } catch {
    throw new Error(`MOS answered ${res.status} ${res.statusText} with a page instead of data. Reload this page; if that does not help, sign in again.`);
  }
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

// The plugin's name, set at build time from page/plugin.config.js.
const name = __NAME__;

// Runs a command of the plugin's program and returns its JSON answer.
export async function program(...args) {
  const answer = await call('/query', { command: `mos-${name}`, args, timeout: 60, parse_json: true });
  if (answer.timed_out) {
    throw new Error('No answer within 60 seconds, the longest MOS waits. Try again in a minute.');
  }
  const out = answer.output;
  if (out && typeof out === 'object') {
    if (out.error) throw new Error(out.error);
    return out;
  }
  throw new Error(String(out || 'The program gave no answer.').slice(0, 500));
}

// A plugin whose settings were never saved has no file: the page then shows the defaults.
export const getSettings = () => call(`/settings/${name}`).catch((e) => {
  if (/^Settings not found/.test(e.message)) return {};
  throw e;
});
export const saveSettings = (settings) => call(`/settings/${name}`, settings);
