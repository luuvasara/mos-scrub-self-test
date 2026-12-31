// MOS reads this file as the plugin's manifest, and reads it as text: name, displayName,
// version and the other fields are matched as `key: 'literal'`, so nothing here is computed.
// The name and title are those of ../name.sh; page/test/manifest.test.js compares them.
export default {
  name: 'scrub-self-test',
  displayName: 'Scrub and Self-Test',
  description: 'Scheduled ZFS scrubs and disk self-tests, and what they found',
  version: '2026.1231.1',
  icon: 'mdi-shield-search',
  author: 'luuvasara',
  homepage: 'https://github.com/luuvasara/mos-scrub-self-test',
};
