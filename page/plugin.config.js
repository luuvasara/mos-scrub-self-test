// MOS reads this file as the plugin's manifest, and reads it as text: name, displayName,
// version and the other fields are matched as `key: 'literal'`, so nothing here is computed.
// The name and title are those of ../name.sh; page/test/manifest.test.js compares them.
export default {
  name: 'scrub-self-test',
  displayName: 'Scrub and Self-Test',
  description: 'Scheduled ZFS scrubs and disk self-tests, and what they found',
  version: '2026.1231.2',
  // Empty: the Plugins page then draws the package's icon.png, the picture the hub shows.
  icon: '',
  author: 'luuvasara',
  homepage: 'https://github.com/luuvasara/mos-scrub-self-test',
};
