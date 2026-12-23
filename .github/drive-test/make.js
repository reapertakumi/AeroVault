// node make.js <out.cmd> <letter> <username> <password> <url>...
// Writes the set-up file the WebDAV page would offer.
const { script } = require('../../internal/web/static/drive.js');
const [out, letter, username, password, ...urls] = process.argv.slice(2);
require('fs').writeFileSync(out, script({
  letter, username, password,
  urls: urls.map((url) => ({ url, selfSigned: url.startsWith('https:') })),
}));
