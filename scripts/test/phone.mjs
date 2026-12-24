// Drives the real Android app on an emulator (or a phone over adb): connects to
// a fresh AeroVault, opens every page and every screen of the app, and presses
// the buttons. Run by .github/workflows/phone-test.yml; by hand:
//   adb install app-debug.apk && node scripts/test/phone.mjs <server as seen from the phone> <the same from here>
// The app has to be a debug build. Screenshots go to ./shots.
import { execFileSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';

const [PHONE, HERE] = [process.argv[2] || 'http://10.0.2.2:8080', process.argv[3] || 'http://127.0.0.1:8080'];
const APP = 'app.aerovault';
const nap = (ms) => new Promise((r) => setTimeout(r, ms));
const adb = (...a) => execFileSync('adb', a, { encoding: 'utf8', maxBuffer: 1 << 26 });
const sh = (c) => adb('shell', c);
let failed = 0, shots = 0;
mkdirSync('shots', { recursive: true });
const check = (name, ok, more = '') => { if (!ok) failed++; console.log((ok ? 'ok    ' : 'FAIL  ') + name + (more && !ok ? '  -> ' + more : '')); };
const shot = (name) => {
  try { writeFileSync(`shots/${String(++shots).padStart(2, '0')}-${name}.png`, execFileSync('adb', ['exec-out', 'screencap', '-p'], { maxBuffer: 1 << 26 })); } catch { /* only a picture */ }
};

// ---------- the phone's own screens ----------
const unxml = (s) => s.replace(/&#(\d+);/g, (_, n) => String.fromCharCode(n)).replace(/&quot;/g, '"').replace(/&apos;/g, "'").replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&');
function ui() {
  for (let i = 0; i < 4; i++) {
    try {
      const x = adb('exec-out', 'uiautomator', 'dump', '/dev/tty');
      const out = [...x.matchAll(/<node ([^>]*)>/g)].map((m) => {
        const at = (k) => { const v = m[1].match(new RegExp(`(?:^| )${k}=(?:"([^"]*)"|'([^']*)')`)) || []; return unxml(v[1] ?? v[2] ?? ''); }; // '...' when the text has a " in it
        const b = at('bounds').match(/\d+/g) || [0, 0, 0, 0];
        return { text: at('text'), id: at('resource-id').split('/').pop(), pkg: at('package'), cls: at('class').split('.').pop(), checked: at('checked') === 'true', x: (+b[0] + +b[2]) / 2, y: (+b[1] + +b[3]) / 2, h: b[3] - b[1] };
      });
      if (out.length) return out;
    } catch { /* it was moving */ }
  }
  return [];
}
const same = (n, w) => (w instanceof RegExp ? w.test(n.text) : n.id === w || n.text.toLowerCase() === w.toLowerCase());
async function find(want, ms = 9000) {
  for (const end = Date.now() + ms; ;) {
    const now = ui(), hung = now.find((x) => /isn.t responding/.test(x.text)), wait = now.find((x) => x.text === 'Wait');
    if (hung && wait && !hung.text.startsWith('AeroVault')) { // another app of the emulator
      sh(`input tap ${wait.x} ${wait.y}`);
      await nap(3000);
      continue;
    }
    const all = now.filter((x) => same(x, want) && x.h > 4), n = all.find((x) => x.id === want || x.cls === 'Button') || all[0];
    if (n) return n;
    if (Date.now() > end) return null;
    await nap(300);
  }
}
async function press(want, scroll = true) {
  for (let i = 0; i < 5; i++) {
    const n = await find(want, i ? 500 : 2500);
    if (n) { sh(`input tap ${n.x} ${n.y}`); await nap(500); return true; }
    if (!scroll) break;
    sh('input swipe 540 1500 540 700 250');
    await nap(500);
  }
  check('found on the screen: ' + want, false, ui().map((n) => n.text).filter(Boolean).join(' | '));
  return false;
}
const back = async () => { sh('input keyevent BACK'); await nap(700); };
const top = () => (sh('dumpsys activity activities').match(/(?:topResumedActivity|mResumedActivity|ResumedActivity)[^\n]*?([\w.]+\/[\w.]+)/) || [])[1] || '';
const crashed = () => { // only the app: uiautomator itself falls over now and then
  const l = sh('logcat -d -b crash').split('\n'), i = l.findIndex((x) => x.includes('Process: ' + APP));
  const hung = sh('logcat -d -b all').split('\n').filter((x) => x.includes('ANR in ' + APP));
  return i < 0 ? hung.join('\n') : l.slice(Math.max(0, i - 1), i + 12).join('\n');
};

// ---------- the page inside the app ----------
let ws, seq = 0;
const waiting = new Map(), pageErrors = [];
async function attach() {
  if (ws) ws.close();
  for (let i = 0; i < 40; i++) {
    try {
      const pid = sh('pidof ' + APP).trim();
      adb('forward', 'tcp:9333', 'localabstract:webview_devtools_remote_' + pid);
      const t = (await (await fetch('http://127.0.0.1:9333/json')).json()).find((x) => x.type === 'page' && x.url.startsWith(PHONE));
      if (t) {
        ws = new WebSocket(t.webSocketDebuggerUrl);
        await new Promise((ok, no) => { ws.onopen = ok; ws.onerror = no; });
        ws.onmessage = (m) => {
          const d = JSON.parse(m.data);
          if (d.id) { waiting.get(d.id)?.(d); waiting.delete(d.id); }
          if (d.method === 'Runtime.exceptionThrown') pageErrors.push(d.params.exceptionDetails.exception?.description || d.params.exceptionDetails.text);
        };
        await cdp('Runtime.enable');
        return true;
      }
    } catch { /* not up yet */ }
    await nap(500);
  }
  return false;
}
const cdp = (method, params = {}) => new Promise((ok, no) => {
  const id = ++seq;
  const t = setTimeout(() => no(new Error('no answer to ' + method)), 20000);
  waiting.set(id, (d) => { clearTimeout(t); ok(d.result || {}); });
  ws.send(JSON.stringify({ id, method, params }));
});
async function js(code) {
  const r = await cdp('Runtime.evaluate', { expression: `(async()=>{${code}})()`, awaitPromise: true, returnByValue: true, userGesture: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
  return r.result?.value;
}
async function until(code, ms = 8000) {
  for (const end = Date.now() + ms; Date.now() < end; await nap(200)) if (await js('return ' + code).catch(() => 0)) return true;
  return false;
}
const isOpen = (id) => `(()=>{const e=document.getElementById('${id}');return !!e&&e.getClientRects().length>0&&getComputedStyle(e).visibility!=='hidden'})()`;
/** Touches something in the page with a real finger. */
async function tap(sel) {
  const p = await js(`const e=document.querySelector(${JSON.stringify(sel)});if(!e||!e.getClientRects().length)return null;e.scrollIntoView({block:'center'});await new Promise(r=>setTimeout(r,150));const b=e.getBoundingClientRect();return{x:b.x+b.width/2,y:b.y+b.height/2}`);
  if (!p) { check('in the page: ' + sel, false); return; }
  await cdp('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [p] });
  await cdp('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
  await nap(600);
}

// ---------- from this computer ----------
let cookie = '';
async function api(method, path, body, type = 'application/json') {
  const r = await fetch(HERE + path, { method, headers: { 'X-AV': '1', 'Content-Type': type, cookie }, body: body && type === 'application/json' ? JSON.stringify(body) : body });
  if (r.headers.get('set-cookie')) cookie = r.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ');
  return r;
}
async function appears(path, ms) {
  for (const end = Date.now() + ms; Date.now() < end; await nap(1000)) if ((await api('GET', path)).ok) return true;
  return false;
}

async function main() {
  const { readFileSync } = await import('node:fs');
  await api('POST', '/api/setup', { username: 'demo', password: 'demo-pass-12345' });
  await api('POST', '/api/files/mkdir', { path: '/Trip' });
  for (const n of ['small.jpg', 'photo.jpg', 'clip.webm']) await api('PUT', '/api/files/content?overwrite=1&path=/Trip/' + n, readFileSync('media/' + n), 'application/octet-stream');
  await api('PUT', '/api/files/content?overwrite=1&path=/Trip/notes.txt', 'hello from the test', 'text/plain');

  sh('logcat -c; logcat -b crash -c');
  sh(`am start -W -n ${APP}/.MainActivity`);

  console.log('\n# Connect');
  check('a new app asks for the server', !!(await find('connect', 25000)));
  await press('server');
  sh('input text not-a-server.invalid');
  await press('connect');
  const wrong = await find('error', 45000);
  check('a wrong address says so', !!wrong && /reach|address/i.test(wrong.text), wrong?.text);
  shot('connect');
  await press('server');
  sh('input keycombination 113 29; input keyevent DEL'); // Ctrl+A
  sh(`input text ${PHONE}`);
  await press('connect');
  check('it opens the web app', await attach());
  check('sign-in page', await until("!!document.getElementById('password')", 20000));
  shot('sign-in');
  // the daily look for a newer app offers it by itself; answer it, or it takes the first Back
  if (await find('A newer app is out', 12000)) { shot('offers-update'); await press('Not now', false); }
  // typed with a finger and the keyboard, as people do
  const type = async (id, text) => {
    const at = await js(`const b=document.getElementById('${id}').getBoundingClientRect(),d=devicePixelRatio;return[(b.x+b.width/2)*d,(b.y+b.height/2)*d]`);
    const v = ui().find((n) => n.cls === 'WebView');
    sh(`input tap ${at[0]} ${at[1] + (v ? v.y - v.h / 2 : 0)}`);
    await nap(1500);
    sh('input text ' + text);
  };
  await type('username', 'demo');
  await type('password', 'demo-pass-12345');
  check('typed into the page', await js("return document.getElementById('username').value==='demo'&&document.getElementById('password').value.length===15"));
  shot('typed');
  sh('input keyevent ENTER');
  await nap(2500);
  await attach();
  check('signed in', await until(isOpen('tabbar'), 20000));
  await nap(3000);
  shot('home');

  console.log('\n# Pages');
  const pages = ['home', 'files/', 'files/Trip', 'starred', 'photos', 'photos/albums', 'photos/map', 'shared', 'activity', 'trash', 'storage',
    ...['overview', 'connect', 'users', 'backups', 'outside', 'look'].map((x) => 'server/' + x), ...['look', 'files', 'security', 'alerts'].map((x) => 'settings/' + x)];
  for (const p of pages) {
    const before = pageErrors.length;
    await js(`location.hash='#/${p}'`);
    await nap(1100);
    const r = await js(`const s=[...document.querySelectorAll('main > section, #content > section')].filter(e=>e.offsetHeight>0&&getComputedStyle(e).visibility!=='hidden');
      return {hash:location.hash,seen:document.getElementById('content').innerText.trim().length,wide:document.documentElement.scrollWidth-innerWidth}`);
    check('page ' + p, r.seen > 20 && r.wide <= 0 && pageErrors.length === before, JSON.stringify(r) + pageErrors.slice(before).join());
    if (['files/Trip', 'photos', 'photos/map', 'shared', 'activity', 'storage', 'server/overview', 'settings/look'].includes(p)) { await nap(2500); shot('page-' + p.replace('/', '-')); }
  }

  console.log('\n# Panels and the Back button');
  const width = `Math.round((document.querySelector('.v-fly')||document.querySelector('.v-stage>img')).getBoundingClientRect().width)`;
  await js("location.hash='#/files/Trip'");
  await nap(1500);
  for (const f of ['small.jpg', 'photo.jpg', 'clip.webm']) {
    const sel = `[data-path="/Trip/${f}"] .thumb`;
    if (f !== 'clip.webm') await js(`window.ws_=[];const f=()=>{try{const e=document.querySelector('.v-fly')||document.querySelector('.v-stage>img');if(e&&getComputedStyle(e).visibility!=='hidden')ws_.push(${width})}catch{}if(ws_.length<400)requestAnimationFrame(f)};f()`);
    await tap(sel);
    check(f + ' opens', await until(isOpen('viewer')));
    await nap(1200);
    if (f !== 'clip.webm') {
      const w = await js('return ws_'), end = w.at(-1), over = Math.max(...w) - Math.max(end, w[0]);
      check(f + ' opens straight to its size', over <= 3, `from ${w[0]} to ${end}, but ${over} px too big on the way`);
    }
    shot('viewer-' + f);
    await tap('#v-versions');
    check('  a dialog opens over it', await until("!!document.querySelector('dialog[open]')"));
    if (f === 'clip.webm') shot('dialog-over-video');
    await nap(500);
    await back();
    check('  Back closes only the dialog', await until(`!document.querySelector('dialog[open]')&&${isOpen('viewer')}`), JSON.stringify(await js(`return [!!document.querySelector('dialog[open]'),${isOpen('viewer')},location.hash]`)));
    await back();
    check('  Back closes the picture, not the page', await until(`!${isOpen('viewer')}&&location.hash.includes('Trip')`));
  }
  await tap('#tab-more');
  check('More opens', await until("/Phone backup/.test(document.body.innerText)&&/On this phone/.test(document.body.innerText)"));
  shot('more');
  await back();
  check('Back closes More', await until("location.hash.includes('Trip')&&![...document.querySelectorAll('.menu')].some(m=>m.getClientRects().length&&getComputedStyle(m).visibility!=='hidden')"));
  await js("location.hash='#/photos'");
  await nap(700);
  await back();
  check('Back goes to the page before', await until("location.hash.includes('Trip')"));

  console.log('\n# Keep on this phone');
  await js("AeroVaultApp.keepOffline('/Trip/notes.txt','notes.txt')");
  await js('AeroVaultApp.openOffline()');
  check('On this phone opens', !!(await find('On this phone')));
  check('the file is listed', !!(await find('notes.txt')));
  let state = null;
  for (let i = 0; i < 25 && !(state = ui().find((n) => /19 B/.test(n.text))); i++) await nap(1000);
  check('and downloaded', !!state, ui().map((n) => n.text).filter(Boolean).join(' | '));
  shot('on-this-phone');
  await press('Update now', false);
  const row = await find('notes.txt');
  if (row) sh(`input swipe ${row.x} ${row.y} ${row.x} ${row.y} 900`); // long press
  check('long press asks to remove', !!(await find(/Remove it from this phone/)));
  shot('remove-dialog');
  await press('Remove', false);
  check('and it is gone', !!(await find(/Nothing kept/, 15000)), ui().map((n) => n.text).filter(Boolean).join(' | '));
  shot('removed');
  await back();

  console.log('\n# Photo backup');
  adb('push', 'media/photo.jpg', '/sdcard/DCIM/Camera/IMG_7001.jpg');
  sh('content call --uri content://media --method scan_volume --arg external_primary');
  await js('AeroVaultApp.openBackup()');
  check('Photo backup opens', !!(await find('enabled')));
  shot('backup');
  await press('enabled');
  for (let i = 0; i < 6; i++) { // Android's own questions
    const n = ui().find((x) => /permission_allow_(all_)?button|permission_allow_foreground|permission_allow_one/.test(x.id) || /^(Allow all|Allow)$/.test(x.text));
    if (n) { sh(`input tap ${n.x} ${n.y}`); await nap(900); } else if (await find('Which photos?', 600)) break;
  }
  check('it asks which photos', !!(await find('Which photos?')));
  shot('which-photos');
  await press('All of them', false);
  check('the switch stays on', !!ui().find((n) => n.id === 'enabled' && n.checked));
  const day = new Date(), year = day.getFullYear();
  let up = '';
  for (let i = 0; i < 45 && !up; i++) {
    for (const y of [year, year + 1, year - 1]) for (let m = 1; m <= 12 && !up; m++) {
      if (i % 5 && m !== day.getUTCMonth() + 1) continue;
      const p = `/Camera/${y}/${String(m).padStart(2, '0')}/IMG_7001.jpg`;
      if ((await api('GET', '/api/size?path=' + p)).ok) up = p;
    }
    if (!up) await nap(1000);
  }
  check('the photo arrives on AeroVault', !!up, 'status: ' + sh(`run-as ${APP} cat shared_prefs/aerovault.xml`).match(/name="status">[^<]*/) + '\n' + sh(`dumpsys jobscheduler ${APP} | grep -E "JOB |constraints|Satisfied|Unsatisfied|Ready|Pending|Running|standby|bucket" | head -60; logcat -d | grep -E "WM-|Backup" | tail -30`));
  for (const [b, want] of [['albums', 'Photo folders to back up'], ['tree_add', null], ['update', null], ['change', 'Connect to your AeroVault']]) {
    if (!(await press(b))) continue;
    if (b === 'tree_add') check('Add a folder opens Android\'s picker', await (async () => { for (let i = 0; i < 20; i++) { if (/documentsui/.test(top())) return true; await nap(400); } return false; })(), top());
    else if (b === 'update') await update();
    else check(b + ' opens', !!(await find(want)));
    shot('backup-' + b);
    if (b !== 'update') await back();
    if (/documentsui/.test(top())) await back();
  }
  check('still on Photo backup', /BackupActivity/.test(top()), top());
  await back();

  console.log('\n# Check for app update, in Settings');
  await js("location.hash='#/settings/look'");
  await nap(900);
  check('the link is there', await js("const a=[...document.querySelectorAll('#set-about a')].find(x=>/app update/.test(x.textContent));if(a)a.click();return !!a"));
  await update();

  console.log('\n# Share to AeroVault');
  sh(`am start -a android.intent.action.SEND -t text/plain --es android.intent.extra.TEXT hello-from-another-app -n ${APP}/.ShareActivity`);
  check('it asks for the folder', !!(await find('Upload to AeroVault')));
  shot('share');
  await press('Upload', false);
  let got = false;
  for (let i = 0; i < 30 && !got; i++) { got = /Shared text/.test(await (await api('GET', '/api/files?path=' + encodeURIComponent('/From phone'))).text()); if (!got) await nap(1000); }
  check('and it arrives', got);

  console.log('\n# No connection');
  sh(`am start -W -n ${APP}/.MainActivity`);
  await attach();
  await usage();
  sh('cmd connectivity airplane-mode enable');
  await nap(5000);
  await js('location.reload()').catch(() => {});
  check('it says so and offers the kept files', !!(await find('Files on this phone', 25000)));
  shot('no-connection');
  sh('cmd connectivity airplane-mode disable');
  await nap(6000);
  await press('Try again', false);
  check('Try again brings it back', (await attach()) && (await until(isOpen('tabbar'), 20000)));

  const c = crashed();
  check('no crash', !c, c);
  check('no errors in the page', !pageErrors.length, pageErrors.join('\n'));
}

// Whatever GitHub answers, the button has to say something.
async function update() {
  const n = await find(/^(A newer app is out|You have the newest app|No update|Could not check)$/, 40000);
  check('Check for update answers: ' + (n?.text || 'nothing'), !!n && n.text !== 'Could not check');
  shot('update');
  if (n?.text !== 'A newer app is out') { await press('OK', false); return; }
  if (update.done) { await press('Not now', false); return; }
  update.done = true;
  await press('Update', false);
  let who = '';
  for (let i = 0; i < 90 && !/packageinstaller|settings/i.test(who); i++) { await nap(1000); who = top(); }
  check('it downloads and hands it to Android to install', /packageinstaller|settings/i.test(who), who + ' ' + ui().map((x) => x.text).join('|'));
  await nap(1500);
  shot('installer');
  for (let i = 0; i < 4 && !top().startsWith(APP); i++) await back();
}

// memory and CPU of the app: its own process and the page's
async function usage() {
  console.log('\n# Memory and CPU');
  const cores = +sh('nproc'), tick = +sh('getconf CLK_TCK') || 100;
  const pids = () => sh('ps -A -o PID,NAME').split('\n').map((l) => l.trim().split(/\s+/)).filter(([, n]) => n === APP || /webview.*sandboxed_process|sandboxed_process.*webview/i.test(n || ''));
  const cpu = (p) => p.reduce((s, [id]) => { const f = sh(`cat /proc/${id}/stat`).split(')').pop().trim().split(' '); return s + +f[11] + +f[12]; }, 0) / tick;
  const mem = (p) => p.reduce((s, [id]) => s + +((sh('dumpsys meminfo ' + id).match(/TOTAL PSS:\s+(\d+)/) || sh('dumpsys meminfo ' + id).match(/TOTAL\s+(\d+)/) || [])[1] || 0), 0) / 1024;
  const measure = async (name, job) => {
    const p = pids(), c = cpu(p), t = Date.now();
    await job();
    const used = (cpu(p) - c) / ((Date.now() - t) / 1000) * 100;
    console.log(`${name.padEnd(34)} ${mem(p).toFixed(0).padStart(5)} MB  ${used.toFixed(1).padStart(6)} % of one core (${cores} in the emulator)`);
  };
  await js("location.hash='#/home'");
  await nap(8000);
  await measure('open, nobody touching it', () => nap(10000));
  await measure('clicking through pages', async () => { for (const p of ['files/', 'photos', 'starred', 'files/Trip', 'home', 'storage']) { await js(`location.hash='#/${p}'`); await nap(1300); } });
  await js("location.hash='#/files/Trip'");
  await nap(1000);
  await measure('opening and closing a photo', async () => { for (let i = 0; i < 4; i++) { await tap('[data-path="/Trip/photo.jpg"] .thumb'); await nap(500); await tap('#v-close'); await nap(300); } });
  sh('input keyevent HOME');
  await nap(3000);
  await measure('in the background', () => nap(10000));
  sh(`am start -W -n ${APP}/.MainActivity`);
  await nap(1500);
  await attach();
}

try { await main(); } catch (e) { check('the test ran to its end', false, e.stack); shot('stopped-here'); console.log(crashed()); }
console.log(failed ? `\n${failed} failed` : '\nall good');
process.exit(failed ? 1 : 0);
