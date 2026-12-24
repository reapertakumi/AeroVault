// The demo's stand-in for the AeroVault server: a service worker that answers
// the web app's requests from made-up files, in the visitor's own browser.
// Nothing leaves the browser, and opening the app again starts afresh.
'use strict';
const BASE = '__BASE__';
const LIST = __LIST__; // [path, size, days ago, width, height, lat, lon]
const DAY = 86400, now = () => Math.floor(Date.now() / 1000);

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));

// ---------- what is remembered ----------
// The browser stops a service worker that has nothing to do, so the state is
// also kept in IndexedDB until the app is opened again.
let db = null, blobs = new Map();
const idb = new Promise((ok) => {
  const r = indexedDB.open('aerovault-demo', 1);
  r.onupgradeneeded = () => r.result.createObjectStore('kv');
  r.onsuccess = () => ok(r.result);
  r.onerror = () => ok(null);
});
async function store(mode, run) {
  const d = await idb;
  if (!d) return undefined;
  return new Promise((ok) => {
    const t = d.transaction('kv', mode), r = run(t.objectStore('kv'));
    t.oncomplete = () => ok(r && r.result);
    t.onerror = t.onabort = () => ok(undefined);
  });
}
const save = () => store('readwrite', (s) => s.put(db, 'db'));
async function keep(blob) {
  const id = 'b' + Math.random().toString(36).slice(2);
  blobs.set(id, blob);
  await store('readwrite', (s) => s.put(blob, id));
  return id;
}
async function ready() {
  if (!db) db = await store('readonly', (s) => s.get('db'));
  if (!db) await reset();
}
async function reset() {
  blobs = new Map();
  db = fresh();
  await store('readwrite', (s) => { s.clear(); s.put(db, 'db'); });
}

// ---------- paths ----------
const parent = (p) => p.slice(0, p.lastIndexOf('/')) || '/';
const base = (p) => p.slice(p.lastIndexOf('/') + 1);
const under = (p, d) => d === '/' || p === d || p.startsWith(d + '/');
const ext = (p) => { const b = base(p), i = b.lastIndexOf('.'); return i > 0 ? b.slice(i + 1).toLowerCase() : ''; };
const clean = (p) => '/' + String(p || '').split('/').filter((x) => x && x !== '.' && x !== '..').join('/');
const KINDS = { image: ['jpg', 'jpeg', 'png', 'gif', 'webp', 'avif', 'heic', 'bmp', 'svg'], video: ['mp4', 'mov', 'm4v', 'webm', 'mkv'], audio: ['mp3', 'm4a', 'flac', 'ogg', 'wav'] };
const kind = (p) => Object.keys(KINDS).find((k) => KINDS[k].includes(ext(p))) || '';
const category = (p) => ({ image: 'photos', video: 'videos', audio: 'music' }[kind(p)] || (['zip', '7z', 'gz'].includes(ext(p)) ? 'archives' : ['md', 'txt', 'csv', 'pdf', 'docx', 'json'].includes(ext(p)) ? 'documents' : 'other'));
const TYPES = { jpg: 'image/jpeg', jpeg: 'image/jpeg', png: 'image/png', gif: 'image/gif', webp: 'image/webp', avif: 'image/avif', svg: 'image/svg+xml', mp4: 'video/mp4', m4v: 'video/mp4', mov: 'video/mp4', webm: 'video/webm', mp3: 'audio/mpeg', m4a: 'audio/mp4', ogg: 'audio/ogg', wav: 'audio/wav', pdf: 'application/pdf', zip: 'application/zip' };
const mime = (p) => TYPES[ext(p)] || 'text/plain; charset=utf-8';
const id = () => ++db.next;
const hex = () => Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, '0')).join('');

// ---------- the made-up vault ----------
function fresh() {
  const t = now(), files = {};
  const dir = (p) => { if (p !== '/' && !files[p]) { dir(parent(p)); files[p] = { dir: true, size: 0, mtime: t - 20 * DAY }; } };
  for (const [p, size, days, w, h, lat, lon] of LIST) {
    dir(parent(p));
    files[p] = { size, mtime: Math.round(t - days * DAY), src: p, w, h, lat, lon };
    for (let d = parent(p); d !== '/'; d = parent(d)) files[d].mtime = Math.max(files[d].mtime, files[p].mtime);
  }
  files['/Documents'].starred = files['/Photos/Norway/Lake mirror.jpg'].starred = files['/Recipes/Pancakes.md'].starred = true;
  files['/Photos/Norway'].tags = files['/Photos/Iceland'].tags = [1];
  files['/Documents/Packing list.md'].tags = [1];
  files['/Projects/Garden plan'].tags = [2];
  files['/Projects'].style = { color: '#12a594' };
  const act = (h, action, path, more) => ({ id: 0, user: 'demo', at: t - Math.round(h * 3600), action, path, device: 'Chrome on Windows', ip: '192.168.1.20', ...more });
  const phone = { device: 'AeroVault app', ip: '192.168.1.34' };
  const activity = [
    act(1, 'save', '/Documents/Packing list.md', { size: 180 }), act(3, 'upload', '/Photos/Norway/Fjord at dawn.jpg', { size: 83000, ...phone }),
    act(3, 'upload', '/Photos/Norway/Blue hour.jpg', { size: 104000, ...phone }), act(3, 'upload', '/Photos/Norway/Lake mirror.jpg', { size: 104000, ...phone }),
    act(7, 'share', '/Photos/Norway'), act(26, 'mkdir', '/Projects/Garden plan'), act(27, 'move', '/Recipes/Pancakes.md', { to: '/Recipes/Pancakes.md' }),
    act(50, 'trash', '/Documents/Old draft.txt', { size: 412 }), act(74, 'upload', '/Videos/Night sky.mp4', { size: 57000, ...phone }),
  ].filter((a) => a.action !== 'move');
  activity.forEach((a, i) => { a.id = activity.length - i; });
  return {
    next: 100, files, activity, prefs: {}, branding: { name: '', logo: false, wallpaper: false, updated: 0 },
    trash: [{ id: 'aa11', origPath: '/Documents/Old draft.txt', name: 'Old draft.txt', isDir: false, size: 24, deletedAt: t - 2 * DAY, items: { '/Documents/Old draft.txt': { size: 24, mtime: t - 9 * DAY, text: 'An old draft, not needed.' } } }],
    versions: [{ id: 'cc33', path: '/Documents/Packing list.md', size: 52, mtime: t - 5 * DAY, createdAt: t - DAY, text: '# Packing list\n\n- [ ] Tent\n- [ ] Sleeping bags\n' }],
    tags: [{ id: 1, name: 'Travel', color: '#4f8cff' }, { id: 2, name: 'Home', color: '#30a46c' }],
    albums: [
      { id: 3, name: 'Best of the north', cover: '/Photos/Norway/Lake mirror.jpg', createdAt: t - 6 * DAY, paths: ['/Photos/Norway/Lake mirror.jpg', '/Photos/Norway/Fjord at dawn.jpg', '/Photos/Iceland/Red evening.jpg', '/Photos/Norway/Above the clouds.jpg'] },
      { id: 4, name: 'Nights', cover: '/Photos/Norway/Northern night.jpg', createdAt: t - 4 * DAY, paths: ['/Photos/Norway/Northern night.jpg', '/Photos/Iceland/Stars over camp.jpg', '/Videos/Night sky.mp4'] },
    ],
    shares: [{ id: 5, token: 'demo-norway', owner: 'demo', path: '/Photos/Norway', isDir: true, kind: 'link', canWrite: false, hasPassword: false, expiresAt: t + 20 * DAY, maxDownloads: 0, downloads: 3, views: 11, uploads: 0, note: 'The photos from our trip', createdAt: t - 7 * 3600, lastAccess: t - 3600 }],
    retention: { mode: 'simple', keep: 5, days: 30, trashDays: 30 },
    alerts: { url: '', events: ['login', 'fail', 'guard', 'share'] },
    guard: { blocks: [], enabled: true, minutes: 10, threshold: 300 },
    sort: { enabled: false, rules: [{ id: 6, folder: '/Downloads', exts: ['pdf'], contains: '', dest: '/Documents/{year}', enabled: true, moved: 0 }] },
    users: [{ id: 1, username: 'demo', isAdmin: true, quotaBytes: 0, createdAt: t - 90 * DAY, twoFactor: false }, { id: 2, username: 'sam', isAdmin: false, quotaBytes: 50 * 1024 ** 3, createdAt: t - 60 * DAY, twoFactor: true }],
    backups: [0, 1, 2, 3].map((d) => snapshot(t - d * DAY - 5 * 3600, d === 3 ? LIST.length : 2)),
    uploads: {},
  };
}
function snapshot(at, copied) {
  const name = new Date(at * 1000).toISOString().slice(0, 19).replace('T', '_').replace(/:/g, '-');
  const files = LIST.length, bytes = LIST.reduce((n, f) => n + f[1], 0);
  return { name, startedAt: at, finishedAt: at + 4, status: 'ok', files, copied, linked: files - copied, bytes, onDisk: true, check: { snapshot: name, full: false, at: at + 5, seconds: 0.4, ok: true, db: 'ok', users: 2, files, read: files, bytes, compared: files } };
}
const F = (p) => db.files[p];
const children = (d) => Object.keys(db.files).filter((p) => parent(p) === d);
const inside = (p) => Object.keys(db.files).filter((x) => under(x, p));
const entry = (p, more) => {
  const f = F(p), e = { path: p, name: base(p), isDir: !!f.dir, size: f.size, mtime: f.mtime, ...more };
  if (f.starred) e.starred = true;
  return e;
};
const media = (list) => list.filter((p) => F(p) && !F(p).dir && ['image', 'video'].includes(kind(p))).map((p) => entry(p, { kind: kind(p) })).sort((a, b) => b.mtime - a.mtime);
const all = () => Object.keys(db.files);
const used = () => all().reduce((n, p) => n + F(p).size, 0);
const version = (f) => f.mtime + '-' + f.size + '-' + (f.blob || f.src || '');
function log(action, path, more) {
  const e = { id: id(), user: 'demo', at: now(), action, path, device: 'This browser', ip: '192.168.1.20', ...more };
  db.activity.unshift(e);
  if (db.activity.length > 300) db.activity.length = 300;
}
class Fail extends Error { constructor(status, msg) { super(msg); this.status = status; } }
const need = (p) => { p = clean(p); if (p !== '/' && !F(p)) throw new Fail(404, 'not found'); return p; };
const mkdirs = (d) => { if (d !== '/' && !F(d)) { mkdirs(parent(d)); db.files[d] = { dir: true, size: 0, mtime: now() }; } };
function free(p) { // "name (1).ext" when the name is taken
  if (!F(p)) return p;
  const e = F(p).dir ? '' : ext(p), stem = e ? p.slice(0, -e.length - 1) : p;
  for (let i = 1; ; i++) { const n = `${stem} (${i})${e ? '.' + e : ''}`; if (!F(n)) return n; }
}
// others follow a file that was moved, or forget one that is gone
function follow(from, to) {
  const at = (p) => (under(p, from) ? to + p.slice(from.length) : p);
  for (const a of db.albums) { a.paths = a.paths.map(at); a.cover = at(a.cover); }
  for (const s of db.shares) s.path = at(s.path);
  for (const v of db.versions) v.path = at(v.path);
}
function move(from, to) {
  if (under(to, from) && to !== from) throw new Fail(400, 'a folder can’t be moved into itself');
  if (F(to)) throw new Fail(409, 'something with that name is already there');
  if (parent(to) !== '/' && !F(parent(to))) throw new Fail(404, 'that folder is not there any more');
  for (const p of inside(from)) { db.files[to + p.slice(from.length)] = db.files[p]; delete db.files[p]; }
  follow(from, to);
}
async function put(p, blob, mtime) {
  p = clean(p);
  if (blob.size > 200 * 1024 * 1024) throw new Fail(413, 'the demo takes files up to 200 MB');
  mkdirs(parent(p));
  const old = F(p);
  if (old && old.dir) throw new Fail(409, 'a folder has this name');
  if (old && db.retention.mode !== 'off') {
    db.versions.unshift({ id: hex(), path: p, size: old.size, mtime: old.mtime, createdAt: now(), src: old.src, blob: old.blob, text: old.text });
  }
  db.files[p] = { size: blob.size, mtime: mtime > 0 ? Math.floor(mtime / 1000) : now(), blob: await keep(blob), added: now(), starred: old && old.starred, tags: old && old.tags };
  return p;
}
async function content(f, name) {
  if (f.text !== undefined) return new Blob([f.text], { type: mime(name) });
  if (f.blob) {
    const b = blobs.get(f.blob) || await store('readonly', (s) => s.get(f.blob));
    if (!b) throw new Fail(404, 'not found');
    blobs.set(f.blob, b);
    return b.slice(0, b.size, mime(name));
  }
  const r = await fetch(BASE + '/files' + encodeURI(f.src).replace(/#/g, '%23').replace(/\?/g, '%3F'));
  if (!r.ok) throw new Fail(404, 'not found');
  return new Blob([await r.arrayBuffer()], { type: mime(name) });
}

// ---------- answers ----------
const json = (v, status = 200) => new Response(JSON.stringify(v), { status, headers: { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' } });
function serve(blob, req, name, download) {
  const h = { 'Content-Type': blob.type, 'Accept-Ranges': 'bytes', 'Cache-Control': 'no-store' };
  if (download) h['Content-Disposition'] = "attachment; filename*=UTF-8''" + encodeURIComponent(name);
  const m = /^bytes=(\d*)-(\d*)$/.exec(req.headers.get('Range') || '');
  if (m && (m[1] || m[2])) {
    const from = m[1] ? +m[1] : Math.max(0, blob.size - m[2]), to = m[1] && m[2] ? Math.min(+m[2], blob.size - 1) : blob.size - 1;
    if (from > to) return new Response(null, { status: 416, headers: { 'Content-Range': 'bytes */' + blob.size } });
    h['Content-Range'] = `bytes ${from}-${to}/${blob.size}`;
    h['Content-Length'] = String(to - from + 1);
    return new Response(blob.slice(from, to + 1, blob.type), { status: 206, headers: h });
  }
  h['Content-Length'] = String(blob.size);
  return new Response(blob, { headers: h });
}
async function thumb(p, big) {
  const f = F(p), k = kind(p);
  if (!['image', 'video'].includes(k)) throw new Fail(404, 'no poster yet');
  if (f.poster) return new Response(blobs.get(f.poster) || await store('readonly', (s) => s.get(f.poster)), { headers: { 'Content-Type': 'image/jpeg' } });
  if (f.src && (k === 'video' || !big)) return fetch(BASE + '/thumbs/' + encodeURIComponent(f.src.slice(1).replace(/\//g, '_')) + '.jpg');
  if (k === 'video') throw new Fail(404, 'no poster yet');
  const b = await content(f, p);
  if (big || !self.OffscreenCanvas || ext(p) === 'svg') return new Response(b);
  try {
    const im = await createImageBitmap(b), s = Math.min(1, 480 / Math.max(im.width, im.height));
    const c = new OffscreenCanvas(Math.max(1, Math.round(im.width * s)), Math.max(1, Math.round(im.height * s)));
    c.getContext('2d').drawImage(im, 0, 0, c.width, c.height);
    return new Response(await c.convertToBlob({ type: 'image/jpeg', quality: 0.8 }));
  } catch { return new Response(b); }
}
// the SHA-256 of the SHA-256s of each 4 MiB, as hash.js and the server do
async function hash(blob) {
  const n = Math.ceil(blob.size / (4 << 20)), sums = new Uint8Array(n * 32);
  for (let i = 0; i < n; i++) sums.set(new Uint8Array(await crypto.subtle.digest('SHA-256', await blob.slice(i * (4 << 20), (i + 1) * (4 << 20)).arrayBuffer())), i * 32);
  return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', sums)), (b) => b.toString(16).padStart(2, '0')).join('');
}
const CRC = Uint32Array.from({ length: 256 }, (_, n) => { for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1; return n; });
async function zip(paths, root) { // stored, not compressed
  const parts = [], dir = [];
  let at = 0;
  const enc = new TextEncoder();
  for (const top of paths) {
    for (const p of inside(top).filter((x) => !F(x).dir)) {
      const data = new Uint8Array(await (await content(F(p), p)).arrayBuffer()), name = enc.encode(p.slice((root || parent(top)).replace(/\/$/, '').length + 1));
      let c = 0xffffffff;
      for (const b of data) c = CRC[(c ^ b) & 255] ^ (c >>> 8);
      c = (c ^ 0xffffffff) >>> 0;
      const head = new DataView(new ArrayBuffer(30)), cen = new DataView(new ArrayBuffer(46));
      const common = (v, o) => { v.setUint16(o, 20, true); v.setUint16(o + 2, 0x800, true); v.setUint32(o + 6, 0x5a210000, true); v.setUint32(o + 10, c, true); v.setUint32(o + 14, data.length, true); v.setUint32(o + 18, data.length, true); v.setUint16(o + 22, name.length, true); };
      head.setUint32(0, 0x04034b50, true); common(head, 4);
      cen.setUint32(0, 0x02014b50, true); cen.setUint16(4, 20, true); common(cen, 6); cen.setUint32(42, at, true);
      parts.push(head.buffer, name, data);
      dir.push(cen.buffer, name);
      at += 30 + name.length + data.length;
    }
  }
  const size = dir.reduce((n, x) => n + x.byteLength, 0), end = new DataView(new ArrayBuffer(22));
  end.setUint32(0, 0x06054b50, true); end.setUint16(8, dir.length / 2, true); end.setUint16(10, dir.length / 2, true); end.setUint32(12, size, true); end.setUint32(16, at, true);
  return new Blob([...parts, ...dir, end.buffer], { type: 'application/zip' });
}

const NOSERVER = 'The demo has no server, so this only works in your own AeroVault.';
const album = (a) => { const l = a.paths.filter(F), c = F(a.cover) ? a.cover : l[0] || ''; return { id: a.id, name: a.name, count: l.length, cover: c, createdAt: a.createdAt, coverTime: c && F(c).mtime, coverSize: c && F(c).size }; };
const byId = (list, v) => { const x = list.find((i) => String(i.id) === String(v)); if (!x) throw new Fail(404, 'not found'); return x; };
const drop = (list, x) => list.splice(list.indexOf(x), 1);
const me = () => ({ prefs: db.prefs, release: 'demo', trashBytes: db.trash.reduce((n, t) => n + t.size, 0), usedBytes: used(), user: db.users[0], video: true });
const report = () => {
  const wave = (a, b, s) => a + (b - a) * (0.5 + 0.5 * Math.sin(Date.now() / 1000 / s));
  return {
    time: now(), model: 'Raspberry Pi 5 Model B', hostname: 'raspberrypi', os: 'linux', arch: 'arm64', go: 'go1.27',
    cpu: { model: 'Cortex-A76', cores: 4, usage: wave(2, 7, 9), process: +wave(0.2, 1.4, 6).toFixed(1), load: [0.12, 0.09, 0.05], tempC: wave(43, 46, 25), freqMHz: 1500 },
    throttle: { known: true, now: [], past: [] },
    memory: { total: 8 * 1024 ** 3, available: 6.4 * 1024 ** 3, limit: 256 * 1024 ** 2, used: 31 * 1024 ** 2, processRSS: 31 * 1024 ** 2, goHeap: 9e6, goroutines: 15 },
    disks: [{ name: 'Files', path: '/data', total: 1e12, free: 6.12e11 }, { name: 'Backups', path: '/backups', total: 2e12, free: 1.44e12 }],
    uptimeSystem: 41 * DAY, uptimeProcess: 6 * DAY,
  };
};
const offsite = () => ({ config: { enabled: false, endpoint: '', region: '', bucket: '', prefix: '', accessKey: '' }, hasPassphrase: false, hasSecret: false, status: { running: false, done: 0, total: 0, bytes: 0, lastAt: 0, lastOk: false, lastText: '', files: 0, stored: 0, uploaded: 0, skipped: 0 } });
const backups = () => ({ keep: 7, phase: '', running: false, schedule: '03:00', snapshots: db.backups });

// "METHOD /api/path/:id" -> what the server would say. A handler gets
// { q: query, b: body, id, req } and returns JSON, or a Response.
const R = {
  'GET /api/status': () => ({ setupNeeded: false, user: db.users[0] }),
  'GET /api/branding': () => db.branding,
  'POST /api/logout': () => ({ ok: true }),
  'GET /api/me': me,
  'PUT /api/me/prefs': ({ b }) => (db.prefs = b),
  'POST /api/me/password': () => { throw new Fail(400, NOSERVER); },
  'GET /api/me/security': () => ({ appPasswords: [{ id: 7, name: 'Windows drive', createdAt: now() - 30 * DAY, lastUsed: now() - 600, lastIp: '192.168.1.20' }], history: [{ at: now() - 60, ip: '192.168.1.20', device: 'This browser', method: 'web', ok: true, detail: '' }, { at: now() - DAY, ip: '192.168.1.34', device: 'AeroVault app', method: 'web', ok: true, detail: '' }], recoveryLeft: 0, sessions: [{ id: 1, device: 'This browser', app: false, phone: false, ip: '192.168.1.20', createdAt: now() - 60, lastSeen: now(), current: true }, { id: 2, device: 'AeroVault app', app: true, phone: true, ip: '192.168.1.34', createdAt: now() - 12 * DAY, lastSeen: now() - 900, current: false }], twoFactor: false }),
  'POST /api/me/sessions/end-others': () => ({ ended: 1 }),
  'GET /api/me/passkeys': () => ({ passkeys: [], unavailable: 'passkeys need a server; try them in your own AeroVault' }),
  'GET /api/me/alerts': () => db.alerts,
  'PUT /api/me/alerts': ({ b }) => (db.alerts = b),
  'GET /api/me/guard': () => db.guard,
  'PUT /api/me/guard': ({ b }) => { db.guard.enabled = !!b.enabled; return db.guard; },
  'GET /api/me/retention': () => db.retention,
  'PUT /api/me/retention': ({ b }) => (db.retention = b),
  'GET /api/home': () => {
    const files = all().filter((p) => !F(p).dir).sort((a, b) => F(b).mtime - F(a).mtime);
    return { media: media(files).slice(0, 12).map((m) => ({ ...m, added: m.mtime })), recent: files.slice(0, 12).map((p) => entry(p, { kind: kind(p), added: F(p).added || F(p).mtime })), starred: all().filter((p) => F(p).starred).map((p) => entry(p, { kind: kind(p), ...(F(p).dir ? { items: children(p).length, ...F(p).style } : {}) })) };
  },
  'GET /api/activity': ({ q }) => {
    const t = (q.get('q') || '').toLowerCase(), a = q.get('action'), before = +q.get('before') || Infinity;
    return { items: db.activity.filter((e) => e.id < before && (!a || e.action === a) && (!t || (e.path + ' ' + (e.to || '')).toLowerCase().includes(t))).slice(0, +q.get('limit') || 100) };
  },
  'GET /api/users/names': () => ({ names: db.users.slice(1).map((u) => u.username) }),

  // files
  'GET /api/files': ({ q }) => {
    const d = need(q.get('path'));
    const list = children(d).map((p) => {
      const f = F(p), e = entry(p);
      delete e.path;
      if (f.dir) { e.items = children(p).length; Object.assign(e, f.style); }
      const v = db.versions.filter((x) => x.path === p).length, tags = (f.tags || []).filter((i) => db.tags.some((t) => t.id === i));
      if (v) e.versions = v;
      if (tags.length) e.tags = tags;
      return e;
    });
    return { entries: list.sort((a, b) => b.isDir - a.isDir || a.name.localeCompare(b.name)), path: d };
  },
  'GET /api/files/content': async ({ q, req }) => {
    const p = need(q.get('path'));
    const r = serve(await content(F(p), p), req, base(p), q.get('download'));
    r.headers.set('X-AV-Version', version(F(p)));
    r.headers.set('Last-Modified', new Date(F(p).mtime * 1000).toUTCString());
    return r;
  },
  'PUT /api/files/content': async ({ q, req }) => {
    const p = clean(q.get('path')), old = F(p);
    if (old && q.get('overwrite') !== '1') throw new Fail(409, 'file exists');
    await put(p, await req.blob(), +q.get('mtime') || 0);
    log(old ? 'save' : 'upload', p, { size: F(p).size });
    return json({ path: p, size: F(p).size, mtime: F(p).mtime, version: version(F(p)) }, 201);
  },
  'GET /api/files/zip': async ({ q, req }) => {
    const l = q.getAll('p').concat(q.getAll('path')).map(need);
    return serve(await zip(l), req, (l.length === 1 ? base(l[0]) || 'AeroVault' : 'AeroVault') + '.zip', true);
  },
  'GET /api/files/tree': ({ q }) => { const d = need(q.get('path')); return { files: inside(d).filter((p) => !F(p).dir).map((p) => ({ path: p.slice(d === '/' ? 1 : d.length + 1), size: F(p).size, mtime: F(p).mtime * 1000 })), truncated: false }; },
  'POST /api/files/hashes': async ({ b }) => ({ items: await Promise.all(b.paths.map(async (p) => (F(p) ? { path: p, size: F(p).size, hash: await hash(await content(F(p), p)) } : { path: p, missing: true, error: 'not found' }))) }),
  'POST /api/files/mkdir': ({ b }) => { const p = clean(b.path); if (F(p)) throw new Fail(409, 'something with that name is already there'); mkdirs(p); log('mkdir', p); return { ok: true }; },
  'POST /api/files/move': ({ b }) => { const a = need(b.from), t = clean(b.to); move(a, t); log(parent(a) === parent(t) ? 'rename' : 'move', a, { to: t }); return { ok: true }; },
  'POST /api/files/copy': ({ b }) => {
    const a = need(b.from), to = free(clean((b.to === '/' ? '' : b.to) + '/' + base(a)));
    if (under(to, a) && F(a).dir) throw new Fail(400, 'a folder can’t be copied into itself');
    for (const p of inside(a)) db.files[to + p.slice(a.length)] = { ...F(p), starred: false };
    log('copy', a, { to });
    return { path: to };
  },
  'POST /api/files/delete': ({ b }) => {
    const trashed = [];
    for (const p of b.paths.map(need)) {
      const items = {};
      for (const x of inside(p)) { items[x] = F(x); delete db.files[x]; }
      const t = { id: hex(), origPath: p, name: base(p), isDir: !!items[p].dir, size: Object.values(items).reduce((n, f) => n + f.size, 0), deletedAt: now() };
      db.trash.unshift({ ...t, items });
      trashed.push(t);
      log('trash', p, { size: t.size });
    }
    return { failed: [], trashed };
  },
  'POST /api/files/unzip': () => { throw new Fail(400, NOSERVER); },
  'POST /api/star': ({ b }) => { F(need(b.path)).starred = b.starred; return { starred: b.starred }; },
  'POST /api/folders/style': ({ b }) => (F(need(b.path)).style = { ...(b.color && { color: b.color }), ...(b.icon && { icon: b.icon }) }),
  'POST /api/uploads': ({ b }) => { const p = clean(b.path); if (F(p) && !b.overwrite) throw new Fail(409, 'file exists'); if (b.size > 200 * 1024 * 1024) throw new Fail(413, 'the demo takes files up to 200 MB'); const u = hex(); db.uploads[u] = { path: p, size: b.size, parts: [], got: 0 }; return json({ id: u, chunkSize: 8 << 20 }, 201); },
  'GET /api/uploads/:id': ({ id }) => ({ offset: db.uploads[id].got }),
  'PUT /api/uploads/:id': async ({ id, req }) => { const u = db.uploads[id]; if (!u) throw new Fail(404, 'not found'); const c = await req.blob(); u.parts.push(await keep(c)); u.got += c.size; return { offset: u.got }; },
  'POST /api/uploads/:id/finish': async ({ id, q }) => {
    const u = db.uploads[id];
    if (!u) throw new Fail(404, 'not found');
    const parts = await Promise.all(u.parts.map((x) => content({ blob: x }, u.path)));
    await put(u.path, new Blob(parts), +q.get('mtime') || 0);
    delete db.uploads[id];
    log('upload', u.path, { size: u.size });
    return { path: u.path, size: u.size };
  },
  'DELETE /api/uploads/:id': ({ id }) => { delete db.uploads[id]; return { ok: true }; },

  // pictures and videos
  'GET /api/thumb': ({ q }) => thumb(need(q.get('path')), q.get('s') === 'preview'),
  'POST /api/thumb': async ({ q, req }) => { F(need(q.get('path'))).poster = await keep(await req.blob()); return { ok: true }; },
  'GET /api/size': async ({ q }) => {
    const p = need(q.get('path')), f = F(p);
    if (!f.w) { try { const im = await createImageBitmap(await content(f, p)); f.w = im.width; f.h = im.height; } catch { throw new Fail(404, 'no size'); } }
    return { w: f.w, h: f.h };
  },
  'GET /api/media': () => ({ items: media(all()) }),
  'GET /api/video': ({ q }) => { const f = F(need(q.get('path'))), s = { w: f.w || 1280, h: f.h || 720 }; return { full: s, small: s, info: { duration: 8, codec: 'h264', ...s }, ready: false }; },
  'POST /api/video/play': () => { throw new Fail(503, 'Converting needs a server. Your own AeroVault does it by itself.'); },
  'POST /api/video/edit': () => { throw new Fail(503, 'Saving a video needs a server, and the demo has none. Your own AeroVault does it.'); },
  'GET /api/places': () => ({ items: all().filter((p) => F(p).lat).map((p) => ({ path: p, name: base(p), mtime: F(p).mtime, lat: F(p).lat, lon: F(p).lon, size: F(p).size, starred: !!F(p).starred })), photos: all().filter((p) => ext(p) === 'jpg').length }),
  'GET /api/albums': () => ({ albums: db.albums.map(album) }),
  'POST /api/albums': ({ b }) => { const a = { id: id(), name: b.name, cover: '', createdAt: now(), paths: (b.paths || []).filter(F) }; db.albums.push(a); return album(a); },
  'GET /api/albums/:id': ({ id }) => { const a = byId(db.albums, id); return { id: a.id, name: a.name, items: media(a.paths) }; },
  'POST /api/albums/:id': ({ id, b }) => { const a = byId(db.albums, id); if (b.name) a.name = b.name; if (b.cover) a.cover = b.cover; return { ok: true }; },
  'DELETE /api/albums/:id': ({ id }) => { drop(db.albums, byId(db.albums, id)); return { ok: true }; },
  'POST /api/albums/:id/items': ({ id, b }) => { const a = byId(db.albums, id), n = a.paths.length; a.paths = b.remove ? a.paths.filter((p) => !b.paths.includes(p)) : [...new Set(a.paths.concat(b.paths))]; return { changed: Math.abs(a.paths.length - n) }; },

  // tags, sorting, search
  'GET /api/tags': () => ({ tags: db.tags.map((t) => ({ ...t, count: all().filter((p) => (F(p).tags || []).includes(t.id)).length })) }),
  'POST /api/tags': ({ b }) => { const t = { id: id(), name: b.name, color: b.color }; db.tags.push(t); return { ...t, count: 0 }; },
  'POST /api/tags/of': ({ b }) => ({ tags: Object.fromEntries(b.paths.filter((p) => F(p) && (F(p).tags || []).length).map((p) => [p, F(p).tags])) }),
  'PUT /api/tags/:id': ({ id, b }) => Object.assign(byId(db.tags, id), { name: b.name, color: b.color }),
  'DELETE /api/tags/:id': ({ id }) => { drop(db.tags, byId(db.tags, id)); return { ok: true }; },
  'GET /api/tags/:id/items': ({ id }) => ({ items: all().filter((p) => (F(p).tags || []).includes(+id)).map((p) => entry(p, { kind: kind(p), ...(F(p).dir ? { items: children(p).length, ...F(p).style } : {}) })) }),
  'POST /api/tags/:id/items': ({ id, b }) => { for (const p of b.paths.map(need)) F(p).tags = b.on ? [...new Set([...(F(p).tags || []), +id])] : (F(p).tags || []).filter((t) => t !== +id); return { ok: true }; },
  'GET /api/autosort': () => db.sort,
  'PUT /api/autosort': ({ b }) => { db.sort.enabled = !!b.enabled; return { enabled: db.sort.enabled }; },
  'POST /api/autosort/rules': ({ b }) => { const r = { ...b, id: id(), moved: 0 }; db.sort.rules.push(r); return r; },
  'PUT /api/autosort/rules/:id': ({ id, b }) => Object.assign(byId(db.sort.rules, id), b, { id: +id }),
  'DELETE /api/autosort/rules/:id': ({ id }) => { drop(db.sort.rules, byId(db.sort.rules, id)); return { ok: true }; },
  'POST /api/autosort/rules/:id/run': () => ({ moved: 0 }),
  'GET /api/search': async ({ q }) => {
    const t = (q.get('q') || '').toLowerCase().trim(), items = [], inText = q.get('content') === '1';
    for (const p of all()) {
      const f = F(p), k = f.dir ? 'folders' : category(p);
      if (q.get('type') && q.get('type') !== k) continue;
      if (q.get('in') && !under(p, q.get('in'))) continue;
      if (f.mtime < (+q.get('from') || 0) || f.mtime > (+q.get('to') || Infinity)) continue;
      if ((q.get('min') || q.get('max')) && (f.dir || f.size < +q.get('min') || f.size > (+q.get('max') || Infinity))) continue;
      if (t.split(/\s+/).every((w) => base(p).toLowerCase().includes(w))) items.push(entry(p, { match: 'name' }));
      else if (inText && !f.dir && !kind(p) && f.size < 1e6) {
        const s = await (await content(f, p)).text(), i = s.toLowerCase().indexOf(t);
        if (i >= 0) items.push(entry(p, { match: 'content', snippet: s.slice(Math.max(0, i - 40), i + 80) }));
      }
    }
    const by = { date: (a, b) => b.mtime - a.mtime, size: (a, b) => b.size - a.size, name: (a, b) => a.name.localeCompare(b.name) }[q.get('sort')];
    if (by) items.sort(by);
    return { items, total: items.length, truncated: false, contentKinds: 'text, Markdown, CSV, code, Word, Excel, PowerPoint and OpenDocument files', contentPartial: false, contentScanned: 0 };
  },

  // trash, versions, storage
  'GET /api/trash': () => ({ days: db.retention.trashDays, items: db.trash.map(({ items, ...t }) => t) }),
  'POST /api/trash/restore': ({ b }) => {
    const paths = [];
    for (const t of b.ids.map((i) => byId(db.trash, i))) {
      const to = free(t.origPath);
      mkdirs(parent(to));
      for (const [p, f] of Object.entries(t.items)) db.files[to + p.slice(t.origPath.length)] = f;
      drop(db.trash, t);
      paths.push(to);
      log('restore', to);
    }
    return { paths, failed: 0 };
  },
  'POST /api/trash/delete': ({ b }) => { for (const i of b.ids) drop(db.trash, byId(db.trash, i)); return { deleted: b.ids.length, failed: 0 }; },
  'POST /api/trash/empty': () => { const n = db.trash.length; db.trash = []; log('empty-trash', '/'); return { deleted: n }; },
  'GET /api/versions': ({ q }) => ({ items: db.versions.filter((v) => v.path === clean(q.get('path'))).map((v) => ({ id: v.id, path: v.path, size: v.size, mtime: v.mtime, createdAt: v.createdAt })), retention: db.retention }),
  'GET /api/versions/:id/content': async ({ id, req, q }) => { const v = byId(db.versions, id); return serve(await content(v, v.path), req, base(v.path), q.get('download')); },
  'POST /api/versions/:id/restore': async ({ id }) => { const v = byId(db.versions, id); await put(v.path, await content(v, v.path)); drop(db.versions, v); log('version-restore', v.path); return { ok: true }; },
  'DELETE /api/versions/:id': ({ id }) => { drop(db.versions, byId(db.versions, id)); return { ok: true }; },
  'POST /api/versions/delete-all': () => { const n = db.versions.length; db.versions = []; return { deleted: n }; },
  'GET /api/storage': () => {
    const files = all().filter((p) => !F(p).dir), cat = { videos: [0, 0], photos: [0, 0], music: [0, 0], documents: [0, 0], archives: [0, 0], other: [0, 0] };
    for (const p of files) {
      const c = cat[category(p)];
      c[0] += F(p).size; c[1]++;
    }
    return {
      breakdown: { categories: Object.entries(cat).map(([name, [bytes, n]]) => ({ name, bytes, files: n })), files: files.length, folders: all().length - files.length, bytes: used(), largest: files.sort((a, b) => F(b).size - F(a).size).slice(0, 20).map((p) => ({ path: p, size: F(p).size, mtime: F(p).mtime, starred: !!F(p).starred })) },
      quotaBytes: 0, trashBytes: db.trash.reduce((n, t) => n + t.size, 0), trashItems: db.trash.length, versionBytes: db.versions.reduce((n, v) => n + v.size, 0), versionCount: db.versions.length,
      usedBytes: used(), diskTotal: 1e12, diskFree: 6.12e11, retention: db.retention, uploadPending: 0,
    };
  },
  'GET /api/storage/duplicates': async () => {
    const by = {};
    for (const p of all().filter((x) => !F(x).dir)) (by[F(p).size] ||= []).push(p);
    const groups = [];
    for (const l of Object.values(by).filter((x) => x.length > 1)) {
      const h = {};
      for (const p of l) (h[await hash(await content(F(p), p))] ||= []).push(p);
      for (const [k, g] of Object.entries(h)) if (g.length > 1) groups.push({ hash: k, size: F(g[0]).size, files: g.map((p) => ({ path: p, size: F(p).size, mtime: F(p).mtime })) });
    }
    return { groups, seconds: 0.01, wasted: groups.reduce((n, g) => n + g.size * (g.files.length - 1), 0) };
  },

  // sharing
  'GET /api/shares': () => ({ owned: db.shares, withMe: [] }),
  'POST /api/shares': ({ b }) => {
    const p = need(b.path), s = { id: id(), token: hex(), owner: 'demo', path: p, isDir: p === '/' || !!F(p).dir, kind: b.kind || 'link', user: b.user, canWrite: !!b.canWrite, hasPassword: !!b.password, password: b.password, expiresAt: b.expiresAt || 0, maxDownloads: b.maxDownloads || 0, downloads: 0, views: 0, uploads: 0, note: b.note || '', createdAt: now(), lastAccess: 0 };
    db.shares.unshift(s);
    log('share', p, s.kind === 'user' ? { to: '@' + b.user } : s.kind === 'request' ? { to: 'request' } : {});
    return json(s, 201);
  },
  'DELETE /api/shares/:id': ({ id }) => { const s = byId(db.shares, id); drop(db.shares, s); log('unshare', s.path); return { ok: true }; },

  // the server page
  'GET /api/admin/users': () => db.users.map((u) => ({ ...u, usedBytes: u.id === 1 ? used() : 3.2e9 })),
  'POST /api/admin/users': ({ b }) => { const u = { id: id(), username: b.username, isAdmin: !!b.isAdmin, quotaBytes: b.quotaBytes || 0, createdAt: now(), twoFactor: false }; db.users.push(u); return json(u, 201); },
  'POST /api/admin/users/:id': ({ id, b }) => Object.assign(byId(db.users, id), b, { id: +id }),
  'POST /api/admin/users/:id/password': () => ({ ok: true }),
  'POST /api/admin/users/:id/2fa-off': ({ id }) => { byId(db.users, id).twoFactor = false; return { ok: true }; },
  'DELETE /api/admin/users/:id': ({ id }) => { if (+id === 1) throw new Fail(400, 'you can’t delete yourself'); drop(db.users, byId(db.users, id)); return { ok: true }; },
  'GET /api/admin/update': () => ({ enabled: false, current: 'demo', behind: 0 }),
  'POST /api/admin/update': () => ({ enabled: false, current: 'demo', behind: 0 }),
  'GET /api/admin/health': () => ({ backupRunning: false, backupSchedule: '03:00', lastBackup: db.backups[0], report: report(), usedBytes: used() + 3.2e9, users: db.users.length, version: 'demo', warnings: [] }),
  'GET /api/admin/backups': backups,
  'POST /api/admin/backups': () => { db.backups.unshift(snapshot(now() - 4, 1)); db.backups.length = Math.min(db.backups.length, 7); return json({ started: true }, 202); },
  'POST /api/admin/backups/:id/check': () => json({ started: true }, 202),
  'GET /api/admin/offsite': offsite,
  'PUT /api/admin/branding': ({ b }) => { db.branding.name = String(b.name || '').slice(0, 40); return db.branding; },
  'PUT /api/admin/branding/:id': async ({ id, req }) => { const k = id === 'logo' ? 'logo' : 'wallpaper'; db['pic-' + id] = await keep(await req.blob()); db.branding[k] = true; db.branding.updated = now(); return db.branding; },
  'DELETE /api/admin/branding/:id': ({ id }) => { db.branding[id === 'logo' ? 'logo' : 'wallpaper'] = false; db.branding.updated = now(); return db.branding; },
  'GET /api/admin/speedtest': ({ q }) => new Response(new Uint8Array(Math.min(+q.get('bytes') || 0, 32 << 20))),
  'POST /api/admin/speedtest': async ({ req }) => { await req.arrayBuffer(); return { ok: true }; },
};
const NEEDED = Object.keys(R).map((k) => { const [m, p] = k.split(' '); return { m, re: new RegExp('^' + p.replace(':id', '([^/]+)') + '$'), run: R[k] }; });

async function shared(token, what, q, req) { // the page behind a share link
  const s = db.shares.find((x) => x.token === token);
  if (!s || !(s.path === '/' || F(s.path))) throw new Fail(404, 'this link does not exist or was turned off');
  if (what === '/unlock') { if ((await req.json()).password !== s.password) throw new Fail(403, 'wrong password'); s.open = true; return { ok: true }; }
  if (s.hasPassword && !s.open) return json({ error: 'password needed', locked: true }, 401);
  if (!what) { s.views++; s.lastAccess = now(); return { canList: s.kind !== 'request', canWrite: s.canWrite, downloadsLeft: 0, expiresAt: s.expiresAt, isDir: s.isDir, kind: s.kind, maxDownloads: s.maxDownloads, name: base(s.path) || 'Files', note: s.note, owner: s.owner, signedIn: true }; }
  const rel = clean(q.get('path')), p = s.isDir ? clean(s.path + rel) : s.path;
  if (what === '/list') { need(p); return { path: rel, entries: (s.isDir ? children(p) : [p]).map((x) => { const e = entry(x); delete e.path; return e; }).sort((a, b) => b.isDir - a.isDir || a.name.localeCompare(b.name)) }; }
  if (what === '/file') { need(p); if (q.get('download')) s.downloads++; return serve(await content(F(p), p), req, base(p), q.get('download')); }
  if (what === '/thumb') return thumb(need(p), q.get('s') === 'preview');
  if (what === '/zip') { s.downloads++; return serve(await zip([need(p)]), req, base(p) + '.zip', true); }
  if (what === '/upload' && (s.canWrite || s.kind === 'request')) { const to = free(clean(p + '/' + (q.get('name') || ''))); await put(to, await req.blob()); s.uploads++; log('share-upload', to); return { ok: true, path: to }; }
  if (what === '/mkdir' && s.canWrite) { mkdirs(clean(s.path + clean((await req.json()).path))); return { ok: true }; }
  throw new Fail(400, NOSERVER);
}

async function answer(req, url) {
  await ready();
  const m = req.method, path = decodeURIComponent(url.pathname);
  try {
    let out;
    const s = /^\/api\/s\/([^/]+)(\/\w+)?$/.exec(path);
    if (s) out = await shared(s[1], s[2], url.searchParams, req);
    else {
      const r = NEEDED.find((x) => x.m === m && x.re.test(path));
      if (!r) throw new Fail(m === 'GET' ? 404 : 400, NOSERVER);
      const b = m !== 'GET' && /json/.test(req.headers.get('Content-Type') || '') ? await req.json() : {};
      out = await r.run({ q: url.searchParams, b, id: (r.re.exec(path) || [])[1], req });
    }
    if (m !== 'GET' || s) await save();
    return out instanceof Response ? out : json(out);
  } catch (e) { return json({ error: e.message }, e.status || 500); }
}
async function page(file) {
  const r = await fetch(BASE + '/' + file);
  return new Response(await r.text(), { headers: { 'Content-Type': 'text/html; charset=utf-8' } });
}

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url), p = url.pathname;
  if (url.origin !== location.origin) return;
  if (e.request.mode === 'navigate') {
    if (p === BASE + '/app/') e.respondWith(reset().then(() => page('app.html')));
    else if (p.startsWith(BASE + '/s/')) e.respondWith(page('share.html'));
    return;
  }
  if (p === '/healthz') e.respondWith(new Response('ok'));
  else if (p.startsWith('/api/')) e.respondWith(answer(e.request, url));
  else if (p.startsWith('/branding/')) e.respondWith(ready().then(async () => { const b = db['pic-' + p.slice(10)]; return b ? new Response(await content({ blob: b }, 'a.png')) : new Response('', { status: 404 }); }));
});
