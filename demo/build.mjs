// Puts the live demo together from the real web app and the files in demo/:
//
//   node demo/build.mjs <output folder> [address, like https://name.github.io/AeroVault]
//
// The demo is only static files; sw.js stands in for the server.
import { cpSync, mkdirSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { join, dirname, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url)), app = join(here, '../internal/web/static');
const [out, site = 'https://reapertakumi.github.io/AeroVault'] = process.argv.slice(2);
if (!out) { console.error('usage: node demo/build.mjs <output folder> [address]'); process.exit(1); }
const base = new URL(site).pathname.replace(/\/$/, '');

rmSync(out, { recursive: true, force: true });
mkdirSync(join(out, 'assets'), { recursive: true });
mkdirSync(join(out, 'app'));

// days ago and place of each file; the others are a little older
const about = {
  '/Photos/Norway/Fjord at dawn.jpg': [0.13, 62.10, 7.09], '/Photos/Norway/Blue hour.jpg': [0.12, 69.65, 18.96], '/Photos/Norway/Lake mirror.jpg': [0.14, 61.63, 8.31],
  '/Photos/Norway/Above the clouds.jpg': [1.2, 61.64, 8.30], '/Photos/Norway/Northern night.jpg': [1.6, 68.23, 14.56],
  '/Photos/Iceland/Red evening.jpg': [33, 64.05, -16.18], '/Photos/Iceland/Green valley.jpg': [34, 63.53, -19.51], '/Photos/Iceland/Cold coast.jpg': [35, 63.40, -19.04], '/Photos/Iceland/Stars over camp.jpg': [36, 65.72, -17.37],
  '/Photos/Autumn walk.jpg': [62, 47.55, 10.75], '/Photos/Morning mist.jpg': [64, 48.0, 8.1], '/Photos/Summer ridge.jpg': [160, 46.56, 8.0],
  '/Videos/Night sky.mp4': [3.1], '/Videos/Fjord timelapse.mp4': [0.5], '/Welcome.md': [0.02], '/Documents/Packing list.md': [0.05], '/Recipes/Pancakes.md': [2.2], '/Projects/Garden plan/Ideas.md': [1.1],
};
const list = [];
(function walk(dir) {
  for (const e of readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
    const p = join(dir, e.name);
    if (e.isDirectory()) { walk(p); continue; }
    const name = '/' + relative(join(here, 'files'), p).replaceAll('\\', '/');
    const [days, lat, lon] = about[name] || [9 + list.length];
    const [w, h] = /\.jpg$/.test(name) ? jpegSize(readFileSync(p)) : /\.mp4$/.test(name) ? [960, 540] : [];
    list.push([name, statSync(p).size, days, w, h, lat, lon]);
  }
})(join(here, 'files'));
function jpegSize(b) {
  for (let i = 2; i < b.length;) {
    if (b[i] === 0xff && b[i + 1] >= 0xc0 && b[i + 1] <= 0xc2) return [b.readUInt16BE(i + 7), b.readUInt16BE(i + 5)];
    i += 2 + b.readUInt16BE(i + 2);
  }
  return [];
}

const fill = (s) => s.replaceAll('__BASE__', base).replaceAll('__SITE__', site).replaceAll('__LIST__', JSON.stringify(list));
// the app expects to be at the top of its address and to have a server
function adapt(name, s) {
  s = s.replaceAll('/assets/', base + '/assets/');
  if (name.endsWith('.js')) {
    s = s.replaceAll(/(?<![.\w])location\.href = /g, 'demoLocation.href = ')
      .replaceAll("'/s/'", `'${base}/s/'`)
      .replaceAll("location.pathname.split('/')[2]", "location.pathname.split('/').pop()");
  }
  if (name.endsWith('.html')) {
    s = s.replace('</title>', `</title>\n<meta name="robots" content="noindex">\n<link rel="stylesheet" href="${base}/demo.css">\n<script src="${base}/page.js"></script>`);
  }
  return s;
}
for (const f of readdirSync(app)) {
  if (f.startsWith('login.')) continue;
  const to = f === 'index.html' ? 'app.html' : f === 'share.html' ? f : 'assets/' + f;
  if (/\.(js|css|html|svg)$/.test(f)) writeFileSync(join(out, to), adapt(f, readFileSync(join(app, f), 'utf8')));
  else writeFileSync(join(out, to), readFileSync(join(app, f)));
}
for (const f of ['sw.js', 'start.js', 'page.js', 'demo.css', 'index.html']) writeFileSync(join(out, f), fill(readFileSync(join(here, f), 'utf8')));
// opened without the service worker: start it first
const again = `<!DOCTYPE html><meta charset="utf-8"><title>AeroVault demo</title><script>location.replace('${base}/' + location.hash)</script>`;
writeFileSync(join(out, 'app/index.html'), again);
writeFileSync(join(out, '404.html'), again);
writeFileSync(join(out, '.nojekyll'), '');
for (const d of ['files', 'thumbs']) cpSync(join(here, d), join(out, d), { recursive: true });
mkdirSync(join(out, 'shots'));
try { cpSync(join(here, '../docs/screenshots/home.jpg'), join(out, 'shots/home.jpg')); } catch { /* not there yet */ }
console.log(`${list.length} files, demo in ${out} for ${site}/`);
