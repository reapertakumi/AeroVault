(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const SPRITE = '/assets/icons.svg';
  const PARALLEL = 3; // concurrent chunk requests per file
  const SMALL_FILE = 16 << 20; // files up to this size go in one request

  let me = null;
  let view = 'files';
  let cwd = '/';
  let entries = [];
  let shown = []; // entries in display order
  const selected = new Set(); // full paths
  let mode = localStorage.getItem('av.mode') || 'grid';
  let sortBy = localStorage.getItem('av.sort') || 'name';
  // Each folder remembers its own grid/list and sort order (on this device);
  // folders never changed use the last choice.
  let folderViews = {};
  try { folderViews = JSON.parse(localStorage.getItem('av.views') || '{}') || {}; } catch { folderViews = {}; }
  function viewFor(p) {
    const v = folderViews[p];
    mode = (v && v.m) || localStorage.getItem('av.mode') || 'grid';
    sortBy = (v && v.s) || localStorage.getItem('av.sort') || 'name';
  }
  function rememberView() {
    localStorage.setItem('av.mode', mode);
    localStorage.setItem('av.sort', sortBy);
    delete folderViews[cwd];
    folderViews[cwd] = { m: mode, s: sortBy };
    const keys = Object.keys(folderViews);
    for (const k of keys.slice(0, Math.max(0, keys.length - 500))) delete folderViews[k]; // keep the newest 500
    try { localStorage.setItem('av.views', JSON.stringify(folderViews)); } catch { /* full */ }
  }

  // ---------- helpers ----------
  function el(tag, attrs = {}, ...kids) {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === 'class') e.className = v;
      else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
      else e.setAttribute(k, v === true ? '' : v);
    }
    for (const k of kids) if (k != null && k !== false) e.append(k);
    return e;
  }
  const NS = 'http://www.w3.org/2000/svg';
  function svgUse(id, cls) {
    const s = document.createElementNS(NS, 'svg');
    s.setAttribute('class', 'ic' + (cls ? ' ' + cls : ''));
    const u = document.createElementNS(NS, 'use');
    u.setAttribute('href', SPRITE + '#' + id);
    s.append(u);
    return s;
  }
  const icon = (name, cls) => svgUse('i-' + name, cls); // Lucide line icon

  const join = (dir, name) => (dir === '/' ? '' : dir) + '/' + name;
  const parent = (p) => p.slice(0, p.lastIndexOf('/')) || '/';
  const base = (p) => p.slice(p.lastIndexOf('/') + 1);
  const q = encodeURIComponent;
  const ext = (name) => { const i = name.lastIndexOf('.'); return i > 0 ? name.slice(i + 1).toLowerCase() : ''; };
  const filesHash = (p) => '#/files' + p.split('/').map(q).join('/');
  const contentURL = (p, dl) => '/api/files/content?' + (dl ? 'download=1&' : '') + 'path=' + q(p);
  // f: {mtime, size}. The size is in there because a replaced photo can keep its date.
  const thumbURL = (p, f, preview) => `/api/thumb?path=${q(p)}&v=${f.mtime}-${f.size || 0}${preview ? '&s=preview' : ''}`;

  function fmtSize(n) {
    if (!n) return '0 B';
    const u = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.min(Math.floor(Math.log(n) / Math.log(1024)), u.length - 1);
    return (n / 1024 ** i).toFixed(i ? 1 : 0) + ' ' + u[i];
  }
  const dateFmt = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
  const dateTimeFmt = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
  const monthFmt = new Intl.DateTimeFormat(undefined, { month: 'long', year: 'numeric' });
  function fmtDate(s) {
    if (!s) return '—';
    const d = new Date(s * 1000);
    const diff = (Date.now() - d) / 1000;
    if (diff < 60) return 'just now';
    if (diff < 3600) return Math.floor(diff / 60) + ' min ago';
    if (diff < 86400) return Math.floor(diff / 3600) + ' h ago';
    return dateFmt.format(d);
  }

  // ---------- file kinds & icons ----------
  const KIND = {
    image: ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'avif', 'heic', 'heif'],
    video: ['mp4', 'm4v', 'mov', 'webm', 'mkv', 'ogv', '3gp'],
    audio: ['mp3', 'm4a', 'aac', 'flac', 'wav', 'ogg', 'opus'],
    text: ['txt', 'text', 'md', 'markdown', 'log', 'tsv', 'lua', 'swift', 'vue', 'svelte', 'bat', 'ps1', 'makefile', 'json', 'csv', 'xml', 'yaml', 'yml', 'toml', 'ini', 'conf', 'cfg', 'env', 'sh', 'bash',
      'js', 'mjs', 'ts', 'tsx', 'jsx', 'go', 'py', 'rb', 'rs', 'java', 'kt', 'c', 'h', 'cpp', 'hpp', 'cs', 'php',
      'css', 'scss', 'html', 'htm', 'sql', 'srt', 'vtt', 'gitignore', 'dockerfile'],
    pdf: ['pdf'],
  };
  const kindOf = (name) => { const e = ext(name); for (const k in KIND) if (KIND[k].includes(e)) return k; return ''; };
  const THUMBABLE = ['jpg', 'jpeg', 'png', 'gif', 'webp'];
  const BROWSER_IMG = ['jpg', 'jpeg', 'png', 'gif', 'webp', 'avif', 'bmp'];

  // line icons, one set for the whole app
  const FILE_ICON = {
    image: ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'avif', 'heic', 'heif', 'tif', 'tiff', 'ico', 'raw', 'dng', 'cr2', 'nef', 'arw', 'svg'],
    film: ['mp4', 'm4v', 'mov', 'webm', 'mkv', 'ogv', '3gp', 'avi', 'wmv', 'flv'],
    music: ['mp3', 'm4a', 'aac', 'flac', 'wav', 'ogg', 'opus', 'wma', 'aiff'],
    archive: ['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'zst', 'xz', 'bz2', 'iso', 'img'],
    table: ['xls', 'xlsx', 'ods', 'csv', 'tsv', 'numbers', 'db', 'sqlite', 'sqlite3', 'sql'],
    monitor: ['ppt', 'pptx', 'odp', 'key'],
    code: ['js', 'mjs', 'cjs', 'jsx', 'ts', 'tsx', 'py', 'go', 'html', 'htm', 'css', 'scss', 'sass', 'less', 'json', 'xml', 'yaml', 'yml', 'toml',
      'rb', 'rs', 'java', 'kt', 'c', 'h', 'cpp', 'hpp', 'cs', 'php', 'lua', 'swift', 'vue', 'svelte'],
    terminal: ['sh', 'bash', 'zsh', 'ps1', 'bat', 'cmd'], type: ['ttf', 'otf', 'woff', 'woff2'],
    lock: ['lock'], 'key-round': ['pem', 'crt', 'cer', 'pub', 'kdbx'],
    package: ['exe', 'msi', 'dmg', 'pkg', 'deb', 'rpm', 'appimage', 'obj', 'stl', 'fbx', 'glb', 'gltf', 'blend', '3mf'],
    settings: ['ini', 'conf', 'cfg', 'env', 'config'], smartphone: ['apk', 'aab'],
  };
  const EXT_ICON = {};
  for (const [ic, list] of Object.entries(FILE_ICON)) for (const e of list) EXT_ICON[e] = ic;
  const FOLDER_ICON = [
    [/^(photos?|pictures?|images?|camera|dcim|screenshots?|wallpapers?|foto)$/i, 'images'],
    [/^(videos?|movies?|films?|clips?|recordings?)$/i, 'film'],
    [/^(music|audio|songs?|podcasts?|sounds?)$/i, 'music'],
    [/^(documents?|docs?|papers?|notes?|books?)$/i, 'file-text'],
    [/^(downloads?)$/i, 'download'],
    [/^(desktop)$/i, 'monitor'],
    [/^(backups?|archives?|old)$/i, 'archive'],
    [/^(shared?|public|family)$/i, 'users'],
    [/^(projects?|code|src|dev|repos?)$/i, 'code'],
    [/^(holidays?|vacations?|travel|trips?)$/i, 'plane'],
  ];
  // Folder colours and icons the user can choose ("Color & icon…"), after Crumbs.
  const FOLDER_COLORS = ['', '#8e8e93', '#e5484d', '#f76b15', '#f5b400', '#30a46c', '#12a594', '#3e63dd', '#8e4ec6', '#d6409f', '#a07553'];
  const FOLDER_ICONS = ['', 'image', 'film', 'music', 'file-text', 'code', 'briefcase', 'archive', 'heart', 'star', 'book-open',
    'gamepad-2', 'camera', 'graduation-cap', 'plane', 'house', 'wallet', 'lock', 'package', 'car', 'dumbbell', 'utensils',
    'gift', 'globe', 'users', 'cloud', 'download', 'monitor'];
  function folderIcon(color, ic) {
    const s = icon(ic || 'folder', 'dir-ic');
    if (color) s.style.setProperty('--tint', color);
    return s;
  }
  function iconFor(name, isDir, f) {
    if (!isDir) return icon(EXT_ICON[ext(name)] || 'file-text');
    const known = FOLDER_ICON.find(([re]) => re.test(name));
    return folderIcon(f && f.color, (f && f.icon) || (known && known[1]));
  }
  // The card of a folder, the same everywhere: icon, name and what is in it.
  const itemCount = (n) => `${n.toLocaleString()} item${n === 1 ? '' : 's'}`;
  function folderCard(f, sub, extra) {
    const ic = el('span', { class: 'f-ic' }, iconFor(f.name, f.isDir, f));
    if (f.color) ic.style.setProperty('--tint', f.color);
    if (!f.isDir) addPreview(ic, f, f.path);
    const dots = (f.tags || []).map(tagById).filter(Boolean).slice(0, 3).map((t) => {
      const d = el('span', { class: 'dot', title: t.name });
      if (t.color) d.style.setProperty('--tc', t.color);
      return d;
    });
    return el('div', { class: 'folder' }, extra, ic,
      el('div', { class: 'grow' }, el('div', { class: 'name', title: f.name }, f.name), el('div', { class: 'meta' }, sub)),
      ...dots, el('button', { class: 'icon-btn more', title: 'More' }, icon('ellipsis-vertical')));
  }

  // ---------- coming and going ----------
  const calm = matchMedia('(prefers-reduced-motion: reduce)');
  // reveal shows or hides a floating panel; .closing plays its way out first
  function reveal(node, on) {
    const shown = !node.classList.contains('hidden') && !node.classList.contains('closing');
    if (on === shown) return;
    clearTimeout(node._leave);
    node.classList.remove('closing');
    if (on || calm.matches) { node.classList.toggle('hidden', !on); return; }
    node.classList.add('closing');
    node._leave = setTimeout(() => { node.classList.add('hidden'); node.classList.remove('closing'); }, 190);
  }
  const isOpen = (node) => !node.classList.contains('hidden') && !node.classList.contains('closing');
  document.addEventListener('touchstart', () => {}, { passive: true }); // iPhones only show :active with a listener

  // ---------- toasts / api / modal ----------
  // action: { label, run } adds a button, e.g. Undo after a delete
  function toast(msg, isErr, action) {
    const t = el('div', { class: 'toast' + (isErr ? ' err' : '') }, icon(isErr ? 'info' : 'check'), el('span', {}, msg));
    if (action) t.append(el('button', { class: 't-act', onclick: () => { t.remove(); action.run(); } }, action.label));
    for (const o of $('toasts').children) if (!action && o.textContent === msg) o.remove();
    $('toasts').append(t);
    setTimeout(() => { t.classList.add('closing'); setTimeout(() => t.remove(), 190); }, action ? 8000 : isErr ? 5000 : 3000);
  }

  async function api(method, url, body) {
    const opts = { method, headers: { 'X-AV': '1' } };
    if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    const r = await fetch(url, opts);
    if (r.status === 401) { location.href = '/login'; throw new Error('not logged in'); }
    const data = r.status === 204 ? {} : await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(data.error || r.statusText);
    return data;
  }

  // An error nobody handled still says something. Cancelled requests and
  // interrupted videos are not errors.
  window.addEventListener('unhandledrejection', (e) => {
    const r = e.reason;
    if (!r || r instanceof DOMException || r.message === 'not logged in') return;
    toast(r instanceof TypeError && /fetch|network|load failed/i.test(r.message) ? 'AeroVault can’t be reached right now.' : r.message || 'Something went wrong', true);
  });

  // fields: [{id, label, type, value, options}] -> resolves to values or null
  function modal({ title, text = '', fields = [], ok = 'OK', danger = false }) {
    const d = $('modal');
    $('modal-title').textContent = title;
    $('modal-text').textContent = text;
    $('modal-fields').replaceChildren(...fields.map((f) => {
      let input;
      if (f.type === 'select') {
        input = el('select', { id: 'mf-' + f.id }, ...f.options.map(([v, l]) => el('option', { value: v, selected: v === f.value }, l)));
      } else {
        input = el('input', { id: 'mf-' + f.id, type: f.type || 'text', value: f.value ?? '', autocomplete: 'off', min: f.type === 'number' ? '0' : null });
      }
      return el('label', { class: 'field' }, el('span', {}, f.label), input);
    }));
    $('modal-ok').textContent = ok;
    $('modal-ok').className = 'btn ' + (danger ? 'danger' : 'primary');
    d.returnValue = '';
    // Enter in a field means OK (the form's first button is Cancel)
    for (const inp of $('modal-fields').querySelectorAll('input')) {
      inp.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); d.close('ok'); } });
    }
    d.showModal();
    const first = $('modal-fields').querySelector('input');
    if (first) {
      first.focus();
      if (first.type === 'text') { const dot = first.value.lastIndexOf('.'); first.setSelectionRange(0, dot > 0 ? dot : first.value.length); }
    } else $('modal-ok').focus();
    return new Promise((resolve) => {
      d.addEventListener('close', () => {
        if (d.returnValue !== 'ok') return resolve(null);
        const out = {};
        for (const f of fields) out[f.id] = $('mf-' + f.id).value;
        resolve(out);
      }, { once: true });
    });
  }

  // ---------- context menu ----------
  let menuAnchor = null; // the button that opened the menu: clicking it again closes it
  // On phones the menu is a sheet from the bottom, over a dimmed page.
  const sheet = matchMedia('(max-width: 760px)');
  const setAnchor = (a) => {
    menuAnchor = a || null;
    for (const id of ['tab-more', 'tab-add']) $(id).classList.toggle('on', a === $(id));
  };
  // dlg: a dialog the menu belongs to; under: the box it hangs from
  function openMenu(x, y, items, anchor, dlg, under) {
    const m = $('menu'), host = dlg || document.body;
    if (m.parentElement !== host) { m.classList.add('hidden'); host.append($('shade'), m); } // only what is in an open dialog can be clicked
    m.classList.toggle('pick', !!under);
    m.style.minWidth = under ? Math.max(170, under.width) + 'px' : '';
    setAnchor(anchor);
    m.replaceChildren(...items.filter(Boolean).map((it) => it === '-' ? el('hr') :
      el('button', { class: it.danger ? 'danger' : '', onclick: () => { closeMenu(); it.run(); } }, it.icon ? icon(it.icon) : el('i', { class: 'ic' }), it.label)));
    for (const b of m.querySelectorAll('button')) b.type = 'button';
    m.scrollTop = 0;
    reveal(m, true);
    reveal($('shade'), true);
    m.style.touchAction = sheet.matches && m.scrollHeight <= m.clientHeight ? 'none' : ''; // a swipe on it must not move the page
    if (sheet.matches) return;
    const w = m.offsetWidth, h = m.offsetHeight; // not the rect: the menu is still growing
    if (under && y + h > innerHeight - 8 && under.top - h - 6 > 8) y = under.top - h - 6; // more room above
    m.style.left = Math.max(8, Math.min(x, innerWidth - w - 8)) + 'px';
    m.style.top = Math.max(8, Math.min(y, innerHeight - h - 8)) + 'px';
  }
  const menuOpen = () => isOpen($('menu'));
  const closeMenu = () => { reveal($('menu'), false); reveal($('shade'), false); setAnchor(null); };
  function menuFrom(btn, items) {
    if (menuOpen() && menuAnchor === btn) return closeMenu();
    const r = btn.getBoundingClientRect();
    openMenu(r.left, r.bottom + 6, items, btn);
  }
  // Every <select> opens this same menu instead of the browser's own list.
  // The <select> stays underneath: it holds the value and tells of changes.
  function choose(sel, byKey) {
    const anchor = sel.closest('.chip, #sort-seg') || sel, m = $('menu');
    if (menuOpen() && menuAnchor === anchor) return closeMenu();
    const items = [...sel.options].map((o) => ({ icon: o.selected ? 'check' : '', label: o.textContent, run: () => {
      sel.focus({ preventScroll: true });
      if (sel.value === o.value) return;
      sel.value = o.value;
      sel.dispatchEvent(new Event('input', { bubbles: true }));
      sel.dispatchEvent(new Event('change', { bubbles: true }));
    } }));
    const r = anchor.getBoundingClientRect();
    openMenu(r.left, r.bottom + 6, items, anchor, sel.closest('dialog'), r);
    const on = m.children[sel.selectedIndex];
    if (on) { on.classList.add('on'); on.scrollIntoView({ block: 'nearest' }); if (byKey) on.focus(); }
  }
  const selectAt = (t) => {
    if (!t.closest || t.closest('#menu')) return null;
    const box = t.closest('select, .chip, #sort-seg'), s = box && (box.tagName === 'SELECT' ? box : box.querySelector('select'));
    return s && !s.disabled ? s : null;
  };
  let selTap = null;
  document.addEventListener('mousedown', (e) => { const s = !e.button && selectAt(e.target); if (s) { e.preventDefault(); choose(s); } });
  document.addEventListener('touchstart', (e) => { const t = e.touches[0]; selTap = e.touches.length === 1 && selectAt(e.target) ? [t.clientX, t.clientY] : null; }, { passive: true });
  document.addEventListener('touchend', (e) => {
    const t = e.changedTouches[0];
    if (!selTap || Math.hypot(t.clientX - selTap[0], t.clientY - selTap[1]) > 10) return;
    selTap = null;
    if (e.cancelable) e.preventDefault(); // no mouse events after it, and no list from the phone
    choose(selectAt(e.target));
  }, { passive: false });
  document.addEventListener('click', (e) => { if (e.target.tagName !== 'SELECT' && selectAt(e.target)) e.preventDefault(); });
  document.addEventListener('keydown', (e) => {
    if (e.target.tagName === 'SELECT' && [' ', 'Enter', 'ArrowDown', 'ArrowUp'].includes(e.key)) { e.preventDefault(); e.stopPropagation(); choose(e.target, true); return; }
    if (!$('menu').contains(e.target) || !['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return;
    e.preventDefault(); e.stopPropagation();
    const b = [...$('menu').querySelectorAll('button')], i = b.indexOf(e.target);
    b[{ ArrowDown: (i + 1) % b.length, ArrowUp: (i + b.length - 1) % b.length, Home: 0, End: b.length - 1 }[e.key]].focus();
  }, true);

  // A sheet stays until you tap outside it: swiping, scrolling or the address
  // bar sliding away leave it open.
  let shadeAt = null; // browsers swallow the click of a tap right after a swipe, so watch the finger
  $('shade').onpointerdown = (e) => { shadeAt = e.isPrimary ? [e.clientX, e.clientY] : null; };
  $('shade').onpointerup = (e) => { if (shadeAt && Math.hypot(e.clientX - shadeAt[0], e.clientY - shadeAt[1]) < 10) closeMenu(); shadeAt = null; };
  $('shade').onclick = closeMenu;
  $('tabbar').addEventListener('click', (e) => { if (!(menuAnchor && menuAnchor.contains(e.target))) closeMenu(); }, true);
  // With a mouse any press or scroll outside closes the menu (capture: nothing can swallow it)
  document.addEventListener('pointerdown', (e) => {
    if (sheet.matches || $('menu').contains(e.target) || (menuAnchor && menuAnchor.contains(e.target))) return;
    closeMenu();
  }, true);
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && menuOpen()) { const a = menuAnchor; closeMenu(); e.preventDefault(); e.stopPropagation(); const s = a && (a.matches('select') ? a : a.querySelector('select')); if (s) s.focus(); } }, true);
  $('menu').addEventListener('contextmenu', (e) => e.preventDefault());
  addEventListener('blur', () => { if (!sheet.matches) closeMenu(); });
  addEventListener('scroll', (e) => { if (!sheet.matches && e.target !== $('menu')) closeMenu(); }, true);
  addEventListener('resize', () => { if (!sheet.matches) closeMenu(); });

  // ---------- session ----------
  let meInfo = {};
  async function loadMe() {
    const d = await api('GET', '/api/me');
    meInfo = d;
    me = d.user;
    if (d.prefs && Object.keys(d.prefs).length) window.avTheme.apply(d.prefs);
    $('whoami').textContent = me.username;
    $('avatar').textContent = me.username.slice(0, 1);
    $('role').textContent = me.isAdmin ? 'Admin' : 'Member';
    const used = d.usedBytes || 0;
    $('usage').textContent = fmtSize(used);
    $('usage-of').textContent = me.quotaBytes ? `used of ${fmtSize(me.quotaBytes)}` : 'used';
    refreshTrashCount();
    if (d.failedLogins && !sessionStorage.getItem('av.failedSeen')) {
      sessionStorage.setItem('av.failedSeen', '1');
      toast(`${d.failedLogins} failed sign-in attempt${d.failedLogins === 1 ? '' : 's'} since your last visit`, true, { label: 'See', run: showHistory });
    }
    usageBar(me.quotaBytes ? (used / me.quotaBytes) * 100 : null);
  }
  function usageBar(pct) {
    $('usage-bar').parentNode.classList.toggle('hidden', pct == null);
    $('usage-bar').style.width = Math.min(100, pct || 0) + '%';
    $('usage-bar').classList.toggle('full', pct > 90);
  }

  async function signOut() { await api('POST', '/api/logout'); location.href = '/login'; }
  $('btn-logout').onclick = signOut;
  $('btn-password').onclick = async () => {
    const v = await modal({ title: 'Change password', fields: [
      { id: 'cur', label: 'Current password', type: 'password' },
      { id: 'n1', label: 'New password (min 8 characters)', type: 'password' },
      { id: 'n2', label: 'Repeat new password', type: 'password' }], ok: 'Change password' });
    if (!v) return;
    if (v.n1 !== v.n2) return toast('Passwords do not match', true);
    try { await api('POST', '/api/me/password', { current: v.cur, new: v.n1 }); toast('Password changed'); }
    catch (e) { toast(e.message, true); }
  };

  // ---------- routing ----------
  const VIEWS = ['home', 'files', 'search', 'photos', 'shared', 'tags', 'trash', 'activity', 'storage', 'admin', 'settings'];
  let routed = '';
  function route() {
    const h = location.hash || '#/home';
    closeMenu();
    closeViewer(); // Back in the browser
    if (studio) studio.close(true);
    if (h !== routed && !h.startsWith('#/files') && selected.size) { selected.clear(); refreshSel(); }
    routed = h;
    if (h.startsWith('#/files')) {
      const p = h.slice(7).split('/').map((s) => { try { return decodeURIComponent(s); } catch { return s; } }).join('/');
      const next = p.replace(/\/+$/, '') || '/';
      if (next !== cwd || view !== 'files') selected.clear();
      if (next !== cwd || view !== 'files') viewFor(next);
      const moved = next !== cwd;
      cwd = next;
      go('files', loadFiles, { moved });
    } else if (h === '#/home') go('home', loadHome);
    else if (h === '#/photos') photoTab('timeline', loadPhotos);
    else if (h === '#/photos/albums') photoTab('albums', loadAlbums);
    else if (h.startsWith('#/photos/albums/')) photoTab('album', () => loadAlbum(+h.slice(16)));
    else if (h === '#/photos/map') photoTab('map', loadMap);
    else if (h === '#/connect') location.replace('#/server/connect'); // old addresses
    else if (h === '#/admin') location.replace('#/server');
    else if (/^#\/server(\/|$)/.test(h)) go('admin', () => loadServer(h.slice(9)));
    else if (/^#\/settings(\/|$)/.test(h)) go('settings', () => loadSettings(h.slice(11)));
    else if (h === '#/trash') go('trash', loadTrash);
    else if (h === '#/storage') go('storage', loadStorage);
    else if (h === '#/activity') go('activity', () => loadActivity(true));
    else if (h === '#/shared') go('shared', loadShared);
    else if (h.startsWith('#/tags/')) go('tags', () => loadTagView(+h.slice(7)), { moved: tagViewID !== +h.slice(7) });
    else location.hash = '#/home';
  }
  // ---- changing page: what is there fades out, the next page loads out of
  // sight, and it comes in complete. A slow answer is not waited for longer
  // than a moment. Only the last of several quick clicks is shown.
  const FADE = 90, PATIENCE = 260;
  let shownView = '', turnSeq = 0;
  const nap = (ms) => new Promise((r) => setTimeout(r, ms));
  // out: what leaves; swap: puts the next in its place; same: it is the same
  // box with other contents, so it may only load once it is out of sight.
  async function turn({ out, swap, load, same }) {
    const seq = ++turnSeq;
    if (calm.matches) { const job = load(); swap(); return job; }
    if (out) out.classList.add('leaving');
    if (same) { await nap(FADE); if (seq !== turnSeq) return; }
    const job = Promise.resolve(load()).catch(() => {});
    await Promise.all([!same && out ? nap(FADE) : 0, Promise.race([job, nap(PATIENCE)])]);
    if (seq !== turnSeq) return;
    if (out) out.classList.remove('leaving');
    swap();
  }
  function display(v) {
    shownView = v;
    scrollTo(0, 0);
    document.body.dataset.view = v;
    for (const s of VIEWS) {
      $('view-' + s).classList.toggle('hidden', s !== v);
      $('view-' + s).classList.remove('leaving');
    }
  }
  // go opens a page. moved: another place on the same page (a folder, a tag);
  // onScreen: for what has to be measured, runs once the page is showing.
  function go(v, load, { moved, onScreen } = {}) {
    const here = view === v;
    view = v;
    markNav(v);
    $('search').value = '';
    updateSelbar();
    if (!here) turn({ out: shownView && $('view-' + shownView), load, swap: () => { display(v); if (onScreen) onScreen(); } });
    else if (moved && shownView === v) turn({ out: $('view-' + v), load, same: true, swap: () => scrollTo(0, 0) });
    else { load(); if (onScreen) onScreen(); }
  }
  function markNav(v) {
    document.querySelectorAll('#sidebar a[data-view], #tabbar a[data-view]').forEach((a) => a.classList.toggle('active', a.dataset.view === v));
    document.querySelectorAll('#nav-tags a').forEach((a) => a.classList.toggle('active', v === 'tags' && a.getAttribute('href') === location.hash));
  }
  addEventListener('hashchange', route);

  // The mark behind the chosen item (sidebar, tabs, segmented buttons) slides
  // to the next one. It watches the classes, so nothing else has to call it.
  function glide(box) {
    const g = el('i', { class: 'glider', 'aria-hidden': 'true' });
    box.classList.add('glides');
    box.prepend(g);
    let was = null, anim = null; // where the mark is: {on, x, y, w, h}
    const place = () => {
      const on = box.querySelector('a.active, a.on, button.on');
      if (!on || !on.offsetWidth) { g.style.opacity = 0; was = null; return; }
      const to = { on, x: on.offsetLeft, y: on.offsetTop, w: on.offsetWidth, h: on.offsetHeight };
      const same = was && was.x === to.x && was.y === to.y && was.w === to.w && was.h === to.h;
      if (!same) {
        const slide = was && was.on !== on && !calm.matches;
        const now = slide && new DOMMatrix(getComputedStyle(g).transform); // mid-slide too
        const from = slide && `translate(${now.e}px, ${now.f}px) scale(${was.w * now.a / to.w}, ${was.h * now.d / to.h})`;
        g.style.width = to.w + 'px';
        g.style.height = to.h + 'px';
        g.style.transform = `translate(${to.x}px, ${to.y}px)`;
        if (slide) {
          if (anim) anim.cancel();
          anim = g.animate([{ transform: from }, { transform: g.style.transform }], { duration: 260, easing: 'cubic-bezier(.3, .8, .3, 1)' });
        } else if (anim) { anim.cancel(); anim = null; }
      }
      g.style.borderRadius = getComputedStyle(on).borderRadius;
      g.style.opacity = 1;
      was = to;
    };
    new MutationObserver(place).observe(box, { subtree: true, childList: true, attributes: true, attributeFilter: ['class'] });
    new ResizeObserver(place).observe(box);
  }
  document.querySelectorAll('.side-scroll, .tabs, .seg.toggle, .seg.wide').forEach(glide);

  const small = matchMedia('(max-width: 760px)');
  const searchHint = () => { $('search').placeholder = small.matches ? 'Search' : 'Search files, photos and text inside them'; };
  small.addEventListener('change', searchHint);
  searchHint();

  // a keyboard takes a good part of the height
  let tallest = innerHeight;
  addEventListener('resize', () => {
    if (innerHeight > tallest || !small.matches) tallest = innerHeight;
    document.body.classList.toggle('typing', small.matches && innerHeight < tallest * 0.75 && /^(INPUT|TEXTAREA)$/.test(document.activeElement.tagName));
  });

  // the top bar is clear over the picture and gets a ground once you scroll
  const onScroll = () => document.body.classList.toggle('scrolled', scrollY > 8);
  addEventListener('scroll', onScroll, { passive: true });
  onScroll();

  // Pages with tabs (Server, Settings): marks the tab, then loads its panel and
  // brings it in the way pages change.
  const pickTab = (want, allowed) => (allowed.includes(want) ? want : allowed[0]);
  function openTab(page, t, allowed, load) {
    const panels = [];
    $(page + '-tabs').querySelectorAll('a').forEach((a) => {
      a.classList.toggle('hidden', !allowed.includes(a.dataset.t));
      a.classList.toggle('on', a.dataset.t === t);
      panels.push($(`${page}-${a.dataset.t}`));
      if (a.dataset.t === t) a.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    });
    const next = $(`${page}-${t}`), old = panels.find((x) => !x.classList.contains('hidden'));
    const swap = () => { for (const x of panels) { x.classList.toggle('hidden', x !== next); x.classList.remove('leaving'); } };
    if (!old || old === next || !old.offsetWidth) { swap(); return load(); }
    return turn({ out: old, load, swap });
  }
  let serverTab = '';
  const SERVER_LEAD = {
    overview: 'How your AeroVault is doing', connect: 'Open your files from other apps and devices', users: 'Who can use this AeroVault',
    backups: 'Copies of everything, tested after each backup', outside: 'Reach your files away from home', look: 'Make AeroVault yours',
  };
  function loadServer(want) {
    const admin = me && me.isAdmin;
    const allowed = admin ? Object.keys(SERVER_LEAD) : ['connect'];
    serverTab = pickTab(want, allowed);
    $('server-tabs').classList.toggle('hidden', !admin);
    $('server-lead').textContent = SERVER_LEAD[serverTab];
    document.title = 'Server · ' + window.avTheme.name();
    return openTab('server', serverTab, allowed, () => ({
      overview: () => Promise.all([loadHealth(), loadUpdate(false).then(renderUpdateCard)]),
      connect: renderConnect, users: loadUsers, look: loadBrandCard,
      backups: () => Promise.all([loadBackups(), loadOffsite()]),
    }[serverTab] || (() => {}))());
  }

  // ---------- files ----------
  function renderCrumbs(target, path, onPick) {
    const parts = path.split('/').filter(Boolean);
    const c = target;
    const mk = (label, p) => {
      const a = el('a', { href: onPick ? '#' : filesHash(p) }, label);
      if (onPick) a.onclick = (e) => { e.preventDefault(); onPick(p); };
      else makeDropTarget(a, p);
      return a;
    };
    c.replaceChildren(mk('My files', '/'));
    let acc = '';
    for (const p of parts) {
      acc += '/' + p;
      c.append(icon('chevron-right'), mk(p, acc));
    }
  }

  function sorted(list) {
    const by = {
      name: (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' }),
      date: (a, b) => b.mtime - a.mtime,
      size: (a, b) => b.size - a.size,
      type: (a, b) => ext(a.name).localeCompare(ext(b.name)) || a.name.localeCompare(b.name, undefined, { numeric: true }),
    }[sortBy];
    return [...list].sort((a, b) => (a.isDir !== b.isDir ? (a.isDir ? -1 : 1) : by(a, b)));
  }

  let loadSeq = 0;
  async function loadFiles() {
    const seq = ++loadSeq;
    renderCrumbs($('crumbs'), parent(cwd) === cwd ? '/' : parent(cwd));
    $('crumbs').classList.toggle('hidden', cwd === '/');
    $('folder-title').textContent = cwd === '/' ? 'My files' : base(cwd);
    document.title = (cwd === '/' ? 'My files' : base(cwd)) + ' · ' + window.avTheme.name();
    let data;
    try { data = await api('GET', '/api/files?path=' + q(cwd)); }
    catch (e) { toast(e.message, true); if (cwd !== '/') location.hash = '#/files/'; return; }
    if (seq !== loadSeq) return;
    entries = data.entries;
    if (filesKey() === drawnKey && !$('items').querySelector('.sel')) return updateSelbar(); // back on the same page: it is already there
    const nd = entries.filter((f) => f.isDir).length, nf = entries.length - nd;
    $('folder-count').textContent = [nd && `${nd.toLocaleString()} folder${nd === 1 ? '' : 's'}`, nf && `${nf.toLocaleString()} file${nf === 1 ? '' : 's'}`].filter(Boolean).join(', ');
    renderFiles();
  }

  let drawnKey = '';
  const filesKey = () => JSON.stringify([cwd, mode, sortBy, tags, Math.floor(Date.now() / 60000), entries]);
  function renderFiles() {
    drawnKey = filesKey();
    shown = sorted(entries);
    const box = $('items');
    box.className = mode === 'grid' ? 'sections' : 'list';
    $('view-grid').classList.toggle('on', mode === 'grid');
    $('view-list').classList.toggle('on', mode === 'list');
    $('sort').value = sortBy;
    $('empty').classList.toggle('hidden', shown.length > 0);
    box.classList.toggle('hidden', shown.length === 0);
    drawItems(box);
    for (const p of [...selected]) if (!shown.some((f) => join(cwd, f.name) === p)) selected.delete(p);
    updateSelbar();
  }

  // Big folders are drawn a page at a time as you scroll, so a folder with
  // thousands of files opens at once and scrolls smoothly.
  const PAGE = 240, FIRST = 80; // the first page is short, so it is there at once
  let drawn = 0, moreObs = null, drawInto = null, drawnPlace = [];
  function drawItems(box) {
    drawn = Math.min(shown.length, FIRST);
    if (mode === 'grid') { // folders first as cards, then the files
      const folders = el('div', { class: 'folders' }), files = el('div', { class: 'grid' });
      const nd = shown.filter((f) => f.isDir).length;
      box.replaceChildren(...(nd ? [el('h2', {}, 'Folders'), folders] : []), ...(nd < shown.length ? [nd ? el('h2', {}, 'Files') : null, files].filter(Boolean) : []));
      drawInto = (list) => { for (const f of list) (f.isDir ? folders : files).append(tile(f)); };
    } else {
      box.replaceChildren();
      drawInto = (list) => box.append(...list.map(row));
    }
    drawInto(shown.slice(0, drawn));
    // grid or list: the first items come in one after the other
    const place = [cwd, mode], relaid = drawnPlace[0] === cwd && drawnPlace[1] !== mode;
    drawnPlace = place;
    if (relaid) {
      box.classList.add('enter');
      clearTimeout(box._enter);
      box._enter = setTimeout(() => box.classList.remove('enter'), 600);
    }
    if (moreObs) moreObs.disconnect();
    document.querySelectorAll('.more-items').forEach((n) => n.remove());
    if (drawn < shown.length) {
      const more = el('div', { class: 'more-items' });
      box.after(more);
      moreObs = new IntersectionObserver((es) => {
        if (!es.some((e) => e.isIntersecting)) return;
        const next = shown.slice(drawn, drawn + PAGE);
        drawn += next.length;
        drawInto(next);
        for (const n of box.querySelectorAll('[data-path]')) n.classList.toggle('sel', selected.has(n.dataset.path));
        if (drawn >= shown.length) moreObs.disconnect();
        else { moreObs.unobserve(more); moreObs.observe(more); } // still in sight: go on
      }, { rootMargin: '1200px' });
      moreObs.observe(more);
    }
  }

  function metaLine(f) {
    if (f.isDir) return f.items == null ? fmtDate(f.mtime) : itemCount(f.items);
    return fmtSize(f.size) + ' · ' + fmtDate(f.mtime) + (f.versions ? ` · ${f.versions} version${f.versions > 1 ? 's' : ''}` : '');
  }

  // preview image for an entry: thumbnail, or browser-captured video poster
  function addPreview(container, f, p) {
    const e = ext(f.name);
    const k = kindOf(f.name);
    if (k === 'video') {
      if (!container.classList.contains('mini')) container.append(el('span', { class: 'play' }, icon('play')));
      const img = el('img', { alt: '', loading: 'lazy', decoding: 'async', draggable: 'false', 'data-of': p, 'data-v': f.mtime });
      img.onload = () => img.classList.add('ok');
      img.onerror = () => { img.remove(); queuePoster(p, f, container); };
      img.src = thumbURL(p, f);
      container.append(img);
      return;
    }
    if (k !== 'image') return;
    let src = null;
    if (THUMBABLE.includes(e)) src = thumbURL(p, f);
    else if (BROWSER_IMG.includes(e) && f.size < 15e6) src = contentURL(p);
    if (!src) return;
    const img = el('img', { alt: '', loading: 'lazy', decoding: 'async', draggable: 'false', 'data-of': p, 'data-v': f.mtime });
    img.onload = () => img.classList.add('ok');
    img.onerror = () => {
      // thumbnail failed (e.g. too big to decode on the Pi): let the browser try the original
      if (img.src.includes('/api/thumb') && BROWSER_IMG.includes(e) && f.size < 40e6) img.src = contentURL(p);
      else img.remove();
    };
    img.src = src;
    container.append(img);
  }

  function tile(f) {
    const p = join(cwd, f.name);
    if (f.isDir) {
      const c = folderCard(f, metaLine(f), el('span', { class: 'tick', title: 'Select' }, icon('check')));
      if (f.starred) c.querySelector('.name').append(el('span', { class: 'star-inline', title: 'Starred' }, icon('star')));
      if (selected.has(p)) c.classList.add('sel');
      c.dataset.path = p;
      c.draggable = true;
      wireItem(c, f, p);
      return c;
    }
    const thumb = el('div', { class: 'thumb' }, iconFor(f.name, f.isDir, f));
    addPreview(thumb, f, p);
    const e = ext(f.name);
    if (!f.isDir && e && kindOf(f.name) !== 'image' && kindOf(f.name) !== 'video') thumb.append(el('span', { class: 'badge-kind' }, e.slice(0, 5)));
    if (f.starred) thumb.append(el('span', { class: 'star-badge', title: 'Starred' }, icon('star')));
    const t = el('div', { class: 'tile' + (f.isDir ? ' dir' : '') + (selected.has(p) ? ' sel' : ''), 'data-path': p, draggable: 'true' },
      el('span', { class: 'tick', title: 'Select' }, icon('check')),
      el('button', { class: 'icon-btn more', title: 'More' }, icon('ellipsis-vertical')),
      thumb,
      el('div', { class: 'info' }, el('div', { class: 'name', title: f.name }, f.name), el('div', { class: 'meta' }, metaLine(f)), tagChips(f.tags)));
    wireItem(t, f, p);
    return t;
  }

  function row(f) {
    const p = join(cwd, f.name);
    const mini = el('div', { class: 'mini' }, iconFor(f.name, f.isDir, f));
    if (!f.isDir) addPreview(mini, f, p);
    const r = el('div', { class: 'row' + (selected.has(p) ? ' sel' : ''), 'data-path': p, draggable: 'true' },
      el('span', { class: 'tick', title: 'Select' }, icon('check')),
      mini,
      el('div', { class: 'name', title: f.name }, f.name, f.starred ? el('span', { class: 'star-inline', title: 'Starred' }, icon('star')) : null, tagChips(f.tags)),
      el('div', { class: 'c' }, f.isDir ? (f.items == null ? '—' : itemCount(f.items)) : fmtSize(f.size)),
      el('div', { class: 'c date' }, f.mtime ? dateTimeFmt.format(new Date(f.mtime * 1000)) : '—'),
      el('div', { class: 'acts' },
        el('button', { class: 'icon-btn dl', title: 'Download' }, icon('download')),
        el('button', { class: 'icon-btn hide-sm rn', title: 'Rename' }, icon('pencil')),
        el('button', { class: 'icon-btn more', title: 'More' }, icon('ellipsis-vertical'))));
    wireItem(r, f, p);
    r.querySelector('.dl').onclick = (e) => { e.stopPropagation(); download(f, p); };
    r.querySelector('.rn').onclick = (e) => { e.stopPropagation(); renameItem(p, f.isDir); };
    return r;
  }

  let lastClicked = null;
  function wireItem(node, f, p) {
    node.querySelector('.tick').onclick = (e) => { e.stopPropagation(); toggleSel(p, e.shiftKey); };
    node.querySelector('.more').onclick = (e) => {
      e.stopPropagation();
      const r = e.currentTarget.getBoundingClientRect();
      openMenu(r.right - 200, r.bottom + 4, itemMenu(f, p));
    };
    node.oncontextmenu = (e) => { e.preventDefault(); openMenu(e.clientX, e.clientY, itemMenu(f, p)); };
    node.onclick = (e) => {
      if (e.ctrlKey || e.metaKey || e.shiftKey || selected.size) return toggleSel(p, e.shiftKey);
      open(f, p);
    };
    // drag items onto folders to move them
    node.ondragstart = (e) => {
      if (!selected.has(p)) { selected.clear(); selected.add(p); refreshSel(); }
      e.dataTransfer.setData('application/x-av-paths', JSON.stringify([...selected]));
      e.dataTransfer.effectAllowed = 'move';
    };
    if (f.isDir) makeDropTarget(node, p);
  }

  function makeDropTarget(node, dest) {
    const isMove = (e) => [...e.dataTransfer.types].includes('application/x-av-paths');
    node.addEventListener('dragover', (e) => { if (isMove(e)) { e.preventDefault(); node.classList.add('drop-hover'); } });
    node.addEventListener('dragleave', () => node.classList.remove('drop-hover'));
    node.addEventListener('drop', (e) => {
      if (!isMove(e)) return;
      e.preventDefault();
      e.stopPropagation();
      node.classList.remove('drop-hover');
      const paths = JSON.parse(e.dataTransfer.getData('application/x-av-paths') || '[]').filter((s) => s !== dest && parent(s) !== dest);
      if (paths.length) moveTo(paths, dest);
    });
  }

  function itemMenu(f, p) {
    return [
      { icon: f.isDir ? 'folder-input' : 'external-link', label: 'Open', run: () => open(f, p) },
      editable(f) && { icon: 'square-pen', label: 'Edit', run: () => openEditor({ ...f, path: p }) },
      !f.isDir && canEditMedia(f.name) && { icon: 'sliders-horizontal', label: 'Edit', run: () => editMedia([{ ...f, path: p }]) },
      { icon: 'download', label: f.isDir ? 'Download as .zip' : 'Download', run: () => download(f, p) },
      { icon: f.starred ? 'star-off' : 'star', label: f.starred ? 'Unstar' : 'Star', run: () => setStar({ ...f, path: p }, !f.starred) },
      { icon: 'share-2', label: 'Share…', run: () => openShare(p, f.isDir) },
      { icon: 'tag', label: 'Tags…', run: () => openTags(selected.has(p) && selected.size > 1 ? [...selected] : [p]) },
      '-',
      { icon: 'pencil', label: 'Rename', run: () => renameItem(p, f.isDir) },
      selected.size > 1 && selected.has(p) && { icon: 'text-cursor-input', label: `Rename ${selected.size} items…`, run: () => openBulkRename([...selected]) },
      !f.isDir && ext(f.name) === 'zip' && { icon: 'package', label: 'Extract here', run: () => unzipItem(p) },
      !f.isDir && /image|video/.test(kindOf(f.name)) && { icon: 'book-image', label: 'Add to album…', run: () => addToAlbum(selected.has(p) && selected.size > 1 ? [...selected] : [p]) },
      { icon: 'folder-input', label: 'Move to…', run: () => pickAndMove([p]) },
      { icon: 'copy', label: 'Copy to…', run: () => pickAndCopy([p]) },
      !f.isDir && { icon: 'history', label: f.versions ? `Versions (${f.versions})` : 'Versions…', run: () => openVersions({ ...f, path: p }) },
      !f.isDir && phoneMenu(f, p),
      f.isDir && { icon: 'palette', label: 'Color & icon…', run: () => editStyle(f, p) },
      f.isDir && { icon: 'shield-check', label: 'Check against my computer…', run: () => openCheck(p) },
      { icon: 'check', label: selected.has(p) ? 'Deselect' : 'Select', run: () => toggleSel(p) },
      '-',
      { icon: 'trash-2', label: 'Delete', danger: true, run: () => deletePaths([p]) },
    ];
  }

  // "Keep on this phone" in the Android app (1.0 and newer)
  function phoneMenu(f, p) {
    const app = window.AeroVaultApp;
    if (!app || !app.keepOffline) return null;
    if (app.isOffline(p)) {
      return { icon: 'smartphone', label: 'Remove from this phone', run: () => { app.removeOffline(p); toast('Removed from this phone'); } };
    }
    return { icon: 'smartphone', label: 'Keep on this phone', run: () => { app.keepOffline(p, f.name); toast('Saving on this phone. Find it under On this phone, even without a connection.'); } };
  }

  function open(f, p) {
    if (f.isDir) { location.hash = filesHash(p); return; }
    const files = shown.filter((x) => !x.isDir).map((x) => ({ ...x, path: join(cwd, x.name) }));
    openViewer(files, files.findIndex((x) => x.path === p));
  }

  function download(f, p) {
    const a = el('a', { href: f.isDir ? '/api/files/zip?path=' + q(p) : contentURL(p, true), download: '' });
    document.body.append(a); a.click(); a.remove();
  }

  // ---------- selection ----------
  // What can be ticked on the page that is open: the folder, the photos shown,
  // or an album.
  const ticking = () => (view === 'files' ? 'files' : view === 'photos' && (photoPanel === 'timeline' || photoPanel === 'album') ? photoPanel : '');
  const pickable = () => {
    const w = ticking();
    return w === 'files' ? shown.map((f) => ({ ...f, path: join(cwd, f.name) })) : w === 'timeline' ? photoList : w === 'album' && albumNow ? albumNow.items : [];
  };
  function toggleSel(p, range) {
    if (range && lastClicked && ticking()) {
      const paths = pickable().map((f) => f.path);
      const [a, b] = [paths.indexOf(lastClicked), paths.indexOf(p)].sort((x, y) => x - y);
      if (a >= 0 && b >= 0) for (let i = a; i <= b; i++) selected.add(paths[i]);
    } else if (selected.has(p)) selected.delete(p);
    else selected.add(p);
    lastClicked = p;
    refreshSel();
  }
  function refreshSel() {
    document.querySelectorAll('#items [data-path], #view-photos .ph[data-path]').forEach((n) => n.classList.toggle('sel', selected.has(n.dataset.path)));
    updateSelbar();
  }
  function updateSelbar() {
    const where = ticking(), on = !!where && selected.size > 0;
    reveal($('selbar'), on);
    $('items').classList.toggle('selecting', on && where === 'files');
    $('view-photos').classList.toggle('selecting', on && where !== 'files');
    if (!on) return;
    $('sel-count').textContent = selected.size + ' selected';
    $('sel-all').textContent = allSelected() ? 'Deselect all' : 'Select all';
    $('sel-edit').classList.toggle('hidden', !selMedia().length);
    $('sel-unalbum').classList.toggle('hidden', where !== 'album');
    if (where !== 'files') markDays();
  }
  // the tick of a day is on when all of its photos are
  function markDays() {
    for (const sec of $('timeline').children) {
      const list = dayItems(sec.dataset.key);
      sec.querySelector('.day-tick').classList.toggle('on', list.length > 0 && list.every((m) => selected.has(m.path)));
    }
  }
  const dayItems = (day) => photoList.filter((m) => m.day === day);
  const allSelected = () => { const l = pickable(); return l.length > 0 && l.every((f) => selected.has(f.path)); };
  const selMedia = () => [...selected].filter((p) => canEditMedia(base(p)));
  $('sel-all').onclick = () => {
    if (allSelected()) selected.clear();
    else pickable().forEach((f) => selected.add(f.path));
    refreshSel();
  };
  $('sel-clear').onclick = () => { selected.clear(); refreshSel(); };
  $('sel-delete').onclick = () => deletePaths([...selected]);
  $('sel-move').onclick = () => pickAndMove([...selected]);
  $('sel-rename').onclick = () => openBulkRename([...selected]);
  $('sel-tag').onclick = () => openTags([...selected]);
  $('sel-copy').onclick = () => pickAndCopy([...selected]);
  $('sel-edit').onclick = () => {
    const by = new Map(pickable().map((f) => [f.path, f]));
    editMedia(selMedia().map((p) => by.get(p) || { path: p, name: base(p), size: 0, mtime: 0 }));
  };
  $('sel-unalbum').onclick = async () => {
    const id = albumNow.id, paths = [...selected];
    try { await api('POST', `/api/albums/${id}/items`, { paths, remove: true }); } catch (e) { return toast(e.message, true); }
    selected.clear(); refreshSel(); loadAlbum(id);
    toast(`Took ${paths.length} item${paths.length === 1 ? '' : 's'} out of the album`);
  };
  // phones: what does not fit in the bar
  $('sel-more').onclick = (e) => menuFrom(e.currentTarget, [
    { icon: 'check', label: allSelected() ? 'Deselect all' : 'Select all', run: () => $('sel-all').click() },
    '-',
    { icon: 'copy', label: 'Copy to…', run: () => $('sel-copy').click() },
    { icon: 'book-image', label: 'Add to album…', run: () => $('sel-album').click() },
    ticking() === 'album' && { icon: 'image-minus', label: 'Remove from album', run: () => $('sel-unalbum').click() },
    { icon: 'tag', label: 'Tags…', run: () => $('sel-tag').click() },
    { icon: 'text-cursor-input', label: 'Rename all…', run: () => $('sel-rename').click() },
  ]);
  $('sel-album').onclick = () => {
    const media = [...selected].filter((p) => /image|video/.test(kindOf(base(p))));
    if (!media.length) return toast('Select photos or videos to add them to an album', true);
    addToAlbum(media);
  };
  $('sel-download').onclick = () => {
    const list = [...selected];
    if (list.length === 1) {
      const f = pickable().find((x) => x.path === list[0]);
      if (f) return download(f, list[0]);
    }
    location.href = '/api/files/zip?' + list.map((p) => 'p=' + q(p)).join('&');
  };

  // ---------- toolbar ----------
  $('view-grid').onclick = () => { mode = 'grid'; rememberView(); renderFiles(); };
  $('view-list').onclick = () => { mode = 'list'; rememberView(); renderFiles(); };
  $('sort').onchange = (e) => { sortBy = e.target.value; rememberView(); renderFiles(); };

  async function newFolder() {
    const v = await modal({ title: 'New folder', fields: [{ id: 'name', label: 'Folder name', value: '' }], ok: 'Create' });
    if (!v || !v.name.trim()) return;
    try { await api('POST', '/api/files/mkdir', { path: join(cwd, v.name.trim()) }); showCwd(); }
    catch (e) { toast(e.message, true); }
  }
  // Everything new goes into the open folder; from other pages into My files.
  const showCwd = () => { if (view === 'files') loadFiles(); else location.hash = filesHash(cwd); };
  function addMenu() {
    if (view !== 'files') cwd = '/';
    return [
      canCapture && { icon: 'camera', label: 'Take a photo', run: () => pickWithInput($('camera-input'), false) },
      { icon: 'folder-plus', label: 'New folder', run: newFolder },
      { icon: 'square-pen', label: 'Markdown note', run: () => newTextFile('md') },
      { icon: 'file-plus', label: 'Text file', run: () => newTextFile('txt') },
      '-',
      { icon: 'cloud-upload', label: 'Upload files', run: pickFiles },
      canPickFolder && { icon: 'folder-input', label: 'Upload folder', run: pickFolder },
      '-',
      { icon: 'inbox', label: 'Request files', run: requestFiles },
    ];
  }
  async function requestFiles() {
    const p = view === 'files' && cwd !== '/' ? cwd : await chooseFolder('Collect the files in', '/');
    if (p === '/') return toast('Choose a folder inside My files', true);
    if (p) openShare(p, true, 'request');
  }
  $('btn-add').onclick = (e) => menuFrom(e.currentTarget, addMenu());
  $('tab-add').onclick = (e) => menuFrom(e.currentTarget, addMenu());
  $('tab-more').onclick = (e) => {
    const go = (h) => () => { location.hash = h; };
    const app = window.AeroVaultApp;
    menuFrom(e.currentTarget, [
      { icon: 'share-2', label: 'Shared', run: go('#/shared') },
      tags.length && { icon: 'tag', label: 'Tags', run: () => menuFrom($('tab-more'), tags.map((t) => ({ icon: 'tag', label: t.name, run: go('#/tags/' + t.id) }))) },
      { icon: 'activity', label: 'Activity', run: go('#/activity') },
      { icon: 'trash-2', label: 'Trash', run: go('#/trash') },
      { icon: 'chart-pie', label: 'Storage', run: go('#/storage') },
      { icon: 'server', label: 'Server', run: go('#/server') },
      '-',
      app && { icon: 'smartphone', label: 'Phone backup', run: () => app.openBackup() },
      app && app.openOffline && { icon: 'download', label: 'On this phone', run: () => app.openOffline() },
      !app && /Android/.test(navigator.userAgent) && { icon: 'smartphone', label: 'Get the Android app', run: () => { location.href = 'https://github.com/reapertakumi/AeroVault/releases/download/android/AeroVault.apk'; } },
      { icon: 'settings', label: 'Settings', run: go('#/settings') },
      { icon: 'log-out', label: 'Sign out', run: signOut },
    ]);
  };

  // right-click on an empty spot of a folder, like a desktop
  $('view-files').addEventListener('contextmenu', (e) => {
    if (e.defaultPrevented || e.target.closest('input, textarea, select, a, button')) return;
    e.preventDefault();
    openMenu(e.clientX, e.clientY, [
      { icon: 'folder-plus', label: 'New folder', run: newFolder },
      { icon: 'file-text', label: 'New Markdown note', run: () => newTextFile('md') },
      { icon: 'file-plus', label: 'New text file', run: () => newTextFile('txt') },
      '-',
      { icon: 'files', label: 'Upload files', run: pickFiles },
      canPickFolder && { icon: 'folder-input', label: 'Upload folder', run: pickFolder },
      '-',
      { icon: 'refresh-cw', label: 'Refresh', run: () => { loadFiles(); loadMe().catch(() => {}); } },
      shown.length && { icon: 'check', label: 'Select all', run: () => { shown.forEach((f) => selected.add(join(cwd, f.name))); refreshSel(); } },
      { icon: mode === 'grid' ? 'list' : 'layout-grid', label: mode === 'grid' ? 'Show as list' : 'Show as grid', run: () => $(mode === 'grid' ? 'view-list' : 'view-grid').click() },
      '-',
      { icon: 'shield-check', label: 'Check against my computer…', run: () => openCheck(cwd) },
    ]);
  });

  async function renameItem(p, isDir) {
    const v = await modal({ title: 'Rename ' + (isDir ? 'folder' : 'file'), fields: [{ id: 'to', label: 'New name', value: base(p) }], ok: 'Rename' });
    if (!v || !v.to.trim() || v.to.trim() === base(p)) return false;
    try {
      await api('POST', '/api/files/move', { from: p, to: join(parent(p), v.to.trim()) });
      refreshCurrent();
      return join(parent(p), v.to.trim());
    } catch (e) { toast(e.message, true); return false; }
  }

  // ---------- extract a zip on the Pi ----------
  async function unzipItem(p) {
    toast('Extracting ' + base(p) + '…');
    try {
      const d = await api('POST', '/api/files/unzip', { path: p });
      toast(`Extracted ${d.files} file${d.files === 1 ? '' : 's'} into ${base(d.folder)}` + (d.skipped ? ` (${d.skipped} unsafe or junk entr${d.skipped === 1 ? 'y' : 'ies'} skipped)` : ''), false,
        { label: 'Open', run: () => { location.hash = filesHash(d.folder); } });
      refreshCurrent(); loadMe().catch(() => {});
    } catch (e) { toast(e.message, true); }
  }

  // ---------- bulk rename ----------
  let brPaths = [], brMode = 'replace';
  function splitExt(name) { const i = name.lastIndexOf('.'); return i > 0 ? [name.slice(0, i), name.slice(i)] : [name, '']; }
  function brNames() {
    const withExt = $('br-ext').checked;
    const start = Math.max(0, parseInt($('br-start').value, 10) || 0);
    const width = String(start + brPaths.length - 1).length;
    let re = null;
    if (brMode === 'replace' && $('br-find').value) {
      try { re = $('br-regex').checked ? new RegExp($('br-find').value, 'g') : null; }
      catch (e) { throw new Error('That expression is not valid: ' + e.message); }
    }
    return brPaths.map((p, i) => {
      const name = base(p);
      let [stem, ex] = withExt ? [name, ''] : splitExt(name);
      if (brMode === 'replace') {
        const f = $('br-find').value;
        if (f) stem = re ? stem.replace(re, $('br-with').value) : stem.split(f).join($('br-with').value);
      } else if (brMode === 'number') {
        stem = $('br-pattern').value.replace(/\{n\}/g, String(start + i).padStart(width, '0'));
        if (!/\{n\}/.test($('br-pattern').value)) stem += ' ' + String(start + i).padStart(width, '0');
      } else {
        const c = $('br-case').value;
        stem = c === 'lower' ? stem.toLowerCase() : c === 'upper' ? stem.toUpperCase() : stem.toLowerCase().replace(/(^|[\s_\-(])(\p{L})/gu, (m, a, b) => a + b.toUpperCase());
        if (withExt) { const [a, b] = splitExt(stem); stem = a + b.toLowerCase(); }
      }
      return stem.trim() + ex;
    });
  }
  function brPreview() {
    $('br-err').textContent = '';
    for (const id of ['replace', 'number', 'case']) $('br-' + id + '-f').classList.toggle('hidden', brMode !== id);
    $('br-regex-f').classList.toggle('hidden', brMode !== 'replace');
    $('br-mode').querySelectorAll('button').forEach((b) => b.classList.toggle('on', b.dataset.v === brMode));
    let names;
    try { names = brNames(); } catch (e) { $('br-err').textContent = e.message; $('br-go').disabled = true; return; }
    const seen = new Set();
    let changes = 0, bad = '';
    const rows = brPaths.map((p, i) => {
      const from = base(p), to = names[i];
      const key = parent(p) + '/' + to.toLowerCase();
      if (!to || /[\/\\]/.test(to) || to === '.' || to === '..') bad = bad || `“${to || '(empty)'}” is not a valid name`;
      else if (seen.has(key)) bad = bad || `Two items would be called “${to}”`;
      seen.add(key);
      if (to !== from) changes++;
      return el('div', { class: 'br-row' + (to === from ? ' same' : '') }, el('span', {}, from), icon('chevron-right'), el('b', {}, to));
    });
    $('br-preview').replaceChildren(...rows.slice(0, 200), rows.length > 200 ? el('div', { class: 'muted small' }, `…and ${rows.length - 200} more`) : '');
    $('br-err').textContent = bad;
    $('br-go').disabled = !!bad || !changes;
    $('br-go').textContent = changes ? `Rename ${changes}` : 'Rename';
  }
  function openBulkRename(paths) {
    brPaths = paths.slice().sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
    $('br-title').textContent = `Rename ${paths.length} items`;
    $('br-find').value = ''; $('br-with').value = '';
    brMode = 'replace';
    brPreview();
    $('bulk-rename').showModal();
    $('br-find').focus();
  }
  $('br-mode').querySelectorAll('button').forEach((b) => { b.onclick = () => { brMode = b.dataset.v; brPreview(); }; });
  for (const id of ['br-find', 'br-with', 'br-pattern', 'br-start']) $(id).addEventListener('input', brPreview);
  for (const id of ['br-regex', 'br-ext', 'br-case']) $(id).addEventListener('change', brPreview);
  $('br-go').onclick = async () => {
    let names;
    try { names = brNames(); } catch { return; }
    const moves = brPaths.map((p, i) => [p, join(parent(p), names[i])]).filter(([a, b]) => a !== b);
    // two steps through temporary names, so swapping names (a→b, b→a) works
    const sources = new Set(moves.map(([a]) => a.toLowerCase()));
    const swap = moves.some(([, b]) => sources.has(b.toLowerCase()));
    const tmp = moves.map(([a]) => swap ? join(parent(a), '.av-rename-' + Math.random().toString(36).slice(2) + '-' + base(a).slice(0, 40)) : a);
    $('br-go').disabled = true;
    let done = 0;
    try {
      if (swap) for (let i = 0; i < moves.length; i++) await api('POST', '/api/files/move', { from: moves[i][0], to: tmp[i] });
      for (let i = 0; i < moves.length; i++) { await api('POST', '/api/files/move', { from: tmp[i], to: moves[i][1] }); done++; }
      $('bulk-rename').close();
      toast(`Renamed ${done} item${done === 1 ? '' : 's'}`);
    } catch (e) {
      $('br-err').textContent = e.message + (done ? ` (${done} renamed)` : '');
      // put back what is still on a temporary name
      if (swap) for (let i = done; i < moves.length; i++) await api('POST', '/api/files/move', { from: tmp[i], to: moves[i][0] }).catch(() => {});
    }
    selected.clear();
    refreshSel();
    refreshCurrent();
  };

  // Deleting moves things to the trash; the toast offers Undo.
  async function deletePaths(paths) {
    let d;
    try { d = await api('POST', '/api/files/delete', { paths }); }
    catch (e) { toast(e.message, true); refreshCurrent(); loadMe(); return false; }
    for (const p of paths) selected.delete(p);
    const ids = (d.trashed || []).map((t) => t.id);
    const bad = d.failed || [], n = ids.length;
    toast((paths.length === 1 ? `Moved "${base(paths[0])}" to trash` : `Moved ${n} item${n === 1 ? '' : 's'} to trash`)
      + (bad.length ? `. ${bad.length === 1 ? `"${base(bad[0])}"` : bad.length + ' items'} could not be deleted.` : ''), bad.length > 0,
      ids.length && { label: 'Undo', run: () => restoreTrash(ids, true) });
    refreshCurrent();
    loadMe();
    return true;
  }
  async function restoreTrash(ids, undo) {
    let d;
    try { d = await api('POST', '/api/trash/restore', { ids }); } catch (e) { return toast(e.message, true); }
    const renamed = (d.paths || []).filter((p) => / \(restored( \d+)?\)(\.[^/]*)?$/.test(p));
    toast(renamed.length ? `Restored as "${base(renamed[0])}"${renamed.length > 1 ? ` and ${renamed.length - 1} more` : ''}` :
      d.failed ? `Restored ${d.paths.length} of ${ids.length} items. The others are no longer in the trash.` :
        undo ? 'Restored' : `Restored ${ids.length} item${ids.length > 1 ? 's' : ''}`, !!d.failed);
    if (view === 'trash') loadTrash(); else refreshCurrent();
    loadMe();
  }

  async function moveTo(paths, dest) {
    // Take the items off the screen straight away; the server catches up.
    if (view === 'files') {
      const gone = new Set(paths);
      entries = entries.filter((f) => !gone.has(join(cwd, f.name)));
      paths.forEach((p) => selected.delete(p));
      renderFiles();
    }
    let ok = 0;
    const todo = [...paths];
    await Promise.all(Array.from({ length: Math.min(4, todo.length) }, async () => {
      while (todo.length) {
        const p = todo.shift();
        try { await api('POST', '/api/files/move', { from: p, to: join(dest, base(p)) }); ok++; selected.delete(p); }
        catch (e) { toast(`${base(p)}: ${e.message}`, true); }
      }
    }));
    if (ok) toast(`Moved ${ok} item${ok > 1 ? 's' : ''} to ${dest === '/' ? 'My files' : base(dest)}`);
    refreshCurrent();
  }

  // Copy to…: into any folder, the same one too (then with " (2)" in the name)
  async function pickAndCopy(paths) {
    const what = paths.length === 1 ? '"' + base(paths[0]) + '"' : paths.length + ' items';
    const dest = await chooseFolder(`Copy ${what} to`, view === 'files' ? cwd : parent(paths[0]), 'Copy here');
    if (!dest) return;
    const slow = setTimeout(() => toast(`Copying ${what}…`), 600);
    let ok = 0;
    for (const p of paths) { // one after the other: the disk is the slow part
      try { await api('POST', '/api/files/copy', { from: p, to: dest }); ok++; }
      catch (e) { toast(`${base(p)}: ${e.message}`, true); }
    }
    clearTimeout(slow);
    if (ok) {
      const into = dest === '/' ? 'My files' : base(dest);
      toast(`Copied ${ok} item${ok > 1 ? 's' : ''} to ${into}`, false, { label: 'Open', run: () => { location.hash = filesHash(dest); } });
      if (ok === paths.length) { for (const p of paths) selected.delete(p); refreshSel(); }
    }
    refreshCurrent();
    loadMe().catch(() => {});
  }

  function refreshCurrent() {
    if (view === 'files') loadFiles();
    else if (view === 'trash') loadTrash();
    else if (view === 'storage') loadStorage();
    else if (view === 'photos') ({ timeline: loadPhotos, albums: loadAlbums, album: () => loadAlbum(albumNow.id) }[photoPanel] || (() => {}))();
    else if (view === 'search') runSearch($('search').value);
    else if (view === 'tags') loadTagView(tagViewID);
  }

  // folder picker for "Move to"
  let pickerPath = '/';
  let pickerMoving = [];
  async function pickAndMove(paths) {
    pickerMoving = paths;
    $('picker-title').textContent = `Move ${paths.length === 1 ? '"' + base(paths[0]) + '"' : paths.length + ' items'} to`;
    $('picker').returnValue = '';
    $('picker').showModal();
    $('picker').addEventListener('close', () => {
      if ($('picker').returnValue !== 'ok') return;
      const valid = pickerMoving.filter((p) => parent(p) !== pickerPath && pickerPath !== p && !pickerPath.startsWith(p + '/'));
      if (!valid.length) return toast('Choose a different folder', true);
      moveTo(valid, pickerPath);
    }, { once: true });
    await pickerGo(view === 'files' ? cwd : '/');
  }
  async function pickerGo(p) {
    pickerPath = p;
    renderCrumbs($('picker-crumbs'), p, pickerGo);
    let data;
    try { data = await api('GET', '/api/files?path=' + q(p)); } catch (e) { return toast(e.message, true); }
    if (pickerPath !== p) return; // went on to another folder
    const dirs = sorted(data.entries.filter((f) => f.isDir));
    const list = $('picker-list');
    list.replaceChildren(...dirs.map((f) => {
      const dp = join(p, f.name);
      const disabled = pickerMoving.includes(dp);
      return el('button', { type: 'button', disabled, onclick: () => pickerGo(dp) }, iconFor(f.name, true, f), f.name);
    }));
    if (!dirs.length) list.append(el('div', { class: 'none' }, 'No folders here'));
    const blocked = pickerMoving.some((m) => p === m || p.startsWith(m + '/'));
    $('picker-ok').disabled = blocked;
  }
  $('picker-new').onclick = async () => {
    const v = await modal({ title: 'New folder', fields: [{ id: 'name', label: 'Folder name', value: '' }], ok: 'Create' });
    const name = v && v.name;
    if (!name || !name.trim()) return;
    try { await api('POST', '/api/files/mkdir', { path: join(pickerPath, name.trim()) }); pickerGo(join(pickerPath, name.trim())); }
    catch (e) { toast(e.message, true); }
  };

  // ---------- paste to upload ----------
  // Ctrl+V with a screenshot or copied files uploads them into the open folder.
  document.addEventListener('paste', (e) => {
    if (view !== 'files' || document.querySelector('dialog[open]') || /INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName) || document.activeElement.isContentEditable) return;
    if (isOpen($('editor')) || isOpen($('viewer'))) return;
    const list = [...(e.clipboardData ? e.clipboardData.files : [])];
    if (!list.length) return;
    e.preventDefault();
    const stamp = new Date().toISOString().slice(0, 19).replace('T', ' ').replace(/:/g, '.');
    enqueue(list.map((f, i) => {
      // screenshots come as "image.png": give them a useful name
      const named = /^image\.(png|jpe?g|gif|webp)$/i.test(f.name) ? `Pasted ${stamp}${list.length > 1 ? ' ' + (i + 1) : ''}.${f.name.split('.').pop()}` : f.name;
      return { file: named === f.name ? f : new File([f], named, { type: f.type, lastModified: f.lastModified }), rel: named };
    }), newBatch());
    toast(list.length === 1 ? 'Uploading the pasted file' : `Uploading ${list.length} pasted files`);
  });

  // ---------- keyboard ----------
  document.addEventListener('keydown', (e) => {
    if (isOpen($('editor'))) return editorKey(e);
    if (isOpen($('viewer'))) return viewerKey(e);
    if (document.querySelector('dialog[open]') || /INPUT|SELECT|TEXTAREA/.test(document.activeElement.tagName)) return;
    if (studio && studio.isOpen()) return;
    if (!ticking()) return;
    if ((e.ctrlKey || e.metaKey) && e.key === 'a') { e.preventDefault(); pickable().forEach((f) => selected.add(f.path)); refreshSel(); }
    else if (e.key === 'Escape') { selected.clear(); refreshSel(); closeMenu(); }
    else if ((e.key === 'Delete' || (e.key === 'Backspace' && e.metaKey)) && selected.size) deletePaths([...selected]);
    else if (e.key === 'F2' && selected.size === 1) { const p = [...selected][0]; renameItem(p, pickable().find((f) => f.path === p)?.isDir); }
    else if (e.key === '/' ) { e.preventDefault(); $('search').focus(); }
  });

  // ---------- search ----------
  let searchTimer;
  let searchSeq = 0;
  let searchFrom = '/'; // folder the search was started from
  // looking inside documents is on unless turned off (remembered on this device)
  const contentDefault = () => localStorage.getItem('av.searchInside') !== '0';
  const sf = { type: '', date: '', size: '', in: '/', sort: '', content: contentDefault() };
  const filtersOn = () => !!(sf.type || sf.date || sf.size || sf.in !== '/' || sf.content !== contentDefault());
  $('search').addEventListener('input', (e) => {
    clearTimeout(searchTimer);
    const v = e.target.value.trim();
    if (!v && !filtersOn()) { if (view === 'search') route(); return; }
    searchTimer = setTimeout(() => runSearch(v, true), 250);
  });
  $('search').addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.target.value = ''; e.target.blur(); if (view === 'search') route(); } });
  $('sf-open').onclick = (e) => { e.preventDefault(); runSearch($('search').value.trim(), true); };
  for (const k of ['type', 'date', 'size', 'in', 'sort']) {
    $('sf-' + k).onchange = (e) => { sf[k] = e.target.value; runSearch($('search').value.trim(), true); };
  }
  $('sf-content').onclick = () => { sf.content = !sf.content; localStorage.setItem('av.searchInside', sf.content ? '1' : '0'); runSearch($('search').value.trim(), true); };
  $('sf-clear').onclick = () => { Object.assign(sf, { type: '', date: '', size: '', in: '/', content: contentDefault() }); runSearch($('search').value.trim(), true); };

  function dateRange(v) {
    const now = new Date();
    const day = 86400;
    const t = Math.floor(now / 1000);
    const jan1 = (y) => Math.floor(new Date(y, 0, 1) / 1000);
    switch (v) {
      case 'today': return { from: Math.floor(new Date(now.getFullYear(), now.getMonth(), now.getDate()) / 1000) };
      case '7': return { from: t - 7 * day };
      case '30': return { from: t - 30 * day };
      case 'year': return { from: jan1(now.getFullYear()) };
      case 'lastyear': return { from: jan1(now.getFullYear() - 1), to: jan1(now.getFullYear()) };
      case 'older': return { to: t - 365 * day };
    }
    return {};
  }
  const SIZES = { s: { max: (1 << 20) - 1 }, m: { min: 1 << 20, max: 100 << 20 }, l: { min: 100 << 20, max: 1 << 30 }, xl: { min: 1 << 30 } };
  const TYPE_TITLE = { folders: 'Folders', photos: 'Photos', videos: 'Videos', music: 'Music', documents: 'Documents', archives: 'Archives', other: 'Other files' };

  function renderFilters() {
    const inSel = $('sf-in');
    const opts = [['/', 'Everywhere']];
    if (searchFrom !== '/') opts.push([searchFrom, 'In "' + base(searchFrom) + '"']);
    if (sf.in !== '/' && sf.in !== searchFrom) opts.push([sf.in, 'In "' + base(sf.in) + '"']);
    inSel.replaceChildren(...opts.map(([v, l]) => el('option', { value: v }, l)));
    $('sfc-in').classList.toggle('hidden', opts.length < 2);
    for (const k of ['type', 'date', 'size', 'in', 'sort']) {
      $('sf-' + k).value = sf[k];
      $('sfc-' + k).classList.toggle('on', k === 'in' ? sf.in !== '/' : !!sf[k]);
    }
    $('sf-content').classList.toggle('on', sf.content);
    $('sf-content').setAttribute('aria-pressed', String(sf.content));
    $('sf-clear').classList.toggle('hidden', !filtersOn());
  }

  async function runSearch(v, fresh) {
    v = (v || '').trim();
    const seq = ++searchSeq;
    if (view !== 'search') {
      if (view === 'files') searchFrom = cwd;
      else searchFrom = '/';
      view = 'search';
      turnSeq++; // a page on its way in stays away
      display('search');
      markNav('search');
      updateSelbar();
    }
    renderFilters();
    $('search-title').textContent = v ? `“${v}”` : (TYPE_TITLE[sf.type] || 'All files');
    document.title = (v || 'Search') + ' · ' + window.avTheme.name();
    if (!v && !filtersOn()) {
      $('search-count').textContent = 'Search';
      $('search-items').classList.add('hidden');
      $('search-note').classList.add('hidden');
      $('search-empty').classList.remove('hidden');
      $('search-empty').querySelector('h3').textContent = 'Type a name or pick a filter';
      $('search-empty-hint').textContent = 'Every word you type must match, in any order. Accents and capitals are ignored.';
      return;
    }
    const params = new URLSearchParams({ q: v });
    if (sf.type) params.set('type', sf.type);
    const dr = dateRange(sf.date);
    if (dr.from) params.set('from', dr.from);
    if (dr.to) params.set('to', dr.to);
    const sz = SIZES[sf.size] || {};
    if (sz.min) params.set('min', sz.min);
    if (sz.max) params.set('max', sz.max);
    if (sf.in !== '/') params.set('in', sf.in);
    if (sf.content && v) params.set('content', '1');
    if (sf.sort) params.set('sort', sf.sort);
    if (fresh) $('search-count').textContent = sf.content && v ? 'Searching names and inside files…' : 'Searching…';
    let d;
    try { d = await api('GET', '/api/search?' + params); } catch (e) { return toast(e.message, true); }
    if (seq !== searchSeq) return;
    const n = d.total;
    $('search-count').textContent = n ? `${n.toLocaleString()} result${n === 1 ? '' : 's'}` + (d.truncated ? ` · showing the first ${d.items.length}` : '') : 'Search';
    const note = $('search-note');
    note.classList.toggle('hidden', !(sf.content && v && d.contentPartial));
    note.textContent = 'Some files are still being indexed, so not all of them were looked inside yet. Try again in a few minutes, or narrow the search with a folder, type or date.';
    const box = $('search-items');
    box.className = 'list search';
    $('search-empty').classList.toggle('hidden', d.items.length > 0);
    $('search-empty').querySelector('h3').textContent = 'Nothing found';
    $('search-empty-hint').textContent = filtersOn() ? 'Try removing a filter.'
      : sf.content || !v ? 'Try a shorter or different word.' : `Try fewer words, or turn on “Inside files” to look inside ${d.contentKinds}.`;
    box.classList.toggle('hidden', !d.items.length);
    const words = v ? foldText(v).split(/\s+/).filter(Boolean) : [];
    const files = d.items.filter((x) => !x.isDir);
    box.replaceChildren(...d.items.map((f) => {
      const mini = el('div', { class: 'mini' }, iconFor(f.name, f.isDir));
      if (!f.isDir) addPreview(mini, f, f.path);
      const where = el('div', { class: 'path' }, f.match === 'folder' ? highlight(parent(f.path), words) : parent(f.path));
      const r = el('div', { class: 'row' }, mini,
        el('div', { class: 'grow' }, el('div', { class: 'name' }, f.match === 'name' ? highlight(f.name, words) : f.name), where,
          f.snippet ? el('div', { class: 'snip' }, highlight(f.snippet, words)) : null),
        el('div', { class: 'c' }, f.isDir ? 'Folder' : fmtSize(f.size)),
        el('div', { class: 'c date' }, fmtDate(f.mtime)));
      r.onclick = () => {
        if (f.isDir) location.hash = filesHash(f.path);
        else openViewer(files, files.indexOf(f));
      };
      r.oncontextmenu = (e) => {
        e.preventDefault();
        openMenu(e.clientX, e.clientY, [
          { icon: 'folder-input', label: 'Show in folder', run: () => { location.hash = filesHash(f.isDir ? f.path : parent(f.path)); } },
          { icon: 'download', label: 'Download', run: () => download(f, f.path) },
        ]);
      };
      return r;
    }));
  }

  // foldText lower-cases and strips accents one character for one, so that
  // positions match the original text (as the server does).
  function foldChar(c) {
    const f = c.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();
    return [...f].length === 1 ? f : c;
  }
  function foldText(s) { return [...s].map(foldChar).join(''); }
  function highlight(text, words) {
    if (!words.length) return text;
    const chars = [...text];
    const folded = chars.map(foldChar);
    const mark = new Array(chars.length).fill(false);
    const hay = folded.join('');
    // map positions in hay (UTF-16) back to char indexes
    const idx = [];
    folded.forEach((f, i) => { for (let k = 0; k < f.length; k++) idx.push(i); });
    for (const w of words) {
      let at = hay.indexOf(w);
      while (at >= 0) {
        for (let k = at; k < at + w.length && k < idx.length; k++) mark[idx[k]] = true;
        at = hay.indexOf(w, at + w.length);
      }
    }
    const out = [];
    let i = 0;
    while (i < chars.length) {
      let j = i;
      while (j < chars.length && mark[j] === mark[i]) j++;
      const part = chars.slice(i, j).join('');
      out.push(mark[i] ? el('mark', {}, part) : document.createTextNode(part));
      i = j;
    }
    const span = el('span', {});
    span.append(...out);
    return span;
  }

  // ---------- video posters (captured in the browser, cached by the server) ----------
  const posterQueue = [];
  let postersBusy = 0;
  function queuePoster(p, f, container) {
    posterQueue.push({ p, f, container });
    pumpPosters();
  }
  function pumpPosters() {
    while (postersBusy < 2 && posterQueue.length) {
      const job = posterQueue.shift();
      if (!job.container.isConnected) continue;
      postersBusy++;
      capturePoster(job).finally(() => { postersBusy--; pumpPosters(); });
    }
  }
  // grabFrame resolves to a JPEG of a frame about a third in (at most 1 s), or null.
  function grabFrame(src) {
    return new Promise((resolve) => {
      const v = document.createElement('video');
      v.muted = true; v.preload = 'metadata'; v.playsInline = true;
      let done = false;
      const finish = (blob) => { if (done) return; done = true; clearTimeout(timer); v.removeAttribute('src'); v.load(); resolve(blob || null); };
      const timer = setTimeout(() => finish(null), 20000);
      v.onloadedmetadata = () => { v.currentTime = Math.min(1, (v.duration || 2) / 3); };
      v.onseeked = () => {
        try {
          const scale = Math.min(1, 640 / Math.max(v.videoWidth, v.videoHeight));
          const w = Math.round(v.videoWidth * scale), h = Math.round(v.videoHeight * scale);
          if (!w || !h) throw new Error('no frame');
          const c = el('canvas', { width: w, height: h });
          c.getContext('2d').drawImage(v, 0, 0, w, h);
          c.toBlob((blob) => finish(blob), 'image/jpeg', 0.8);
        } catch { finish(null); }
      };
      v.onerror = () => finish(null);
      v.src = src;
    });
  }
  const savePoster = (p, blob) =>
    fetch(`/api/thumb?path=${q(p)}`, { method: 'POST', headers: { 'X-AV': '1', 'Content-Type': 'image/jpeg' }, body: blob }).catch(() => {});
  async function capturePoster({ p, f, container }) {
    const blob = await grabFrame(contentURL(p));
    if (!blob) return;
    const img = el('img', { alt: '', draggable: 'false', 'data-of': p, 'data-v': f.mtime });
    const url = URL.createObjectURL(blob);
    img.onload = () => { img.classList.add('ok'); URL.revokeObjectURL(url); };
    if (container.isConnected) { img.src = url; container.append(img); } else URL.revokeObjectURL(url);
    savePoster(p, blob);
  }
  // Posters for uploaded videos come from the file still on this device, so
  // the video is never downloaded back and its tile has a picture at once.
  let uploadPosters = Promise.resolve();
  function posterFromUpload(file, path) {
    if (kindOf(file.name) !== 'video') return;
    uploadPosters = uploadPosters.then(async () => {
      const url = URL.createObjectURL(file);
      try {
        const blob = await grabFrame(url);
        if (blob) await savePoster(path, blob);
      } finally { URL.revokeObjectURL(url); }
    });
  }

  // ---------- photos timeline ----------
  let media = [];
  let photoFilter = 'all';
  let photoList = [];
  let photoShown = 0;
  let photoObserver;
  let mediaKey = '';
  async function loadPhotos() {
    document.title = 'Photos · ' + window.avTheme.name();
    let d;
    try { d = await api('GET', '/api/media'); } catch (e) { return toast(e.message, true); }
    const key = new Date().toDateString() + JSON.stringify(d.items);
    if (key === mediaKey) return; // already on the page
    mediaKey = key;
    media = d.items;
    if (selected.size && ticking() === 'timeline') { // gone meanwhile
      const there = new Set(media.map((m) => m.path));
      for (const p of selected) if (!there.has(p)) selected.delete(p);
      updateSelbar();
    }
    const keep = new Set(media.map(photoKey));
    for (const k of phOf.keys()) if (!keep.has(k)) phOf.delete(k);
    renderPhotos();
  }
  // Every photo keeps its element, so another filter or a new upload only moves
  // them: no picture is loaded twice.
  const phOf = new Map();
  let dayCount = new Map();
  function renderPhotos() {
    photoList = media.filter((m) => photoFilter === 'all' || m.kind === (photoFilter === 'img' ? 'image' : 'video'));
    const nImg = media.filter((m) => m.kind === 'image').length;
    $('photos-count').textContent = `${nImg} photo${nImg === 1 ? '' : 's'} · ${media.length - nImg} video${media.length - nImg === 1 ? '' : 's'}`;
    $('photos-empty').classList.toggle('hidden', photoList.length > 0);
    $('photos-empty').querySelector('h3').textContent = { all: 'No photos or videos yet', img: 'No photos yet', vid: 'No videos yet' }[photoFilter];
    dayCount = new Map();
    for (const m of photoList) { m.day = photoDay(m); dayCount.set(m.day, (dayCount.get(m.day) || 0) + 1); }
    $('timeline').replaceChildren();
    photoShown = 0;
    if (photoObserver) photoObserver.disconnect();
    photoObserver = new IntersectionObserver((es) => { if (es.some((x) => x.isIntersecting)) morePhotos(); }, { rootMargin: '1200px' });
    photoObserver.observe($('timeline-more'));
    morePhotos();
  }
  const photoDay = (m) => { // today's on their own, then by month
    const d = new Date(m.mtime * 1000);
    return d.toDateString() === new Date().toDateString() ? 'Today' : monthFmt.format(d);
  };
  const photoKey = (m) => m.path + '|' + m.mtime + '|' + m.size;
  function photoBox(m) {
    const key = photoKey(m);
    let ph = phOf.get(key);
    if (ph) { ph._m = m; ph.classList.toggle('sel', selected.has(m.path)); return ph; }
    ph = el('div', { class: 'ph', title: m.name }, iconFor(m.name, false));
    ph._m = m;
    addPreview(ph, m, m.path);
    wirePick(ph, m, () => openViewer(photoList, photoList.indexOf(ph._m)));
    ph.oncontextmenu = (e) => {
      e.preventDefault();
      openMenu(e.clientX, e.clientY, [
        ...photoMenu(m),
        '-',
        { icon: 'trash-2', label: 'Delete', danger: true, run: () => deletePaths([m.path]) },
      ]);
    };
    phOf.set(key, ph);
    return ph;
  }
  const photoMenu = (m) => [
    canEditMedia(m.name) && { icon: 'sliders-horizontal', label: 'Edit', run: () => editMedia([m]) },
    { icon: 'folder-input', label: 'Show in folder', run: () => { location.hash = filesHash(parent(m.path)); } },
    { icon: 'download', label: 'Download', run: () => download(m, m.path) },
    { icon: 'book-image', label: 'Add to album…', run: () => addToAlbum([m.path]) },
    { icon: 'folder-input', label: 'Move to…', run: () => pickAndMove([m.path]) },
    { icon: 'copy', label: 'Copy to…', run: () => pickAndCopy([m.path]) },
    { icon: 'check', label: selected.has(m.path) ? 'Deselect' : 'Select', run: () => toggleSel(m.path) },
  ];
  // A photo with its tick. Once something is ticked a tap anywhere on a photo
  // ticks it too; Shift ticks everything in between.
  function wirePick(ph, m, open) {
    ph.dataset.path = m.path;
    ph.classList.toggle('sel', selected.has(m.path));
    const tick = el('span', { class: 'tick', title: 'Select' }, icon('check'));
    ph.append(tick);
    ph.onclick = (e) => {
      if (tick.contains(e.target) || selected.size || e.ctrlKey || e.metaKey) return toggleSel(m.path, e.shiftKey);
      lastClicked = m.path;
      open();
    };
  }
  function morePhotos() {
    const tl = $('timeline');
    const end = Math.min(photoList.length, photoShown + 240);
    let lastMonth = tl.lastElementChild;
    for (let i = photoShown; i < end; i++) {
      const m = photoList[i];
      if (!lastMonth || lastMonth.dataset.key !== m.day) {
        const all = el('button', { type: 'button', class: 'day-tick', title: 'Select all of ' + m.day, 'aria-label': 'Select all of ' + m.day }, icon('check'));
        all.onclick = () => {
          const list = dayItems(m.day), on = !list.every((x) => selected.has(x.path));
          for (const x of list) { if (on) selected.add(x.path); else selected.delete(x.path); }
          refreshSel();
        };
        lastMonth = el('section', { class: 'month', 'data-key': m.day }, el('h2', {}, all, m.day, el('span', {}, String(dayCount.get(m.day)))), el('div', { class: 'mgrid' }));
        tl.append(lastMonth);
      }
      lastMonth.lastElementChild.append(photoBox(m));
    }
    photoShown = end;
    if (selected.size) markDays();
  }
  for (const [id, f] of [['ph-all', 'all'], ['ph-img', 'img'], ['ph-vid', 'vid']]) {
    $(id).onclick = () => {
      photoFilter = f;
      if (selected.size) { selected.clear(); refreshSel(); }
      document.querySelectorAll('#ph-filter button').forEach((b) => b.classList.toggle('on', b.id === id));
      turn({ out: $('ph-timeline'), load: renderPhotos, same: true, swap: () => {} });
    };
  }

  // ---------- albums ----------
  let albumNow = null;
  let photoPanel = ''; // the one showing
  function photoTab(t, load) {
    $('ph-tabs').querySelectorAll('a').forEach((a) => a.classList.toggle('on', a.dataset.t === t || (t === 'album' && a.dataset.t === 'albums')));
    $('ph-filter').classList.toggle('hidden', t !== 'timeline');
    $('alb-new').classList.toggle('hidden', t !== 'albums');
    $('alb-menu').classList.toggle('hidden', t !== 'album');
    if (t !== 'album') $('photos-title').textContent = 'Photos';
    if (t !== 'map' && mapState) mapState.stop();
    const old = photoPanel;
    const swap = () => {
      photoPanel = t;
      for (const id of ['timeline', 'albums', 'album', 'map']) {
        $('ph-' + id).classList.toggle('hidden', id !== t);
        $('ph-' + id).classList.remove('leaving');
      }
    };
    // the map measures its box, so it starts once that is on the screen
    const early = t === 'map' ? () => {} : load, late = t === 'map' ? load : () => {};
    if (view === 'photos' && shownView === 'photos' && old && old !== t) {
      turn({ out: $('ph-' + old), load: early, swap: () => { swap(); late(); } });
      return;
    }
    swap();
    go('photos', early, { onScreen: late });
  }
  // latest() numbers the requests of a list: an answer that comes after a newer
  // one was asked for is dropped, or it would show old entries again.
  const asked = {};
  function latest(what) {
    const n = asked[what] = (asked[what] || 0) + 1;
    return () => asked[what] === n;
  }
  async function loadAlbums() {
    document.title = 'Albums · ' + window.avTheme.name();
    const mine = latest('albums');
    let d;
    try { d = await api('GET', '/api/albums'); } catch (e) { return toast(e.message, true); }
    if (!mine() || location.hash !== '#/photos/albums') return;
    $('photos-count').textContent = `${d.albums.length} album${d.albums.length === 1 ? '' : 's'}`;
    $('albums-empty').classList.toggle('hidden', d.albums.length > 0);
    $('albums').replaceChildren(...d.albums.map((a) => {
      const cover = el('div', { class: 'ph' }, icon('book-image'));
      if (a.cover) addPreview(cover, { name: base(a.cover), mtime: a.coverTime || 0, size: a.coverSize || 0 }, a.cover);
      return el('a', { class: 'album', href: '#/photos/albums/' + a.id }, cover,
        el('div', { class: 'name' }, a.name), el('div', { class: 'muted small' }, `${a.count} item${a.count === 1 ? '' : 's'}`));
    }));
  }
  async function newAlbum(paths) {
    const v = await modal({ title: 'New album', fields: [{ id: 'name', label: 'Name', value: '' }], ok: 'Create' });
    if (!v || !v.name.trim()) return null;
    try {
      const a = await api('POST', '/api/albums', { name: v.name.trim(), paths: paths || [] });
      return a;
    } catch (e) { toast(e.message, true); return null; }
  }
  $('alb-new').onclick = async () => { if (await newAlbum()) loadAlbums(); };
  async function addToAlbum(paths) {
    let d;
    try { d = await api('GET', '/api/albums'); } catch (e) { return toast(e.message, true); }
    const n = `${paths.length} item${paths.length === 1 ? '' : 's'}`;
    if (!d.albums.length) {
      const a = await newAlbum(paths);
      if (a) toast(`Added ${n} to ${a.name}`, false, { label: 'Open', run: () => { location.hash = '#/photos/albums/' + a.id; } });
      return;
    }
    const v = await modal({ title: 'Add ' + n + ' to an album', fields: [{ id: 'album', label: 'Album', type: 'select', value: String(d.albums[0].id),
      options: d.albums.map((a) => [String(a.id), a.name]).concat([['new', 'New album…']]) }], ok: 'Add' });
    if (!v) return;
    if (v.album === 'new') {
      const a = await newAlbum(paths);
      if (a) toast(`Added ${n} to ${a.name}`, false, { label: 'Open', run: () => { location.hash = '#/photos/albums/' + a.id; } });
      return;
    }
    try {
      await api('POST', `/api/albums/${v.album}/items`, { paths });
      const a = d.albums.find((x) => String(x.id) === v.album);
      toast(`Added ${n} to ${a.name}`, false, { label: 'Open', run: () => { location.hash = '#/photos/albums/' + a.id; } });
    } catch (e) { toast(e.message, true); }
  }
  async function loadAlbum(id) {
    const mine = latest('album');
    let d;
    try { d = await api('GET', '/api/albums/' + id); } catch (e) { toast(e.message, true); location.hash = '#/photos/albums'; return; }
    if (!mine() || location.hash !== '#/photos/albums/' + id) return; // left meanwhile
    albumNow = d;
    document.title = d.name + ' · ' + window.avTheme.name();
    $('photos-title').textContent = d.name;
    $('photos-count').replaceChildren(el('a', { class: 'link', href: '#/photos/albums' }, 'Albums'), ` · ${d.items.length} item${d.items.length === 1 ? '' : 's'}`);
    $('album-empty').classList.toggle('hidden', d.items.length > 0);
    $('album-grid').replaceChildren(...d.items.map((m, i) => {
      const ph = el('div', { class: 'ph', title: m.name }, iconFor(m.name, false));
      addPreview(ph, m, m.path);
      wirePick(ph, m, () => openViewer(d.items, i));
      ph.oncontextmenu = (e) => {
        e.preventDefault();
        openMenu(e.clientX, e.clientY, [
          ...photoMenu(m),
          { icon: 'image', label: 'Use as cover', run: async () => { try { await api('POST', '/api/albums/' + id, { cover: m.path }); toast('Cover set'); } catch (err) { toast(err.message, true); } } },
          '-',
          { icon: 'x', label: 'Remove from album', run: async () => {
            try { await api('POST', `/api/albums/${id}/items`, { paths: [m.path], remove: true }); loadAlbum(id); } catch (err) { toast(err.message, true); }
          } },
          { icon: 'trash-2', label: 'Delete', danger: true, run: () => deletePaths([m.path]) },
        ]);
      };
      return ph;
    }));
    updateSelbar();
  }
  $('alb-menu').onclick = () => menuFrom($('alb-menu'), [
    { icon: 'pencil', label: 'Rename album', run: async () => {
      const v = await modal({ title: 'Rename album', fields: [{ id: 'name', label: 'Name', value: albumNow.name }], ok: 'Rename' });
      if (!v || !v.name.trim()) return;
      try { await api('POST', '/api/albums/' + albumNow.id, { name: v.name.trim() }); loadAlbum(albumNow.id); } catch (e) { toast(e.message, true); }
    } },
    { icon: 'download', label: 'Download all (.zip)', run: () => { location.href = '/api/files/zip?' + albumNow.items.map((m) => 'p=' + q(m.path)).join('&'); } },
    '-',
    { icon: 'trash-2', label: 'Delete album', danger: true, run: async () => {
      const v = await modal({ title: 'Delete the album “' + albumNow.name + '”?', text: 'The photos stay where they are; only the album goes.', ok: 'Delete album', danger: true });
      if (!v) return;
      try { await api('DELETE', '/api/albums/' + albumNow.id); location.hash = '#/photos/albums'; } catch (e) { toast(e.message, true); }
    } },
  ]);

  // ---------- photo and video editor (edit.js) ----------
  const canEditMedia = (name) => (kindOf(name) === 'image' && ext(name) !== 'gif') || (kindOf(name) === 'video' && !!meInfo.video);
  let studio = null;
  // editMedia opens the editor: several photos get the same changes, videos
  // are edited one at a time.
  function editMedia(items) {
    const pics = items.filter((f) => kindOf(f.name) === 'image');
    const vids = items.length - pics.length;
    if (!pics.length && vids > 1) return toast('Videos are edited one at a time: select just one', true);
    if (pics.length && vids) toast('Videos are edited one at a time: only the photos are opened');
    if (!studio) {
      studio = window.avStudio({ $, el, icon, api, toast, modal, reveal, isOpen, menuFrom, ext, base, parent, join, q, contentURL, thumbURL, fmtSize, calm, playable, retention: keepsOld,
        done: (paths) => { if (selected.size) { selected.clear(); refreshSel(); } mediaKey = ''; refreshCurrent(); loadMe().catch(() => {}); return paths; } });
    }
    if (pics.length) studio.photos(pics); else studio.video(items[0]);
  }
  // whether a replaced file is kept under Versions
  async function keepsOld() {
    try { return (await api('GET', '/api/me/retention')).mode !== 'off'; } catch { return true; }
  }
  // playable makes sure there is a copy of a video this browser can show, and
  // tells how far it is. It stops asking when alive() says so.
  async function playable(f, tell, alive) {
    for (let n = 0; ; n++) {
      const st = await api('POST', '/api/video/play?path=' + q(f.path));
      if (!alive()) return null;
      if (st.state === 'ready') return '/api/video/play?path=' + q(f.path) + '&v=' + f.mtime + '-' + (f.size || 0);
      if (st.state === 'failed') throw new Error(st.error);
      tell(st);
      await nap(!n ? 300 : st.state === 'waiting' ? 2000 : 900);
      if (!alive()) return null;
    }
  }

  // ---------- photo map ----------
  // A small map of OpenStreetMap tiles with the photos that carry a GPS
  // position, grouped when they sit close together.
  let mapState = null;
  const TILE = 256;
  const lon2x = (lon, z) => (lon + 180) / 360 * TILE * 2 ** z;
  const lat2y = (lat, z) => { const r = lat * Math.PI / 180; return (1 - Math.log(Math.tan(r) + 1 / Math.cos(r)) / Math.PI) / 2 * TILE * 2 ** z; };
  async function loadMap() {
    document.title = 'Map · ' + window.avTheme.name();
    $('photos-count').textContent = 'Reading where photos were taken…';
    $('map-note').textContent = '';
    let d;
    try { d = await api('GET', '/api/places'); } catch (e) { return toast(e.message, true); }
    const pts = d.items.map((m) => ({ ...m, kind: 'image', size: 0 }));
    $('photos-count').textContent = `${pts.length} of ${d.photos} JPEG photo${d.photos === 1 ? '' : 's'} have a location`;
    $('map-note').textContent = 'Photos show up here when the camera saved where they were taken (most phones do, if location is on for the camera). Only JPEG photos for now. Map pictures are loaded from OpenStreetMap; your photos and their places stay on your Pi.';
    startMap(pts);
  }
  function startMap(pts) {
    const box = $('map'), tiles = box.querySelector('.map-tiles'), marks = box.querySelector('.map-marks');
    const st = { z: 2, cx: 0, cy: 0, pts, tiles: new Map(), stopped: false };
    if (mapState) mapState.stop();
    mapState = st;
    const W = () => box.clientWidth, H = () => box.clientHeight;
    // fit all photos
    if (pts.length) {
      const lats = pts.map((p) => p.lat), lons = pts.map((p) => p.lon);
      const [a, b, c, e] = [Math.min(...lats), Math.max(...lats), Math.min(...lons), Math.max(...lons)];
      let z = 16;
      while (z > 1 && (lon2x(e, z) - lon2x(c, z) > W() - 80 || lat2y(a, z) - lat2y(b, z) > H() - 80)) z--;
      st.z = z;
      st.cx = (lon2x(c, z) + lon2x(e, z)) / 2;
      st.cy = (lat2y(a, z) + lat2y(b, z)) / 2;
    } else { st.cx = lon2x(10, 2); st.cy = lat2y(30, 2); }
    function draw() {
      if (st.stopped) return;
      const n = 2 ** st.z, w = W(), h = H();
      const ox = st.cx - w / 2, oy = st.cy - h / 2;
      const want = new Set();
      for (let tx = Math.floor(ox / TILE); tx <= Math.floor((ox + w) / TILE); tx++) {
        for (let ty = Math.max(0, Math.floor(oy / TILE)); ty <= Math.min(n - 1, Math.floor((oy + h) / TILE)); ty++) {
          const wx = ((tx % n) + n) % n;
          const key = `${st.z}/${wx}/${ty}/${tx}`;
          want.add(key);
          let img = st.tiles.get(key);
          if (!img) {
            img = el('img', { alt: '', draggable: 'false', referrerpolicy: 'strict-origin-when-cross-origin' });
            img.onload = () => img.classList.add('ok');
            img.src = `https://tile.openstreetmap.org/${st.z}/${wx}/${ty}.png`;
            st.tiles.set(key, img);
            tiles.append(img);
          }
          img.style.transform = `translate(${tx * TILE - ox}px, ${ty * TILE - oy}px)`;
        }
      }
      for (const [k, img] of st.tiles) if (!want.has(k)) { img.remove(); st.tiles.delete(k); }
      // group photos within ~70px
      const cells = new Map();
      for (const p of st.pts) {
        const x = lon2x(p.lon, st.z) - ox, y = lat2y(p.lat, st.z) - oy;
        if (x < -60 || y < -60 || x > w + 60 || y > h + 60) continue;
        const k = Math.floor(x / 70) + ',' + Math.floor(y / 70);
        const c = cells.get(k);
        if (c) { c.items.push(p); } else cells.set(k, { x, y, items: [p] });
      }
      marks.replaceChildren(...[...cells.values()].map((c) => {
        c.items.sort((a, b) => (b.taken || b.mtime) - (a.taken || a.mtime));
        const top = c.items[0];
        const m = el('button', { class: 'map-pin', title: c.items.length > 1 ? `${c.items.length} photos` : top.name });
        m.style.transform = `translate(${c.x - 28}px, ${c.y - 64}px)`;
        const img = el('img', { alt: '', draggable: 'false', src: thumbURL(top.path, top) });
        m.append(img);
        if (c.items.length > 1) m.append(el('span', { class: 'map-count' }, String(c.items.length)));
        m.onclick = (e) => { e.stopPropagation(); if (!st.moved) openViewer(c.items, 0); };
        return m;
      }));
    }
    function zoomAt(dz, px, py) {
      const z = Math.max(1, Math.min(18, st.z + dz));
      if (z === st.z) return;
      const k = 2 ** (z - st.z);
      const ox = st.cx - W() / 2 + px, oy = st.cy - H() / 2 + py;
      st.cx = ox * k - px + W() / 2;
      st.cy = oy * k - py + H() / 2;
      st.z = z;
      for (const img of st.tiles.values()) img.remove();
      st.tiles.clear();
      draw();
    }
    const ptrs = new Map();
    let pinch = 0;
    box.onpointerdown = (e) => {
      if (e.target.closest('.map-zoom, .map-attr')) return;
      ptrs.set(e.pointerId, { x: e.clientX, y: e.clientY });
      st.moved = false;
      if (ptrs.size === 2) { const [a, b] = [...ptrs.values()]; pinch = Math.hypot(a.x - b.x, a.y - b.y); }
    };
    box.onpointermove = (e) => {
      const p = ptrs.get(e.pointerId);
      if (!p) return;
      if (ptrs.size === 1) {
        const dx = e.clientX - p.x, dy = e.clientY - p.y;
        if (!st.moved && Math.hypot(dx, dy) < 4) return;
        if (!st.moved) box.setPointerCapture(e.pointerId);
        st.moved = true;
        st.cx -= dx; st.cy -= dy;
        p.x = e.clientX; p.y = e.clientY;
        draw();
      } else if (ptrs.size === 2) {
        p.x = e.clientX; p.y = e.clientY;
        const [a, b] = [...ptrs.values()];
        const d = Math.hypot(a.x - b.x, a.y - b.y);
        st.moved = true;
        if (pinch && Math.abs(Math.log2(d / pinch)) >= 0.7) {
          const r = box.getBoundingClientRect();
          zoomAt(d > pinch ? 1 : -1, (a.x + b.x) / 2 - r.left, (a.y + b.y) / 2 - r.top);
          pinch = d;
        }
      }
    };
    const up = (e) => { ptrs.delete(e.pointerId); if (ptrs.size < 2) pinch = 0; };
    box.onpointerup = box.onpointercancel = up;
    let wheelAt = 0;
    box.onwheel = (e) => {
      e.preventDefault();
      if (Date.now() - wheelAt < 180) return;
      wheelAt = Date.now();
      const r = box.getBoundingClientRect();
      zoomAt(e.deltaY < 0 ? 1 : -1, e.clientX - r.left, e.clientY - r.top);
    };
    box.ondblclick = (e) => { const r = box.getBoundingClientRect(); zoomAt(1, e.clientX - r.left, e.clientY - r.top); };
    $('map-in').onclick = () => zoomAt(1, W() / 2, H() / 2);
    $('map-out').onclick = () => zoomAt(-1, W() / 2, H() / 2);
    const ro = new ResizeObserver(draw);
    ro.observe(box);
    st.stop = () => { st.stopped = true; ro.disconnect(); for (const img of st.tiles.values()) img.remove(); st.tiles.clear(); marks.replaceChildren(); };
    draw();
  }

  // The Android app asks this first when you press Back: it closes what is on
  // top. false: nothing was open, so the app goes a page back.
  window.avBack = () => {
    const dlg = [...document.querySelectorAll('dialog[open]')].pop();
    if (menuOpen()) closeMenu();
    else if (dlg) dlg.close('');
    else if (isOpen($('viewer'))) closeViewer();
    else if (studio && studio.isOpen()) studio.close();
    else if (isOpen($('editor'))) closeEditor();
    else if (selected.size) { selected.clear(); refreshSel(); }
    else return false;
    return true;
  };

  // ---------- viewer ----------
  let vItems = [];
  let vIndex = 0;
  const EASE = 'cubic-bezier(.2, .8, .2, 1)';
  const VIDEO_WAIT = 280; // the film loads once the picture has landed
  let flying = null, pressed = null, vMedia = null, peek = null;
  document.addEventListener('click', (e) => { pressed = e.target; }, true);

  // The preview of an item on the page behind, if you can see it: the picture
  // grows out of it and goes back into it.
  function thumbOf(path) {
    const near = pressed && pressed.isConnected && pressed.closest('.tile, .ph, .row, .map-pin');
    const seen = (i) => {
      if (!i || !i.naturalWidth || !i.offsetWidth) return false;
      const r = i.getBoundingClientRect();
      return r.bottom > 60 && r.top < innerHeight - 20 && r.right > 0 && r.left < innerWidth;
    };
    const all = [...document.querySelectorAll(`#content img[data-of="${CSS.escape(path)}"]`)].filter(seen);
    if (near && near.classList.contains('map-pin')) { const i = near.querySelector('img'); return seen(i) ? i : null; }
    return all.find((i) => near && near.contains(i)) || all[0] || null;
  }
  // How big a picture really is. Asked for as soon as you point at a preview or
  // touch it, so it is known when the click comes and the picture can fly
  // straight to its final size.
  const sizes = new Map(); // path|mtime -> {w, h} | a promise of it | null: unknown
  const PREVIEW = 2048; // the sharp picture is never bigger than this
  function askSize(path, mtime) {
    const k = path + '|' + mtime;
    if (sizes.has(k) || !THUMBABLE.includes(ext(path))) return sizes.get(k);
    const job = fetch('/api/size?path=' + q(path) + '&v=' + mtime).then((r) => (r.ok ? r.json() : null)).catch(() => null)
      .then((d) => { sizes.set(k, d); return d; });
    sizes.set(k, job);
    return job;
  }
  const knownSize = (f) => {
    const d = sizes.get(f.path + '|' + f.mtime);
    if (!d || !d.w) return null;
    const k = ext(f.name) === 'gif' ? 1 : Math.min(1, PREVIEW / Math.max(d.w, d.h));
    return { w: d.w * k, h: d.h * k };
  };
  for (const ev of ['pointerover', 'pointerdown']) {
    document.addEventListener(ev, (e) => {
      const box = e.target.closest && e.target.closest('.tile, .ph, .row');
      const i = box && box.querySelector('img[data-of]');
      if (i) askSize(i.dataset.of, i.dataset.v);
    }, { passive: true });
  }

  // fly moves a picture between its thumbnail and its place on the stage. The
  // frame and the picture in it are only scaled, which the graphics chip does
  // by itself, and the crop of the thumbnail opens up on the way.
  function fly(pic, from, to, big, done) {
    const box = el('div', { class: 'v-fly' }, pic);
    let run = 0, over = false;
    const end = () => { if (over) return; over = true; if (flying === me) flying = null; done(); box.remove(); };
    const go = (from, to, big, ms) => {
      const n = ++run, outer = [], inner = [];
      box.style.width = big.width + 'px';
      box.style.height = big.height + 'px';
      for (let i = 0; i <= 24; i++) {
        const t = 1 - (1 - i / 24) ** 3, at = (k) => from[k] + (to[k] - from[k]) * t;
        const sx = at('width') / big.width, sy = at('height') / big.height, k = Math.max(sx, sy);
        outer.push({ transform: `translate(${at('left')}px, ${at('top')}px) scale(${sx}, ${sy})` });
        inner.push({ transform: `scale(${k / sx}, ${k / sy})` });
      }
      for (const a of [...box.getAnimations(), ...pic.getAnimations()]) a.cancel();
      const o = { duration: ms, easing: 'linear', fill: 'both' };
      pic.animate(inner, o);
      box.animate(outer, o).onfinish = () => { if (n === run) end(); };
    };
    // aim: the place it flies to turned out to be another; it bends there from
    // where it is now
    const me = { end, aim: (to) => go(box.getBoundingClientRect(), to, to, 240) };
    $('viewer').append(box);
    go(from, to, big, 300);
    flying = me;
  }
  const land = () => { if (flying) flying.end(); };

  let opening = 0;
  async function openViewer(items, index) {
    if (index < 0) return;
    const f = items[index], n = ++opening;
    if (kindOf(f.name) === 'image' && !calm.matches) {
      const d = askSize(f.path, f.mtime);
      if (d && d.then) { await Promise.race([d, nap(120)]); if (n !== opening) return; }
    }
    land();
    const v = $('viewer');
    vItems = items;
    vIndex = index;
    const thumb = calm.matches ? null : thumbOf(f.path);
    const from = thumb && thumb.getBoundingClientRect();
    // without its scrollbar the page would jump to the right
    const wide = document.body.offsetWidth;
    document.documentElement.classList.add('viewing');
    document.body.style.overflow = 'hidden';
    document.body.style.paddingRight = document.body.offsetWidth - wide + 'px';
    reveal(v, true);
    v.focus({ preventScroll: true });
    renderViewer(thumb);
    const node = vMedia;
    if (!thumb || !node || !node.classList.contains('sized')) return;
    const to = node.getBoundingClientRect();
    if (!to.width || !to.height) return;
    node.style.animation = 'none';
    node.style.visibility = 'hidden';
    thumb.style.visibility = 'hidden';
    fly(el('img', { alt: '', src: thumb.currentSrc || thumb.src }), from, to, to, () => { node.style.visibility = ''; thumb.style.visibility = ''; });
  }
  function closeViewer() {
    const v = $('viewer');
    opening++;
    if (!isOpen(v)) return;
    land();
    const node = vMedia, f = vItems[vIndex];
    const from = node && node.isConnected && node.getBoundingClientRect();
    document.documentElement.classList.remove('viewing');
    document.body.style.overflow = '';
    document.body.style.paddingRight = '';
    const thumb = f && from && from.width && node.classList.contains('sized') && !calm.matches ? thumbOf(f.path) : null;
    let pic = null;
    if (thumb) {
      if (node.tagName === 'VIDEO' && node.readyState >= 2 && node.videoWidth) { // the frame you stopped at
        const k = Math.min(1, 960 / Math.max(node.videoWidth, node.videoHeight));
        pic = el('canvas', { width: Math.round(node.videoWidth * k), height: Math.round(node.videoHeight * k) });
        try { pic.getContext('2d').drawImage(node, 0, 0, pic.width, pic.height); } catch { pic = null; }
      }
      if (!pic) pic = el('img', { alt: '', src: node.tagName === 'IMG' && node.complete && node.naturalWidth ? node.currentSrc : thumb.currentSrc });
    }
    const stage = $('v-stage');
    zoomStart(null);
    vMedia = peek = null;
    if (node && node.pause) node.pause();
    if (!pic && !calm.matches) { // no preview to go back to: fade away
      reveal(v, false);
      setTimeout(() => { if (!isOpen(v)) stage.replaceChildren(); }, 180);
      return;
    }
    stage.replaceChildren();
    reveal(v, false);
    if (!pic) return;
    clearTimeout(v._leave); // hidden when the picture has landed
    thumb.style.visibility = 'hidden';
    fly(pic, from, thumb.getBoundingClientRect(), from, () => {
      thumb.style.visibility = '';
      v.classList.add('hidden');
      v.classList.remove('closing');
    });
  }

  // The size of a picture follows from its shape (--ar) and the stage, so it is
  // right from the first moment, whatever has loaded, and when the phone turns.
  function shape(node, w, h, max) {
    if (!w || !h) return;
    node.style.setProperty('--ar', w / h);
    node.style.setProperty('--max', max ? max + 'px' : '100cqw');
    node.classList.add('sized');
  }
  // picture makes the element for a photo: the thumbnail is its background until
  // the sharp one is decoded, so nothing blinks or changes size.
  function picture(f, thumb) {
    const p = f.path, e = ext(f.name);
    const node = el('img', { alt: '', draggable: 'false', decoding: 'async' });
    node._f = f;
    const small = THUMBABLE.includes(e) && e !== 'gif';
    const spin = node._spin = el('div', { class: 'spinner' });
    const real = knownSize(f);
    if (real) shape(node, real.w, real.h, real.w);
    const under = (i) => {
      if (node._sharp) return;
      node.style.backgroundImage = `url("${i.currentSrc || i.src}")`;
      if (real) return;
      // a thumbnail smaller than thumbnails get is the whole picture
      shape(node, i.naturalWidth, i.naturalHeight, small && Math.max(i.naturalWidth, i.naturalHeight) >= 480 ? 0 : i.naturalWidth);
    };
    if (thumb) under(thumb);
    else if (small) { const t = new Image(); t.onload = () => under(t); t.src = thumbURL(p, f); }
    node.onload = () => {
      node._sharp = true;
      const w = node.naturalWidth, h = node.naturalHeight;
      if (!node._full) {
        const was = node.isConnected && node.offsetWidth;
        shape(node, w || 1000, h || 1000, w);
        const now = was && node.offsetWidth; // a picture smaller than the screen settles to its own size
        if (now && Math.abs(was / now - 1) > 0.02 && !calm.matches) {
          if (flying && vMedia === node) flying.aim(node.getBoundingClientRect());
          else node.animate([{ scale: was / now }, { scale: 1 }], { duration: 260, easing: EASE });
        }
      }
      node.decode().catch(() => {}).then(() => { node.style.backgroundImage = ''; node.alt = f.name; spin.remove(); });
    };
    node.onerror = () => {
      if (small && !node._again) { node._again = true; node.src = contentURL(p); return; } // too big for the Pi
      spin.remove();
      const card = fileCard(f, p, 'This image format cannot be shown in your browser.');
      node._card = card;
      if (node.isConnected) node.replaceWith(card);
      if (vMedia === node) { land(); vMedia = card; zoomStart(null); }
    };
    node.src = small ? thumbURL(p, f, true) : contentURL(p);
    return node;
  }
  function renderViewer(thumb) {
    zoomStart(null);
    const f = vItems[vIndex];
    if (!f) return closeViewer();
    const p = f.path;
    $('v-name').textContent = f.name;
    $('v-meta').textContent = `${vIndex + 1} of ${vItems.length} · ${fmtSize(f.size)}` + (f.mtime ? ' · ' + dateTimeFmt.format(new Date(f.mtime * 1000)) : '');
    $('v-download').href = contentURL(p, true);
    $('v-open').href = contentURL(p);
    $('v-edit').classList.toggle('hidden', !editable(f) && !canEditMedia(f.name));
    $('v-edit').replaceChildren(icon(editable(f) ? 'square-pen' : 'sliders-horizontal'));
    $('v-star').classList.toggle('on', !!f.starred);
    $('v-star').title = f.starred ? 'Unstar' : 'Star';
    $('v-star').replaceChildren(icon(f.starred ? 'star-off' : 'star'));
    $('v-prev').classList.toggle('hidden', vIndex === 0);
    $('v-next').classList.toggle('hidden', vIndex >= vItems.length - 1);
    const stage = $('v-stage');
    const k = kindOf(f.name);
    const e = ext(f.name);
    let node;
    if (k === 'image') {
      node = peek && peek._f === f ? peek : picture(f, thumb);
      peek = null;
      if (node._card) node = node._card;
      stage.replaceChildren(...(node._sharp || !node._spin ? [] : [node._spin]), node);
      vMedia = node;
      if (node.tagName === 'IMG') zoomStart(node, f);
      setTimeout(() => { if (vMedia === node) { preloadNeighbour(vIndex + 1); preloadNeighbour(vIndex - 1); } }, 400);
      return;
    }
    peek = null;
    if (k === 'video') {
      node = el('video', { controls: true, autoplay: true, playsinline: true, preload: 'metadata', poster: thumb ? thumb.currentSrc || thumb.src : thumbURL(p, f) });
      if (thumb) shape(node, thumb.naturalWidth, thumb.naturalHeight, 1400);
      else { // its shape is not known yet: it comes in once it is
        node.classList.add('wait');
        for (const ev of ['loadeddata', 'error']) node.addEventListener(ev, () => node.classList.remove('wait'), { once: true });
        setTimeout(() => node.classList.remove('wait'), 2500);
      }
      node.onerror = () => node.replaceWith(fileCard(f, p, 'Your browser cannot play this video format. Download it to play it in VLC or another player.'));
      // A browser without an HEVC (H.265) decoder plays the sound but no picture.
      // iPhones record HEVC by default: the Pi makes a copy that plays everywhere.
      const vid = node;
      vid.addEventListener('loadedmetadata', () => shape(vid, vid.videoWidth, vid.videoHeight, 1400));
      setTimeout(() => { if (vid.isConnected && vMedia === vid) vid.src = contentURL(p); }, thumb && !calm.matches ? VIDEO_WAIT : 0);
      vid.addEventListener('loadeddata', () => { if (!vid.videoWidth) convert(f, vid, true); }, { once: true });
      if (meInfo.video) node.onerror = () => { if (!vid._made) convert(f, vid, false); };
    } else if (k === 'audio') {
      node = el('div', { class: 'v-file' }, iconFor(f.name), el('audio', { controls: true, autoplay: true, src: contentURL(p) }));
    } else if (k === 'pdf') {
      node = el('iframe', { src: contentURL(p), title: f.name });
    } else if (isMarkdown(f.name) && f.size < 2e6) {
      node = el('article', { class: 'md v-md' }, 'Loading…');
      fetch(contentURL(p)).then((r) => r.text())
        .then((t) => { node.replaceChildren(renderMD(t, p)); if (!node.childNodes.length) node.append(el('p', { class: 'muted' }, 'This note is empty.')); })
        .catch(() => { node.textContent = 'Could not load file.'; });
    } else if (k === 'text' && f.size < 2e6) {
      node = el('pre', { class: 'text' }, 'Loading…');
      fetch(contentURL(p)).then((r) => r.text()).then((t) => { node.textContent = t; }).catch(() => { node.textContent = 'Could not load file.'; });
    } else {
      node = fileCard(f, p, 'No preview for this file type.');
    }
    stage.replaceChildren(node);
    vMedia = node;
  }
  // convert swaps a video this browser can't show for a copy the Pi makes. It
  // is kept, so it only takes time once.
  async function convert(f, vid, sound) {
    if (!vid.isConnected || vMedia !== vid) return;
    const why = sound ? 'This video is HEVC (H.265), as iPhones record it, and this browser can\u2019t show that.' : 'This browser can\u2019t play this kind of video.';
    if (!meInfo.video) {
      vid.onerror = null;
      const card = fileCard(f, f.path, why + ' Download it to play it in VLC.');
      land(); vid.replaceWith(card); vMedia = card;
      return;
    }
    vid.pause();
    const bar = el('i'), text = el('div', { class: 'muted' }, 'Starting…');
    const box = el('div', { class: 'v-file v-convert' }, icon('film'), el('h3', {}, 'Making a copy that plays here'),
      el('div', { class: 'muted' }, why + ' Your original stays as it is, and next time it plays at once.'),
      el('div', { class: 'meter' }, bar), text,
      el('a', { class: 'btn', href: contentURL(f.path, true) }, icon('download'), 'Download the original'));
    land(); vid.replaceWith(box); vMedia = box;
    const began = Date.now(), alive = () => vMedia === box && isOpen($('viewer'));
    try {
      const url = await playable(f, (st) => {
        bar.style.width = Math.round(st.progress * 100) + '%';
        const left = st.progress > 0.04 ? (Date.now() - began) / 1000 * (1 / st.progress - 1) : 0;
        text.textContent = st.state === 'waiting' ? (Date.now() - began > 1500 ? 'Waiting for another video to finish…' : 'Starting…')
          : `${Math.round(st.progress * 100)}%` + (left ? ` · about ${left < 60 ? 'a minute' : Math.ceil(left / 60) + ' minutes'} left` : '');
      }, alive);
      if (!url) return;
      const v = el('video', { controls: true, autoplay: true, playsinline: true, src: url });
      v._made = true;
      v.addEventListener('loadedmetadata', () => shape(v, v.videoWidth, v.videoHeight, 1400));
      v.onerror = () => { const c = fileCard(f, f.path, 'This video can\u2019t be played here. Download it to play it in VLC.'); v.replaceWith(c); if (vMedia === v) vMedia = c; };
      box.replaceWith(v);
      vMedia = v;
    } catch (e) {
      if (!alive()) return;
      const card = fileCard(f, f.path, 'It could not be converted: ' + e.message + '. Download it to play it in VLC.');
      box.replaceWith(card); vMedia = card;
    }
  }
  function fileCard(f, p, msg) {
    return el('div', { class: 'v-file' }, iconFor(f.name), el('h3', {}, f.name), el('div', { class: 'muted' }, msg),
      el('a', { class: 'btn primary', href: contentURL(p, true) }, icon('download'), 'Download ' + fmtSize(f.size)));
  }
  function preloadNeighbour(i) {
    const n = vItems[i];
    if (n) askSize(n.path, n.mtime);
    if (n && kindOf(n.name) === 'image' && THUMBABLE.includes(ext(n.name)) && ext(n.name) !== 'gif') new Image().src = thumbURL(n.path, n, true);
  }
  // vGo slides to the item before or after; dx is how far a finger has already
  // moved it.
  function vGo(d, dx = 0) {
    const n = vIndex + d;
    if (n < 0 || n >= vItems.length) return;
    land();
    const stage = $('v-stage'), old = vMedia, ready = peek;
    vIndex = n;
    renderViewer();
    if (!vMedia || calm.matches) return;
    const w = stage.clientWidth + 24, o = { duration: dx ? 220 : 300, easing: EASE };
    const slide = (node, a, b) => { node.getAnimations().forEach((x) => x.cancel()); node.style.translate = ''; return node.animate([{ translate: a + 'px 0' }, { translate: b + 'px 0' }], o); };
    if (ready && ready !== vMedia) ready.remove();
    slide(vMedia, d * w + dx, 0);
    if (old && old !== vMedia) {
      if (old.pause) old.pause();
      old.classList.add('v-old');
      stage.prepend(old);
      slide(old, dx, -d * w).onfinish = () => old.remove();
      setTimeout(() => old.remove(), 400);
    }
  }
  $('v-prev').onclick = () => vGo(-1);
  $('v-next').onclick = () => vGo(1);
  $('v-close').onclick = closeViewer;
  $('v-stage').addEventListener('click', (e) => { if (e.target === $('v-stage')) closeViewer(); });
  $('v-delete').onclick = async () => {
    const f = vItems[vIndex];
    if (!(await deletePaths([f.path]))) return;
    vItems.splice(vIndex, 1);
    if (vIndex >= vItems.length) vIndex = vItems.length - 1;
    if (!vItems.length) closeViewer(); else renderViewer();
  };
  $('v-versions').onclick = () => openVersions(vItems[vIndex]);
  $('v-edit').onclick = () => {
    const f = vItems[vIndex];
    closeViewer();
    if (editable(f)) openEditor(f); else editMedia([f]);
  };
  $('v-star').onclick = async () => {
    const f = vItems[vIndex];
    if (await setStar(f, !f.starred)) {
      $('v-star').title = f.starred ? 'Unstar' : 'Star';
      $('v-star').replaceChildren(icon(f.starred ? 'star-off' : 'star'));
    }
  };
  $('v-rename').onclick = async () => {
    const f = vItems[vIndex];
    const np = await renameItem(f.path, false);
    if (np) { vItems[vIndex] = { ...f, path: np, name: base(np) }; renderViewer(); }
  };
  function viewerKey(e) {
    if (document.querySelector('dialog[open]')) return;
    if (e.key === 'Escape') closeViewer();
    else if (e.key === 'ArrowLeft') vGo(-1);
    else if (e.key === 'ArrowRight') vGo(1);
    else if (e.key === 'Delete') $('v-delete').click();
    else if (zoom.img && (e.key === '+' || e.key === '=')) zoomBy(1.5, null, true);
    else if (zoom.img && e.key === '-') zoomBy(1 / 1.5, null, true);
    else if (zoom.img && e.key === '0') zoomTo(1, null, true);
  }

  // ---------- picture zoom: mouse wheel, pinch, double-click/tap, drag to move ----------
  const zoom = { img: null, f: null, s: 1, x: 0, y: 0, full: false };
  const pointers = new Map();
  let pinch = null, drag = null, lastTap = 0, zoomHintTimer;
  function zoomStart(img, f) {
    Object.assign(zoom, { img, f: f || null, s: 1, x: 0, y: 0, full: false });
    pointers.clear(); pinch = drag = null;
    const h = $('v-stage').querySelector('.v-zoom');
    if (h) h.remove();
  }
  function zoomApply(animate) {
    const i = zoom.img;
    if (!i) return;
    i.classList.toggle('anim', !!animate);
    i.style.transform = zoom.s === 1 && !zoom.x && !zoom.y ? '' : `translate(${zoom.x}px, ${zoom.y}px) scale(${zoom.s})`;
    i.classList.toggle('zoomed', zoom.s > 1);
    let h = $('v-stage').querySelector('.v-zoom');
    if (!h) { h = el('div', { class: 'v-zoom' }); $('v-stage').append(h); }
    h.textContent = Math.round(zoom.s * 100) + '%';
    h.classList.toggle('hidden', false);
    clearTimeout(zoomHintTimer);
    zoomHintTimer = setTimeout(() => h.classList.add('hidden'), 900);
    // zoomed in a lot: swap the preview for the original, for the fine detail
    const f = zoom.f;
    if (zoom.s > 1.6 && !zoom.full && f && BROWSER_IMG.includes(ext(f.name)) && f.size < 40e6) {
      zoom.full = true;
      const big = new Image();
      big.src = contentURL(f.path);
      big.decode().then(() => {
        if (zoom.img !== i) return;
        i._full = true;
        i.style.backgroundImage = `url("${i.currentSrc}")`; // no gap while it changes
        i.src = big.src;
      }).catch(() => { /* the preview stays */ });
    }
  }
  // keep the picture covering the screen: it cannot be dragged off into the dark
  function zoomClamp() {
    const i = zoom.img, st = $('v-stage');
    const w = i.offsetWidth * zoom.s, h = i.offsetHeight * zoom.s;
    const mx = Math.max(0, (w - st.clientWidth) / 2), my = Math.max(0, (h - st.clientHeight) / 2);
    zoom.x = Math.min(mx, Math.max(-mx, zoom.x));
    zoom.y = Math.min(my, Math.max(-my, zoom.y));
  }
  // zoomTo scales to s keeping the point (cx, cy) on the screen where it is
  function zoomTo(s, pt, animate) {
    const i = zoom.img;
    if (!i) return;
    s = Math.min(8, Math.max(1, s));
    const r = i.getBoundingClientRect();
    const cx = r.left + r.width / 2 - zoom.x, cy = r.top + r.height / 2 - zoom.y; // centre before moving
    const px = pt ? pt.x : cx, py = pt ? pt.y : cy;
    const qx = (px - cx - zoom.x) / zoom.s, qy = (py - cy - zoom.y) / zoom.s;
    zoom.x = px - cx - s * qx;
    zoom.y = py - cy - s * qy;
    zoom.s = s;
    if (s === 1) zoom.x = zoom.y = 0;
    zoomClamp();
    zoomApply(animate);
  }
  const zoomBy = (k, pt, animate) => zoomTo(zoom.s * k, pt, animate);
  const stage = $('v-stage');
  stage.addEventListener('wheel', (e) => {
    if (!zoom.img) return;
    e.preventDefault();
    const d = e.deltaMode === 1 ? e.deltaY * 33 : e.deltaY; // lines -> pixels
    zoomBy(Math.exp(-d * (e.ctrlKey ? 0.01 : 0.002)), { x: e.clientX, y: e.clientY }); // ctrlKey: trackpad pinch
  }, { passive: false });
  stage.addEventListener('dblclick', (e) => {
    if (!zoom.img || e.target !== zoom.img) return;
    zoomTo(zoom.s > 1 ? 1 : 2.5, { x: e.clientX, y: e.clientY }, true);
  });
  stage.addEventListener('pointerdown', (e) => {
    if (!zoom.img || e.target !== zoom.img) return;
    pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    zoom.img.setPointerCapture(e.pointerId);
    if (pointers.size === 2) {
      const [a, b] = [...pointers.values()];
      pinch = { d: Math.hypot(a.x - b.x, a.y - b.y), s: zoom.s, mid: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 } };
      drag = null;
    } else if (pointers.size === 1 && zoom.s > 1) {
      drag = { x: e.clientX, y: e.clientY, ox: zoom.x, oy: zoom.y };
      zoom.img.classList.add('dragging');
    }
    if (e.pointerType === 'touch' && pointers.size === 1) {
      // double tap
      const now = Date.now();
      if (now - lastTap < 300) { zoomTo(zoom.s > 1 ? 1 : 2.5, { x: e.clientX, y: e.clientY }, true); lastTap = 0; } else lastTap = now;
    }
  });
  stage.addEventListener('pointermove', (e) => {
    if (!pointers.has(e.pointerId)) return;
    pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (pinch && pointers.size === 2) {
      const [a, b] = [...pointers.values()];
      zoomTo(pinch.s * Math.hypot(a.x - b.x, a.y - b.y) / pinch.d, pinch.mid);
    } else if (drag) {
      zoom.x = drag.ox + e.clientX - drag.x;
      zoom.y = drag.oy + e.clientY - drag.y;
      zoomClamp();
      zoomApply();
    }
  });
  const pointerEnd = (e) => {
    if (!pointers.delete(e.pointerId)) return;
    if (pointers.size < 2) pinch = null;
    if (!pointers.size) { drag = null; if (zoom.img) zoom.img.classList.remove('dragging'); }
  };
  stage.addEventListener('pointerup', pointerEnd);
  stage.addEventListener('pointercancel', pointerEnd);
  // Swipe between items on touch screens: they follow the finger.
  let swipe = null; // {x, y, dx, at, on, d}
  const swipeTo = (dx) => {
    const w = stage.clientWidth + 24, d = dx < 0 ? 1 : -1, next = vItems[vIndex + d];
    if (!next) dx /= 4; // nothing there: it pulls back
    swipe.dx = dx;
    if (swipe.d !== d) {
      swipe.d = d;
      if (peek) { peek.remove(); peek = null; }
      if (next && kindOf(next.name) === 'image') {
        peek = picture(next);
        peek.style.animation = 'none';
        stage.append(peek);
      }
    }
    if (vMedia) vMedia.style.translate = dx + 'px 0';
    if (peek) peek.style.translate = d * w + dx + 'px 0';
  };
  const swipeEnd = (cancel) => {
    const g = swipe;
    swipe = null;
    if (!g || !g.on) return;
    const fast = Math.abs(g.dx) / Math.max(1, performance.now() - g.at) > 0.45 && Math.abs(g.dx) > 24;
    if (!cancel && vItems[vIndex + g.d] && (fast || Math.abs(g.dx) > stage.clientWidth / 4)) return vGo(g.d, g.dx);
    const back = (node, a, b) => { node.style.translate = b; return node.animate([{ translate: a }, { translate: b }], { duration: 220, easing: EASE }); };
    if (vMedia) back(vMedia, g.dx + 'px 0', '');
    if (peek) { const p = peek, off = g.d * (stage.clientWidth + 24); peek = null; back(p, off + g.dx + 'px 0', off + 'px 0').onfinish = () => p.remove(); }
  };
  stage.addEventListener('touchstart', (e) => {
    if (swipe) swipeEnd(true); // a second finger: zooming
    swipe = null;
    if (e.touches.length !== 1 || zoom.s !== 1 || flying || !vMedia) return;
    const t = e.touches[0];
    // leave the players' own controls alone
    if (e.target.tagName === 'AUDIO' || (e.target.tagName === 'VIDEO' && t.clientY > e.target.getBoundingClientRect().bottom - 90)) return;
    swipe = { x: t.clientX, y: t.clientY, dx: 0, at: performance.now(), on: false, d: 0 };
  }, { passive: true });
  stage.addEventListener('touchmove', (e) => {
    if (!swipe) return;
    const t = e.touches[0], dx = t.clientX - swipe.x, dy = t.clientY - swipe.y;
    if (!swipe.on) {
      if (Math.abs(dy) > 10 && Math.abs(dy) > Math.abs(dx)) { swipe = null; return; }
      if (Math.abs(dx) < 8) return;
      swipe.on = true;
      lastTap = 0; // two quick swipes are no double tap
      vMedia.getAnimations().forEach((a) => a.cancel());
    }
    if (dx) swipeTo(dx);
  }, { passive: true });
  stage.addEventListener('touchend', () => swipeEnd(false));
  stage.addEventListener('touchcancel', () => swipeEnd(true));

  // ---------- trash ----------
  async function refreshTrashCount() {
    try {
      const d = await api('GET', '/api/trash');
      $('trash-count').textContent = d.items.length;
      $('trash-count').classList.toggle('hidden', !d.items.length);
      return d;
    } catch { return null; }
  }
  async function loadTrash() {
    document.title = 'Trash · ' + window.avTheme.name();
    const d = await refreshTrashCount();
    if (!d || view !== 'trash') return;
    $('trash-note').textContent = `Deleted items stay here for ${d.days} days, then they are removed for good. They still count towards your storage.`;
    const total = d.items.reduce((n, t) => n + t.size, 0);
    $('trash-sum').textContent = d.items.length ? `${d.items.length} item${d.items.length > 1 ? 's' : ''} · ${fmtSize(total)}` : '';
    $('trash-empty').classList.toggle('hidden', d.items.length > 0);
    $('trash-items').classList.toggle('hidden', !d.items.length);
    $('btn-empty-trash').classList.toggle('hidden', !d.items.length);
    $('btn-restore-all').classList.toggle('hidden', !d.items.length);
    $('btn-restore-all').onclick = () => restoreTrash(d.items.map((t) => t.id));
    $('trash-items').replaceChildren(...d.items.map((t) => {
      const left = Math.max(0, Math.ceil(d.days - (Date.now() / 1000 - t.deletedAt) / 86400));
      const r = el('div', { class: 'row' },
        el('div', { class: 'mini' }, iconFor(t.name, t.isDir)),
        el('div', { class: 'grow' }, el('div', { class: 'name', title: t.name }, t.name),
          el('div', { class: 'path', title: t.origPath }, 'From ' + (parent(t.origPath) === '/' ? 'My files' : parent(t.origPath)))),
        el('div', { class: 'c' }, t.isDir ? 'Folder · ' + fmtSize(t.size) : fmtSize(t.size)),
        el('div', { class: 'c date', title: dateTimeFmt.format(new Date(t.deletedAt * 1000)) },
          fmtDate(t.deletedAt) + ' · ' + (left <= 1 ? 'last day' : left + ' days left')),
        el('div', { class: 'acts' },
          el('button', { class: 'icon-btn', title: 'Restore', onclick: () => restoreTrash([t.id]) }, icon('undo-2')),
          el('button', { class: 'icon-btn danger', title: 'Delete forever', onclick: () => deleteForever(t) }, icon('trash-2'))));
      r.oncontextmenu = (e) => {
        e.preventDefault();
        openMenu(e.clientX, e.clientY, [
          { icon: 'undo-2', label: 'Restore', run: () => restoreTrash([t.id]) },
          '-',
          { icon: 'trash-2', label: 'Delete forever', danger: true, run: () => deleteForever(t) },
        ]);
      };
      return r;
    }));
  }
  async function deleteForever(t) {
    const v = await modal({ title: `Delete "${t.name}" forever?`, text: 'This cannot be undone. Backups are not affected.', ok: 'Delete forever', danger: true });
    if (!v) return;
    try { await api('POST', '/api/trash/delete', { ids: [t.id] }); toast('Deleted forever'); }
    catch (e) { toast(e.message, true); }
    loadTrash(); loadMe();
  }
  $('btn-empty-trash').onclick = async () => {
    const v = await modal({ title: 'Empty trash?', text: 'Everything in the trash is deleted for good. This cannot be undone.', ok: 'Empty trash', danger: true });
    if (!v) return;
    try { await api('POST', '/api/trash/empty'); toast('Trash emptied'); }
    catch (e) { toast(e.message, true); }
    loadTrash(); loadMe();
  };

  // ---------- settings (theme & accent, saved to the account) ----------
  const ACCENTS = ['#9cc3f5', '#4f8cff', '#3e63dd', '#8e4ec6', '#d6409f', '#e5484d', '#f76b15', '#f5b400', '#30a46c', '#12a594', '#a07553'];
  let prefsTimer;
  function setPref(k, v) {
    const p = { ...window.avTheme.prefs, [k]: v };
    if (v == null || v === '') delete p[k];
    window.avTheme.apply(p);
    renderSettings();
    clearTimeout(prefsTimer);
    prefsTimer = setTimeout(() => api('PUT', '/api/me/prefs', window.avTheme.prefs).catch((e) => toast(e.message, true)), 300);
  }
  // [value, label, background, surface, line, accent]
  function pickTheme(v) {
    // Adapt brings its own accent; another can be picked afterwards
    if (v === 'adapt' && window.avTheme.prefs.accent) window.avTheme.prefs = { ...window.avTheme.prefs, accent: undefined };
    setPref('theme', v);
  }
  // the little preview shows what Adapt makes of the picture
  function drawAdapt() {
    window.avTheme.adapt().then((c) => {
      const pv = $('set-theme').querySelector('[data-v=adapt] .pv');
      for (const [k, v] of [['bg', '--bg'], ['surface', '--surface-2'], ['line', '--line-2'], ['accent', '--accent']]) pv.style.setProperty('--pv-' + k, c[v]);
      if (window.avTheme.prefs.theme === 'adapt' && ownAccent !== c['--accent']) { ownAccent = c['--accent']; renderSettings(); }
    }).catch(() => { /* the picture did not load */ });
  }
  document.addEventListener('avadapt', () => { if (view === 'settings') drawAdapt(); });
  let ownAccent = '';
  const THEMES = [
    ['', 'Midnight', '#0b111b', '#162031', '#1d293b', '#9cc3f5'],
    ['adapt', 'Adapt', '#0b111b', '#162031', '#1d293b', '#9cc3f5'], // colours from the picture, see drawAdapt
    ['light', 'Light', '#f5f6f8', '#ffffff', '#d2d7df', '#2f6fd0'],
    ['system', 'System', '', '', '', ''],
    ['black', 'Black', '#000000', '#121316', '#1f2126', '#9cc3f5'],
    ['nord', 'Nord', '#242933', '#3b4252', '#4c566a', '#88c0d0'],
    ['forest', 'Forest', '#0f1512', '#1b2520', '#314238', '#3ecf8e'],
    ['sepia', 'Sepia', '#f4ecd8', '#fbf6ea', '#d3c39c', '#b0702a'],
    ['contrast', 'High contrast', '#000000', '#000000', '#c4c4c4', '#5cb0ff'],
  ];
  $('set-theme').replaceChildren(...THEMES.map(([v, label, bg, sf, line, ac]) => {
    const pv = el('div', { class: 'pv' + (v === 'system' ? ' split' : '') }, el('i'), el('i'));
    if (bg) { pv.style.setProperty('--pv-bg', bg); pv.style.setProperty('--pv-surface', sf); pv.style.setProperty('--pv-line', line); pv.style.setProperty('--pv-accent', ac); }
    return el('button', { type: 'button', class: 'theme-opt', 'data-v': v, title: v === 'adapt' ? 'Takes its colours from the picture at the top' : '', onclick: () => pickTheme(v) }, pv, label);
  }));
  for (const seg of ['set-density', 'set-text', 'set-corners']) {
    $(seg).querySelectorAll('button').forEach((b) => { b.onclick = () => setPref($(seg).dataset.pref, b.dataset.v); });
  }
  $('set-wall').onchange = (e) => setPref('wall', e.target.checked ? '' : 'off');
  function renderSettings() {
    const p = window.avTheme.prefs;
    const theme = p.theme || '';
    $('set-theme').querySelectorAll('button').forEach((b) => b.classList.toggle('on', b.dataset.v === theme));
    for (const seg of ['set-density', 'set-text', 'set-corners']) {
      const cur = p[$(seg).dataset.pref] || '';
      $(seg).querySelectorAll('button').forEach((b) => b.classList.toggle('on', b.dataset.v === cur));
    }
    $('set-wall').checked = p.wall !== 'off';
    const own = theme === 'adapt' && ownAccent ? ownAccent : ACCENTS[0];
    const cur = (p.accent || own).toLowerCase();
    $('set-accent').replaceChildren(...[own, ...ACCENTS.slice(1)].map((c, i) => {
      const b = el('button', { type: 'button', class: 'swatch' + (c === cur ? ' on' : ''), title: i ? c : 'The theme\'s own (default)',
        onclick: () => setPref('accent', i ? c : '') });
      b.style.setProperty('--c', c);
      return b;
    }));
  }
  // Settings is a page with tabs. openSettings(tab) goes there, or loads it
  // again when it is already open.
  let settingsTab = 'look';
  function openSettings(tab) {
    const h = '#/settings/' + (tab || settingsTab);
    if (location.hash === h) loadSettings(tab || settingsTab);
    else location.hash = h;
  }
  const SETTINGS_LEAD = {
    look: 'How AeroVault looks for you', files: 'What happens to old, deleted and new files',
    security: 'Sign-in, passwords and devices', alerts: 'Messages to your phone',
  };
  function loadSettings(want) {
    const allowed = Object.keys(SETTINGS_LEAD);
    settingsTab = pickTab(want, allowed);
    $('settings-lead').textContent = SETTINGS_LEAD[settingsTab];
    document.title = 'Settings · ' + window.avTheme.name();
    renderAbout();
    return openTab('settings', settingsTab, allowed, () => ({
      look: () => { renderSettings(); drawAdapt(); },
      security: () => { renderSecurity(); return Promise.all([loadSecurity(), loadAlerts()]); },
      alerts: loadAlerts,
      files: async () => {
        const sort = loadSort();
        try { retention = await api('GET', '/api/me/retention'); renderRetention(); } catch (e) { toast(e.message, true); }
        await sort;
      },
    }[settingsTab])());
  }

  function renderAbout() {
    const app = window.AeroVaultApp;
    const parts = ['AeroVault ' + ((meInfo && meInfo.release) || 'dev')];
    if (app && app.version) parts.push('Android app ' + app.version());
    const p = $('set-about');
    p.replaceChildren(parts.join(' · ') + ' · ', el('a', { class: 'link', href: 'https://github.com/reapertakumi/AeroVault/blob/main/CHANGELOG.md', target: '_blank', rel: 'noopener' }, 'What\'s new'));
    if (app && app.checkUpdate) p.append(' · ', el('a', { class: 'link', href: '#', onclick: (e) => { e.preventDefault(); app.checkUpdate(); } }, 'Check for app update'));
  }

  // ---------- versions & trash retention (Syncthing-style) ----------
  let retention = null;
  const VHELP = {
    off: 'Replaced files are not kept.',
    trashcan: 'Keeps the last replaced copy of each file. Copies older than the days below are removed (0 keeps them).',
    simple: 'Keeps the newest copies of each file, up to the number below. Copies older than the days below are removed too (0 never).',
    staggered: 'Keeps more copies of recent changes and fewer of old ones: one every 30 seconds for the first hour, one an hour for the first day, one a day for 30 days, then one a week up to the maximum age (0 forever).',
  };
  function policyText(r) {
    const days = (n) => n ? `${n} day${n > 1 ? 's' : ''}` : '';
    const v = {
      off: 'Versioning is off: replaced files are not kept.',
      trashcan: 'Trash can: the last replaced copy of each file' + (r.days ? `, for ${days(r.days)}.` : ', kept until you delete it.'),
      simple: `Simple: up to ${r.keep} older copies of each file` + (r.days ? `, for ${days(r.days)}.` : '.'),
      staggered: 'Staggered: fewer copies the older they get' + (r.days ? `, for up to ${days(r.days)}.` : ', kept forever.'),
    }[r.mode];
    return v;
  }
  function renderRetention() {
    const r = retention;
    $('set-vmode').value = r.mode;
    $('set-vhelp').textContent = VHELP[r.mode];
    $('set-keep').value = r.keep;
    $('set-days').value = r.days;
    $('set-tdays').value = r.trashDays;
    $('set-keep-f').classList.toggle('hidden', r.mode !== 'simple');
    $('set-days-f').classList.toggle('hidden', r.mode === 'off');
    $('set-days-l').textContent = r.mode === 'staggered' ? 'Maximum age (days)' : 'Clean out after (days)';
  }
  let retTimer;
  function saveRetention() {
    clearTimeout(retTimer);
    retTimer = setTimeout(async () => {
      try { retention = await api('PUT', '/api/me/retention', retention); toast('Saved'); loadMe(); }
      catch (e) { toast(e.message, true); }
    }, 500);
  }
  const clampInt = (v, lo, hi, def) => { const n = parseInt(v, 10); return Number.isFinite(n) ? Math.min(hi, Math.max(lo, n)) : def; };
  $('set-vmode').onchange = (e) => {
    const m = e.target.value;
    if (m === 'staggered' && retention.days <= 30) retention.days = 365;
    else if (retention.mode === 'staggered' && m !== 'staggered' && retention.days === 365) retention.days = 30;
    retention.mode = m;
    renderRetention(); saveRetention();
  };
  $('set-keep').onchange = (e) => { retention.keep = clampInt(e.target.value, 1, 100, 5); renderRetention(); saveRetention(); };
  $('set-days').onchange = (e) => { retention.days = clampInt(e.target.value, 0, 3650, 30); renderRetention(); saveRetention(); };
  $('set-tdays').onchange = (e) => { retention.trashDays = clampInt(e.target.value, 0, 3650, 30); renderRetention(); saveRetention(); };

  // ---------- versions of one file ----------
  let vdFile = null;
  async function openVersions(f) {
    vdFile = f;
    $('vd-icon').replaceChildren(iconFor(f.name));
    $('vd-name').textContent = f.name;
    $('vd-cur').textContent = parent(f.path) === '/' ? 'My files' : parent(f.path);
    $('vd-list').replaceChildren(el('div', { class: 'none' }, 'Loading…'));
    $('vd-policy').textContent = '';
    if (!$('versions').open) $('versions').showModal();
    const mine = latest('versions');
    let d;
    try { d = await api('GET', '/api/versions?path=' + q(f.path)); } catch (e) { return toast(e.message, true); }
    if (!mine()) return;
    const cur = el('div', { class: 'vrow cur' }, el('span', { class: 'dot' }),
      el('div', { class: 'grow' }, el('div', {}, 'Current version'),
        el('div', { class: 'muted small' }, `${fmtSize(f.size)} · modified ${f.mtime ? dateTimeFmt.format(new Date(f.mtime * 1000)) : '—'}`)));
    const rows = d.items.map((v) => el('div', { class: 'vrow' }, el('span', { class: 'dot' }),
      el('div', { class: 'grow' }, el('div', {}, dateTimeFmt.format(new Date(v.mtime * 1000))),
        el('div', { class: 'muted small' }, `${fmtSize(v.size)} · replaced ${fmtDate(v.createdAt)}`)),
      el('div', { class: 'acts' },
        el('a', { class: 'icon-btn hide-sm', title: 'Open', href: `/api/versions/${v.id}/content`, target: '_blank', rel: 'noopener' }, icon('eye')),
        el('a', { class: 'icon-btn', title: 'Download', href: `/api/versions/${v.id}/content?download=1` }, icon('download')),
        el('button', { type: 'button', class: 'icon-btn', title: 'Restore this version', onclick: () => restoreVersion(v) }, icon('undo-2')),
        el('button', { type: 'button', class: 'icon-btn danger', title: 'Delete this version', onclick: () => deleteVersion(v) }, icon('trash-2')))));
    $('vd-list').replaceChildren(cur, ...rows);
    if (!d.items.length) $('vd-list').append(el('div', { class: 'none' }, 'No older versions yet. They appear here when the file is replaced.'));
    $('vd-policy').textContent = policyText(d.retention) + ' Change it in Settings.';
  }
  async function restoreVersion(v) {
    try { await api('POST', `/api/versions/${v.id}/restore`); } catch (e) { return toast(e.message, true); }
    const when = dateTimeFmt.format(new Date(v.mtime * 1000));
    // the content that was current is now the newest version: Undo restores it
    let undo = null;
    try { const d = await api('GET', '/api/versions?path=' + q(v.path)); undo = d.items[0]; } catch { /* no undo */ }
    toast(`Restored the version from ${when}`, false, undo && { label: 'Undo', run: () => restoreVersion(undo) });
    vdFile = { ...vdFile, size: v.size, mtime: v.mtime };
    if ($('versions').open) openVersions(vdFile);
    refreshCurrent();
    loadMe();
  }
  async function deleteVersion(v) {
    const ok = await modal({ title: 'Delete this version?', text: `The copy from ${dateTimeFmt.format(new Date(v.mtime * 1000))} is deleted for good.`, ok: 'Delete', danger: true });
    if (!ok) return;
    try { await api('DELETE', '/api/versions/' + v.id); } catch (e) { return toast(e.message, true); }
    openVersions(vdFile);
    refreshCurrent();
    loadMe();
  }

  // ---------- storage ----------
  const CATS = {
    videos: ['Videos', '#6f97cf', 'film'], photos: ['Photos', '#9cc3f5', 'images'], music: ['Music', '#a99bf0', 'music'],
    documents: ['Documents', '#7fcfb0', 'file-text'], archives: ['Archives', '#e6d08a', 'archive'], other: ['Other', '#8b98ad', 'files'],
    versions: ['File versions', '#f0a48a', 'history'], trash: ['Trash', '#5b6a82', 'trash-2'],
  };
  async function loadStorage() {
    document.title = 'Storage · ' + window.avTheme.name();
    let d;
    try { d = await api('GET', '/api/storage'); } catch (e) { return toast(e.message, true); }
    if (view !== 'storage') return;
    const b = d.breakdown;
    const parts = [...b.categories.map((c) => ({ key: c.name, bytes: c.bytes, files: c.files })),
      { key: 'versions', bytes: d.versionBytes, files: d.versionCount }, { key: 'trash', bytes: d.trashBytes, files: d.trashItems }];
    const used = d.usedBytes;
    $('st-used').textContent = fmtSize(used);
    $('st-of').textContent = d.quotaBytes ? `of ${fmtSize(d.quotaBytes)} quota · ${b.files.toLocaleString()} files in ${b.folders.toLocaleString()} folders`
      : `used · ${b.files.toLocaleString()} files in ${b.folders.toLocaleString()} folders`;
    const denom = Math.max(d.quotaBytes || used, 1);
    $('st-bar').replaceChildren(...parts.filter((x) => x.bytes > 0).map((x) => {
      const i = el('i', { title: `${CATS[x.key][0]}: ${fmtSize(x.bytes)}` });
      i.style.setProperty('--c', CATS[x.key][1]);
      i.style.width = (x.bytes / denom * 100) + '%';
      return i;
    }));
    $('st-legend').replaceChildren(...parts.map((x) => {
      const sw = el('span', { class: 'f-ic' }, icon(CATS[x.key][2]));
      sw.style.setProperty('--tint', CATS[x.key][1]);
      const unit = x.key === 'versions' ? 'version' : x.key === 'trash' ? 'item' : 'file';
      return el('div', {}, sw, el('div', { class: 'lbl' }, el('div', {}, CATS[x.key][0]),
        el('div', { class: 'muted small' }, `${x.files.toLocaleString()} ${unit}${x.files === 1 ? '' : 's'}`)),
        el('span', { class: 'v' }, fmtSize(x.bytes)));
    }));
    $('st-ver').replaceChildren(fmtSize(d.versionBytes), el('small', {}, `${d.versionCount.toLocaleString()} version${d.versionCount === 1 ? '' : 's'}`));
    $('st-ver-policy').textContent = policyText(d.retention);
    $('st-ver-clear').disabled = !d.versionCount;
    $('st-trash').replaceChildren(fmtSize(d.trashBytes), el('small', {}, `${d.trashItems} item${d.trashItems === 1 ? '' : 's'}`));
    $('st-trash-policy').textContent = d.retention.trashDays ? `Items are removed ${d.retention.trashDays} days after you delete them.` : 'Items stay until you empty the trash.';
    if (d.diskTotal) {
      $('st-disk').replaceChildren(fmtSize(d.diskFree), el('small', {}, 'free'));
      const pct = 100 - d.diskFree / d.diskTotal * 100;
      $('st-disk-bar').style.width = pct + '%';
      $('st-disk-bar').classList.toggle('full', pct > 90);
      $('st-disk-note').textContent = `${Math.round(pct)}% of ${fmtSize(d.diskTotal)} used on the server's disk, by everyone.`;
    }
    const largest = b.largest.map((f) => ({ ...f, name: base(f.path) }));
    $('st-largest').replaceChildren(...largest.map((f, i) => {
      const mini = el('div', { class: 'mini' }, iconFor(f.name));
      addPreview(mini, f, f.path);
      const row = el('div', { class: 'row' }, mini,
        el('div', { class: 'grow' }, el('div', { class: 'name' }, f.name), el('div', { class: 'path' }, parent(f.path) === '/' ? 'My files' : parent(f.path))),
        el('div', { class: 'c' }, fmtSize(f.size)), el('div', { class: 'c date' }, fmtDate(f.mtime)));
      row.onclick = () => openViewer(largest, i);
      return row;
    }));
    if (!largest.length) $('st-largest').append(el('div', { class: 'muted small' }, 'No files yet.'));
  }
  $('st-ver-settings').onclick = () => openSettings('files');
  $('st-ver-clear').onclick = async () => {
    const ok = await modal({ title: 'Delete all file versions?', text: 'Every older copy of every file is deleted for good. Your current files are not touched.', ok: 'Delete all', danger: true });
    if (!ok) return;
    try { const d = await api('POST', '/api/versions/delete-all'); toast(`Deleted ${d.deleted} version${d.deleted === 1 ? '' : 's'}`); }
    catch (e) { toast(e.message, true); }
    loadStorage(); loadMe();
  };
  $('st-dups').onclick = async () => {
    const btn = $('st-dups');
    btn.disabled = true;
    btn.querySelector('span').textContent = 'Scanning…';
    const mine = latest('dups');
    let d;
    try { d = await api('GET', '/api/storage/duplicates'); }
    catch (e) { toast(e.message, true); return; }
    finally { btn.disabled = false; btn.querySelector('span').textContent = 'Scan again'; }
    if (!mine()) return;
    $('st-dups-note').textContent = d.groups.length
      ? `${d.groups.length} set${d.groups.length > 1 ? 's' : ''} of identical files. Removing the extra copies frees ${fmtSize(d.wasted)}.`
      : 'No duplicates found. Nice and tidy.';
    $('st-dups-list').replaceChildren(...d.groups.map((g) => {
      const box = el('div', { class: 'dup' });
      const head = el('div', { class: 'dup-head' }, el('b', {}, `${g.files.length} copies`), el('span', { class: 'muted' }, `${fmtSize(g.size)} each · ${fmtSize(g.size * (g.files.length - 1))} extra`));
      box.append(head, ...g.files.map((f) => {
        const ff = { ...f, name: base(f.path) };
        const mini = el('div', { class: 'mini' }, iconFor(ff.name));
        addPreview(mini, ff, f.path);
        const row = el('div', { class: 'row' }, mini,
          el('div', { class: 'grow' }, el('div', { class: 'name' }, ff.name), el('div', { class: 'path' }, parent(f.path) === '/' ? 'My files' : parent(f.path))),
          el('div', { class: 'acts' },
            el('button', { class: 'icon-btn', title: 'Show in folder', onclick: () => { location.hash = filesHash(parent(f.path)); } }, icon('folder-input')),
            el('button', { class: 'icon-btn danger', title: 'Move this copy to trash', onclick: async () => {
              if (!(await deletePaths([f.path]))) return;
              row.remove();
              if (box.querySelectorAll('.row').length < 2) box.remove();
            } }, icon('trash-2'))));
        return row;
      }));
      return box;
    }));
  };

  // ---------- server health (admin) ----------
  let hlTimer;
  const fmtDur = (s) => {
    if (s < 3600) return Math.max(1, Math.round(s / 60)) + ' min';
    if (s < 86400) return Math.round(s / 3600) + ' h';
    const d = Math.floor(s / 86400);
    return d + (d === 1 ? ' day' : ' days');
  };
  function hlTile(ic, title, value, unit, sub, pct, level) {
    const v = el('div', { class: 'hl-v' + (level ? ' ' + level : '') }, value, unit ? el('small', {}, unit) : null);
    const t = el('div', { class: 'hl' }, el('div', { class: 'hl-t' }, icon(ic), title), v);
    if (pct != null) {
      const i = el('i', { class: level || '' });
      i.style.width = Math.min(100, Math.max(0, pct)) + '%';
      t.append(el('div', { class: 'meter' }, i));
    }
    if (sub) t.append(el('div', { class: 'hl-s', title: sub }, sub));
    return t;
  }
  // ---------- admin: access from outside ----------
  $('rc-run').onclick = runRemoteCheck;
  async function runRemoteCheck() {
    const btn = $('rc-run');
    btn.disabled = true;
    const label = btn.querySelector('span');
    label.textContent = 'Checking…';
    $('rc-out').classList.remove('hidden');
    const speed = $('rc-speed');
    const tiles = {
      ping: hlTile('activity', 'Response', '…', '', 'to the Pi'),
      down: hlTile('arrow-down', 'Download', '…', '', 'from the Pi'),
      up: hlTile('arrow-up', 'Upload', '…', '', 'to the Pi'),
    };
    speed.replaceChildren(tiles.ping, tiles.down, tiles.up);
    const setTile = (t, v, unit) => { t.querySelector('.hl-v').replaceChildren(v, unit ? el('small', {}, unit) : ''); };
    try {
      const d = await api('GET', '/api/admin/remote-check');
      const ICON = { ok: 'circle-check', info: 'info', warn: 'triangle-alert', bad: 'shield-alert' };
      $('rc-list').replaceChildren(...d.checks.map((c) => el('div', { class: 'alert ' + c.level }, icon(ICON[c.level]),
        el('div', {}, el('b', {}, c.title), c.detail ? el('div', { class: 'small' }, c.detail) : null))));
      // response time: best of 5 tiny requests
      let best = Infinity;
      for (let i = 0; i < 5; i++) {
        const t0 = performance.now();
        await fetch('/api/admin/speedtest?bytes=0', { cache: 'no-store' });
        best = Math.min(best, performance.now() - t0);
      }
      setTile(tiles.ping, String(Math.round(best)), 'ms');
      const mbit = (bytes, ms) => (bytes * 8 / 1e6) / (ms / 1000);
      const fmtMbit = (v) => (v >= 100 ? Math.round(v) : v.toFixed(1));
      // download: grow until a run takes at least ~1.5 s (max 64 MB)
      let size = 2 << 20, down = 0;
      for (;;) {
        const t0 = performance.now();
        const r = await fetch('/api/admin/speedtest?bytes=' + size, { cache: 'no-store' });
        const n = (await r.arrayBuffer()).byteLength;
        const ms = performance.now() - t0;
        down = mbit(n, ms);
        if (ms > 1500 || size >= 64 << 20) break;
        size = Math.min(64 << 20, size * 4);
      }
      setTile(tiles.down, fmtMbit(down), 'Mbit/s');
      // upload the same way
      const chunk = new Uint8Array(1 << 20);
      for (let o = 0; o < chunk.length; o += 65536) crypto.getRandomValues(chunk.subarray(o, o + 65536));
      size = 2 << 20;
      let upv = 0;
      for (;;) {
        const blob = new Blob(Array.from({ length: size >> 20 }, () => chunk));
        const t0 = performance.now();
        await fetch('/api/admin/speedtest', { method: 'POST', headers: { 'X-AV': '1' }, body: blob });
        const ms = performance.now() - t0;
        upv = mbit(blob.size, ms);
        if (ms > 1500 || size >= 64 << 20) break;
        size = Math.min(64 << 20, size * 4);
      }
      setTile(tiles.up, fmtMbit(upv), 'Mbit/s');
      tiles.down.querySelector('.hl-s').textContent = `${fmtSize(Math.round(down / 8 * 1e6))}/s`;
      tiles.up.querySelector('.hl-s').textContent = `${fmtSize(Math.round(upv / 8 * 1e6))}/s`;
    } catch (e) { toast(e.message || 'Check failed', true); }
    btn.disabled = false;
    label.textContent = 'Run again';
  }

  async function loadHealth() {
    clearTimeout(hlTimer);
    let d;
    try { d = await api('GET', '/api/admin/health'); } catch (e) { return; }
    if (view !== 'admin' || serverTab !== 'overview') return;
    const r = d.report;
    $('hl-model').textContent = r.model || `${r.os}/${r.arch}`;
    $('hl-warn').replaceChildren(...(d.warnings.length ? d.warnings.map((w) => el('div', { class: 'alert ' + w.level }, icon('triangle-alert'), el('span', {}, w.text)))
      : [el('div', { class: 'alert ok' }, icon('circle-check'), el('span', {}, 'Everything looks good.'))]));
    const tiles = [];
    const t = r.cpu.tempC;
    if (t) tiles.push(hlTile('thermometer', 'CPU temperature', t.toFixed(1), '°C', r.cpu.freqMHz ? `Running at ${r.cpu.freqMHz} MHz` : '', t / 85 * 100, t >= 80 ? 'bad' : t >= 70 ? 'warn' : ''));
    tiles.push(hlTile('cpu', 'CPU', Math.round(r.cpu.usage), '%', `Load ${r.cpu.load.map((x) => x.toFixed(2)).join(' · ')} · ${r.cpu.cores} cores · AeroVault ${r.cpu.process}%`, r.cpu.usage, r.cpu.usage > 90 ? 'warn' : ''));
    const m = r.memory;
    if (m.limit) tiles.push(hlTile('memory-stick', 'AeroVault memory', fmtSize(m.used), `of ${fmtSize(m.limit)}`, `Container limit · Go heap ${fmtSize(m.goHeap)}`, m.used / m.limit * 100, m.used > m.limit * 0.9 ? 'warn' : ''));
    else tiles.push(hlTile('memory-stick', 'AeroVault memory', fmtSize(m.processRSS), '', `Go heap ${fmtSize(m.goHeap)} · ${m.goroutines} goroutines`));
    if (m.total) tiles.push(hlTile('memory-stick', 'Server memory', fmtSize(m.available), 'free', `of ${fmtSize(m.total)}`, (1 - m.available / m.total) * 100));
    for (const k of r.disks) {
      if (k.same) continue;
      const pct = (1 - k.free / k.total) * 100;
      const shared = r.disks.filter((x) => x.same === k.name).map((x) => x.name);
      tiles.push(hlTile('hard-drive', k.name + (shared.length ? ' & ' + shared.join(', ') : '') + ' disk', fmtSize(k.free), 'free',
        `${Math.round(pct)}% of ${fmtSize(k.total)} used` + (shared.length ? ' · backups share this disk' : ''), pct, pct > 95 ? 'bad' : pct > 85 ? 'warn' : ''));
    }
    if (r.throttle.known) {
      const now = r.throttle.now, past = r.throttle.past;
      tiles.push(hlTile('zap', 'Power & throttling', now.length ? now[0] : 'OK', '',
        past.length ? 'Since boot: ' + past.join(', ') : 'No problems since boot', null, now.length ? 'bad' : past.length ? 'warn' : ''));
    }
    const lb = d.lastBackup;
    if (lb) tiles.push(hlTile('archive', 'Last backup', lb.status === 'failed' ? 'Failed' : fmtDate(lb.startedAt), '',
      lb.status === 'failed' ? lb.error : `${fmtSize(lb.bytes)} new · ${lb.files.toLocaleString()} files` + (d.backupSchedule !== 'off' ? ` · daily at ${d.backupSchedule}` : ''), null, lb.status === 'failed' ? 'bad' : ''));
    else tiles.push(hlTile('archive', 'Last backup', 'None yet', '', d.backupSchedule !== 'off' ? `Daily at ${d.backupSchedule}` : 'Scheduled backups are off'));
    tiles.push(hlTile('clock', 'Uptime', fmtDur(r.uptimeSystem || r.uptimeProcess), '', `AeroVault running ${fmtDur(r.uptimeProcess)} · ${d.version}`));
    tiles.push(hlTile('users', 'Users', String(d.users), '', `${fmtSize(d.usedBytes)} stored in total`));
    $('hl-grid').replaceChildren(...tiles);
    $('hl-foot').textContent = `${r.hostname} · ${r.go} · updates every 5 seconds`;
    if (!document.hidden) hlTimer = setTimeout(() => { if (view === 'admin' && serverTab === 'overview') loadHealth(); }, 5000);
  }
  document.addEventListener('visibilitychange', () => { if (!document.hidden && view === 'admin' && serverTab === 'overview') loadHealth(); });

  // ---------- folder colour & icon ----------
  let fsState = null;
  function renderStyleDialog() {
    const { color, icon: ic } = fsState;
    $('fs-preview').replaceChildren(el('span', { class: 'f-ic big' }, folderIcon(color, ic)));
    $('fs-colors').replaceChildren(...FOLDER_COLORS.map((c) => {
      const b = el('button', { type: 'button', class: 'swatch' + (c === color ? ' on' : ''), title: c || 'Default',
        onclick: () => { fsState.color = c; renderStyleDialog(); } }, c ? null : icon('ban'));
      if (c) b.style.setProperty('--c', c);
      return b;
    }));
    $('fs-icons').replaceChildren(...FOLDER_ICONS.map((n) => el('button', { type: 'button', class: n === ic ? 'on' : '', title: n || 'No icon',
      onclick: () => { fsState.icon = n; renderStyleDialog(); } }, icon(n || 'ban'))));
  }
  function editStyle(f, p) {
    fsState = { color: f.color || '', icon: f.icon || '' };
    $('fs-name').textContent = f.name;
    renderStyleDialog();
    const d = $('fstyle');
    d.returnValue = '';
    d.showModal();
    d.addEventListener('close', async () => {
      if (d.returnValue !== 'ok') return;
      if (fsState.color === (f.color || '') && fsState.icon === (f.icon || '')) return;
      try { await api('POST', '/api/folders/style', { path: p, color: fsState.color, icon: fsState.icon }); refreshCurrent(); }
      catch (e) { toast(e.message, true); }
    }, { once: true });
  }
  $('fs-reset').onclick = () => { fsState = { color: '', icon: '' }; renderStyleDialog(); };

  // ---------- WebDAV page ----------
  function renderConnect() {
    const url = location.origin + '/dav/';
    $('dav-url').textContent = url;
    $('dav-user').textContent = me ? me.username : '';
    $('dav-2fa-note').classList.toggle('hidden', !(me && me.twoFactor));
    $('dav-apppw').onclick = $('dav-apppw2').onclick = (e) => { e.preventDefault(); openSettings('security'); };
    const secure = location.protocol === 'https:';
    const httpsURL = meInfo.httpsPort ? `https://${location.hostname}${String(meInfo.httpsPort) === '443' ? '' : ':' + meInfo.httpsPort}/dav/` : '';
    $('dav-win-note').classList.toggle('hidden', secure || !!httpsURL);
    $('dav-https').classList.toggle('hidden', !httpsURL || (secure && !meInfo.httpsSelfSigned));
    $('dav-https-url').parentElement.classList.toggle('hidden', secure);
    $('dav-https-url').textContent = httpsURL;
    $('dav-https-copy').onclick = () => copy(httpsURL);
    $('dav-cert-help').classList.toggle('hidden', !meInfo.httpsSelfSigned);
    $('sftp-on').classList.toggle('hidden', !meInfo.sftpPort);
    $('sftp-off').classList.toggle('hidden', !!meInfo.sftpPort);
    $('sftp-host').textContent = location.hostname;
    $('sftp-port').textContent = meInfo.sftpPort || '';
    $('sftp-user').textContent = me ? me.username : '';
    $('sftp-2fa').classList.toggle('hidden', !(me && me.twoFactor));
    const rc = `rclone config create aerovault webdav url=${url} vendor=other user=${me ? me.username : 'USER'} pass=$(rclone obscure 'YOUR-PASSWORD')`;
    $('dav-rclone').textContent = rc + '\n\nrclone ls aerovault:';
    $('dav-copy').onclick = () => copy(url);
    $('rclone-copy').onclick = () => copy(rc);
    const letters = 'VWXYZRSTUPQ'.split('');
    if (!$('drive-letter').options.length) $('drive-letter').replaceChildren(...letters.map((l) => el('option', { value: l }, l + ':')));
    const addrs = window.avDrive.addresses(location, meInfo);
    const kinds = addrs.map((a) => el('option', { value: a.kind }, a.kind.toUpperCase() + ' only'));
    if (addrs.length > 1) kinds.unshift(el('option', { value: '' }, 'Automatic (HTTPS, else HTTP)'));
    const kind = $('drive-kind').value;
    $('drive-kind').replaceChildren(...kinds);
    if (addrs.length > 1 && addrs.some((a) => a.kind === kind)) $('drive-kind').value = kind;
    $('drive-dl').onclick = () => downloadDriveScript(addrs.filter((a) => !$('drive-kind').value || a.kind === $('drive-kind').value));
  }
  async function downloadDriveScript(urls) {
    let password;
    try {
      const d = await api('POST', '/api/me/app-passwords', { name: 'Windows drive (' + new Date().toLocaleDateString() + ')' });
      password = d.password;
    } catch (e) { return toast(e.message, true); }
    const text = window.avDrive.script({ urls, letter: $('drive-letter').value, username: me.username, password });
    const blob = new Blob([text], { type: 'application/octet-stream' });
    const a = el('a', { href: URL.createObjectURL(blob), download: 'AeroVault-drive.cmd' });
    document.body.append(a); a.click(); a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 10000);
    toast('Downloaded. It holds a new app password for this PC, so keep it to yourself.');
  }
  async function copy(text) {
    try { await navigator.clipboard.writeText(text); toast('Copied'); }
    catch {
      const t = el('textarea', {}, text); document.body.append(t); t.select();
      try { document.execCommand('copy'); toast('Copied'); } catch { toast('Copy failed', true); }
      t.remove();
    }
  }

  // ---------- uploads ----------
  const canPickFolder = 'webkitdirectory' in document.createElement('input') && !/iPhone|iPad|iPod/.test(navigator.userAgent);
  // phones can take a picture and upload it in one go (the Android app from 1.2)
  const canCapture = matchMedia('(pointer: coarse)').matches && (window.AeroVaultApp ? !!window.AeroVaultApp.canCapture : true);

  // While the file window is open or a folder is being read the Add
  // button spins (and can't start a second upload of the same thing).
  let picking = 0;
  function setPicking(on) {
    picking = Math.max(0, picking + (on ? 1 : -1));
    drawUploadBtn();
  }
  function drawUploadBtn() {
    const busy = picking > 0 || scans.size > 0;
    for (const id of ['btn-add', 'tab-add']) { $(id).classList.toggle('loading', busy); $(id).disabled = busy; }
  }
  const pickFiles = () => pickWithInput($('file-input'), false);
  // Folders: browsers that can open a folder directly (Chrome, Edge) list it
  // while it uploads; with the classic folder picker the browser reads the
  // whole folder first, so the panel says it is reading meanwhile.
  async function pickFolder() {
    if (typeof window.showDirectoryPicker !== 'function') return pickWithInput($('folder-input'), true);
    const batch = newBatch();
    let dir;
    setPicking(true);
    try {
      dir = await window.showDirectoryPicker({ id: 'av-upload', mode: 'read' });
    } catch (e) {
      if (e.name === 'AbortError') return;
      return pickWithInput($('folder-input'), true, batch); // not allowed here: the classic picker
    } finally { setPicking(false); }
    scanInto(batch, (emit) => walkHandle(dir, dir.name + '/', emit, batch));
  }
  function pickWithInput(input, folder, batch = newBatch()) {
    let over = false, reading = false;
    const finish = () => {
      if (over) return;
      over = true;
      removeEventListener('focus', back);
      clearTimeout(giveUp);
      if (reading) { scans.delete(batch); batch.scanning = false; }
      setPicking(false);
      updateTotal();
    };
    // the window closed: if no files came yet, the browser is still reading them
    const back = () => setTimeout(() => {
      if (over) return;
      if (folder) { reading = true; batch.scanning = true; scans.add(batch); showPanel(); }
      else giveUp = setTimeout(finish, 1500);
    }, 300);
    let giveUp = setTimeout(finish, 10 * 60 * 1000);
    input.onchange = () => {
      const list = [...input.files].map((f) => ({ file: f, rel: (folder && f.webkitRelativePath) || f.name }));
      input.value = '';
      finish();
      if (!batch.cancelled) enqueue(list, batch);
    };
    input.oncancel = finish;
    setPicking(true);
    addEventListener('focus', back, { once: true });
    input.click();
  }
  $('btn-uploads-close').onclick = async () => {
    if (running()) {
      const v = await modal({ title: 'Stop uploading?', text: 'Files not uploaded yet are cancelled. Files already uploaded stay.', ok: 'Stop uploads', danger: true });
      if (!v) return;
      cancelAll();
    }
    if (verifying) verifying.ctrl.abort();
    verifyQueue.length = 0;
    $('up-verify').replaceChildren();
    reveal($('uploads'), false); $('up-list').replaceChildren();
    totalBytes = sentBytes = doneCount = allCount = failedCount = cancelledCount = 0;
  };
  $('btn-uploads-cancel').onclick = () => { if (running()) cancelAll(); else if (verifying) verifying.ctrl.abort(); };
  $('btn-uploads-toggle').onclick = () => $('uploads').classList.toggle('collapsed');
  addEventListener('beforeunload', (e) => { if (running()) e.preventDefault(); });

  const hasFiles = (e) => e.dataTransfer && [...e.dataTransfer.types].includes('Files');
  let dragDepth = 0;
  addEventListener('dragenter', (e) => {
    if (!hasFiles(e)) return;
    dragDepth++;
    $('drop-target').textContent = view === 'files' && cwd !== '/' ? base(cwd) : 'My files';
    $('drop').classList.remove('hidden');
  });
  addEventListener('dragleave', (e) => { if (hasFiles(e) && --dragDepth <= 0) { dragDepth = 0; $('drop').classList.add('hidden'); } });
  addEventListener('dragover', (e) => { if (hasFiles(e)) e.preventDefault(); });
  addEventListener('drop', async (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    dragDepth = 0;
    $('drop').classList.add('hidden');
    // entries must be taken before the first await: the drop data goes away after
    const items = [...e.dataTransfer.items].map((i) => i.webkitGetAsEntry && i.webkitGetAsEntry()).filter(Boolean);
    const loose = items.length ? [] : [...e.dataTransfer.files].map((f) => ({ file: f, rel: f.name }));
    const batch = newBatch();
    if (view !== 'files') location.hash = '#/files/';
    if (!items.length) return enqueue(loose, batch);
    scanInto(batch, (emit) => Promise.all(items.map((it) => walkEntry(it, '', emit, batch))));
  });

  // scanInto lists a folder for a batch. Big folders take a while: the panel
  // shows at once and the first files upload while the rest are being found.
  async function scanInto(batch, walk) {
    batch.scanning = true;
    scans.add(batch);
    showPanel();
    const found = [];
    const flush = () => { if (found.length && !batch.cancelled) enqueue(found.splice(0), batch); };
    const timer = setInterval(flush, 200);
    try {
      await walk((f) => { found.push(f); if (found.length >= 100) flush(); });
    } catch (err) {
      toast('Some files could not be read: ' + err.message, true);
    } finally {
      clearInterval(timer);
      flush();
      batch.scanning = false;
      scans.delete(batch);
      updateTotal();
      if (!running()) startVerify();
    }
  }
  // walkHandle lists a folder opened with showDirectoryPicker.
  async function walkHandle(dir, prefix, emit, batch) {
    const work = [];
    for await (const h of dir.values()) {
      if (batch.cancelled) break;
      if (h.kind === 'file') {
        if (JUNK.test(h.name)) continue;
        work.push(limited(() => h.getFile()).then((file) => { if (!batch.cancelled) emit({ file, rel: prefix + h.name }); }, () => {}));
      } else work.push(walkHandle(h, prefix + h.name + '/', emit, batch));
    }
    await Promise.all(work);
  }

  // walkEntry lists a dropped folder, reading many files at once.
  const JUNK = /^(\.DS_Store|Thumbs\.db|desktop\.ini|\._.*)$/i;
  let readers = 0;
  const readerWait = [];
  async function limited(fn) { // at most 64 files opened at once
    while (readers >= 64) await new Promise((r) => readerWait.push(r));
    readers++;
    try { return await fn(); }
    finally { readers--; const w = readerWait.shift(); if (w) w(); }
  }
  const readFile = (entry) => limited(() => new Promise((res, rej) => entry.file(res, rej)));
  async function walkEntry(entry, prefix, emit, batch) {
    if (batch.cancelled) return;
    if (entry.isFile) {
      if (JUNK.test(entry.name)) return;
      const file = await readFile(entry).catch(() => null);
      if (file && !batch.cancelled) emit({ file, rel: prefix + file.name });
      return;
    }
    if (!entry.isDirectory) return;
    const reader = entry.createReader();
    const work = [];
    for (;;) {
      const kids = await new Promise((res, rej) => reader.readEntries(res, rej));
      if (!kids.length || batch.cancelled) break;
      work.push(...kids.map((c) => walkEntry(c, prefix + entry.name + '/', emit, batch)));
    }
    await Promise.all(work);
  }

  const queue = []; // waiting
  const active = new Set(); // uploading now
  const inFlight = new Set(); // paths waiting or uploading: dropping the same folder twice adds nothing
  const scans = new Set(); // dropped folders still being listed
  const ROWS_WAITING = 20; // waiting files shown in the list; the rest are counted
  const ROWS_KEEP = 150; // finished rows kept in the list
  let totalBytes = 0, sentBytes = 0, doneCount = 0, allCount = 0, failedCount = 0, cancelledCount = 0;
  let runStart = 0, runBase = 0;
  const running = () => active.size > 0 || queue.length > 0 || scans.size > 0;
  const newBatch = () => ({ dest: view === 'files' ? cwd : '/', count: 0, scanning: false, cancelled: false, conflict: '' });
  const showPanel = () => { reveal($('uploads'), true); $('uploads').classList.remove('collapsed'); updateTotal(); };

  function enqueue(list, batch) {
    if (batch.cancelled) return;
    showPanel();
    for (const { file, rel } of list) {
      if (JUNK.test(file.name)) continue;
      const path = join(batch.dest, rel);
      if (inFlight.has(path)) continue;
      inFlight.add(path);
      const job = { file, rel, path, batch, ctrl: new AbortController(), state: '' };
      queue.push(job);
      batch.count++;
      totalBytes += file.size;
      allCount++;
    }
    fillRows();
    updateTotal();
    pump();
  }
  function makeRow(job) {
    job.row = el('div', { class: 'up' }, iconFor(job.file.name),
      el('div', {}, el('div', { class: 'n', title: job.rel }, job.rel), el('div', { class: 'bar' }, el('i')), el('div', { class: 'm' }, 'Waiting…')),
      el('button', { class: 'icon-btn x', title: 'Cancel', onclick: () => cancelJob(job) }, icon('x')));
    $('up-list').append(job.row);
  }
  // fillRows shows the next few waiting files and drops old finished rows.
  function fillRows() {
    for (let i = 0; i < Math.min(ROWS_WAITING, queue.length); i++) if (!queue[i].row) makeRow(queue[i]);
    const list = $('up-list');
    let extra = list.children.length - ROWS_KEEP - ROWS_WAITING - active.size;
    for (const r of [...list.children].reverse()) {
      if (extra <= 0) break;
      if (r.matches('.done, .err, .cancelled, .skipped')) { r.remove(); extra--; }
    }
  }
  function cancelJob(job) {
    if (job.state === 'active') return job.ctrl.abort();
    if (job.state) { if (job.row) job.row.remove(); return; } // finished: x removes it from the list
    const i = queue.indexOf(job);
    if (i >= 0) queue.splice(i, 1);
    settle(job, 'cancelled');
    fillRows();
    updateTotal();
  }
  function cancelAll() {
    for (const b of scans) b.cancelled = true;
    scans.clear();
    for (const j of queue.splice(0)) settle(j, 'cancelled');
    for (const j of active) j.ctrl.abort();
    updateTotal();
  }
  function settle(job, res) {
    job.state = res;
    inFlight.delete(job.path);
    if (res === 'done' || res === 'skipped') verifyQueue.push(job);
    if (res === 'cancelled') { allCount--; cancelledCount++; totalBytes -= job.file.size; }
    else doneCount++;
    if (res === 'failed') failedCount++;
    if (res === 'skipped') sentBytes += job.file.size;
    if (!job.row) return;
    job.row.classList.add(res === 'failed' ? 'err' : res);
    if (res === 'cancelled') job.row.querySelector('.m').textContent = 'Cancelled';
    if (res === 'skipped') job.row.querySelector('.m').textContent = 'Skipped: already there';
    job.row.querySelector('.x').title = 'Remove from list';
  }

  let drawQueued = false;
  function updateTotal() {
    if (drawQueued) return;
    drawQueued = true;
    requestAnimationFrame(drawTotal);
  }
  function drawTotal() {
    drawQueued = false;
    const busy = running();
    if (busy && !runStart) { runStart = performance.now(); runBase = sentBytes; }
    const finding = scans.size > 0;
    $('up-total').style.width = (totalBytes ? (sentBytes / totalBytes) * 100 : 0).toFixed(1) + '%';
    $('up-total').parentElement.classList.toggle('busy', finding && !sentBytes);
    drawUploadBtn();
    $('uploads').classList.toggle('finding', finding || (!!verifying && !busy));
    $('up-title').textContent = finding ? (allCount ? `Finding files… ${allCount} so far` : 'Reading the folder…')
      : busy ? `Uploading ${doneCount} of ${allCount}`
      : verifying ? `Checking uploads… ${verifying.allBytes ? Math.floor((verifying.bytes / verifying.allBytes) * 100) : 0}%`
      : `${doneCount} of ${allCount} uploaded`;
    let sub = '';
    if (busy) {
      const secs = (performance.now() - runStart) / 1000;
      const rate = Math.max(0, sentBytes - runBase) / Math.max(secs, 0.001);
      sub = `${fmtSize(sentBytes)} of ${fmtSize(totalBytes)}` + (secs > 2 && rate > 0 ? ` · ${fmtSize(rate)}/s` : '');
      const left = rate > 0 && !finding ? (totalBytes - sentBytes) / rate : 0;
      if (secs > 4 && left > 5) sub += left > 90 ? ` · about ${Math.round(left / 60)} min left` : ` · ${Math.ceil(left)} s left`;
    } else if (verifying) {
      runStart = 0;
      sub = `Comparing ${verifying.total} file${verifying.total > 1 ? 's' : ''} with the ones on this computer`;
    } else {
      runStart = 0;
      sub = allCount ? fmtSize(totalBytes) : '';
    }
    if (offlineWaiters) sub = 'Waiting for connection: uploads go on by themselves when the server can be reached again';
    if (failedCount) sub += ` · ${failedCount} failed`;
    if (cancelledCount && !busy) sub += ` · ${cancelledCount} cancelled`;
    $('up-sub').textContent = sub;
    $('btn-uploads-cancel').classList.toggle('hidden', !busy && !verifying);
    $('btn-uploads-cancel').textContent = busy ? 'Cancel all' : 'Stop checking';
    const hidden = queue.length - Math.min(queue.length, ROWS_WAITING);
    $('up-more').textContent = hidden ? `+ ${hidden} more waiting` : '';
    $('up-more').classList.toggle('hidden', !hidden);
  }

  const SMALL_AT_ONCE = 6, BIG_AT_ONCE = 3;
  let lastRefresh = 0;
  let refreshTimer;
  function refreshSoon() {
    // the file list follows along, at most every 3 s while uploading
    clearTimeout(refreshTimer);
    const wait = running() ? Math.max(0, 3000 - (Date.now() - lastRefresh)) : 0;
    refreshTimer = setTimeout(() => { lastRefresh = Date.now(); if (view === 'files') loadFiles(); loadMe().catch(() => {}); }, wait);
  }
  function pump() {
    while (queue.length && active.size < (queue[0].file.size > SMALL_FILE ? BIG_AT_ONCE : SMALL_AT_ONCE)) {
      const job = queue.shift();
      if (!job.row) makeRow(job);
      $('up-list').prepend(job.row); // uploading now on top, then finished, then waiting
      job.state = 'active';
      active.add(job);
      uploadFile(job).then((res) => {
        active.delete(job);
        settle(job, res);
        fillRows();
        updateTotal();
        pump();
        refreshSoon();
        if (!running()) startVerify();
      });
    }
    fillRows();
  }

  // ---------- checking uploads ----------
  // Once everything is uploaded each file is compared with the original:
  // there, same size and the same content hash (see hash.js), so a file
  // that went missing, got cut short or was changed on the way is found.
  const verifyQueue = []; // finished jobs not checked yet
  let verifying = null;
  async function startVerify() {
    if (verifying || running() || !verifyQueue.length || !window.avHash) return;
    const jobs = verifyQueue.splice(0);
    const v = verifying = { ctrl: new AbortController(), total: jobs.length, bytes: 0, allBytes: jobs.reduce((a, j) => a + j.file.size, 0) };
    const signal = v.ctrl.signal;
    $('up-verify').replaceChildren();
    updateTotal();
    const problems = [];
    let error = '';
    try {
      const remote = await remoteHashes(jobs.map((j) => j.path), jobs.map((j) => j.file.size), signal);
      let next = 0;
      const worker = async () => {
        while (next < jobs.length && !signal.aborted) {
          const j = jobs[next++];
          const r = remote.get(j.path);
          let why = '';
          if (!r || r.missing) why = 'missing on AeroVault';
          else if (r.error) why = 'could not be read on AeroVault: ' + r.error;
          else if (r.size !== j.file.size) why = `wrong size on AeroVault (${fmtSize(r.size)} instead of ${fmtSize(j.file.size)})`;
          if (why) { v.bytes += j.file.size; updateTotal(); }
          else {
            let h;
            try { h = await window.avHash.contentHash(j.file, { signal, progress: (n) => { v.bytes += n; updateTotal(); } }); }
            catch (e) { if (signal.aborted) return; why = 'could not be read on this computer'; }
            if (h && h !== r.hash) why = 'content is different from the file on this computer';
          }
          if (r && r.at) j.at = r.at; // auto-sort moved it: that is where it is, and where it is sent again
          if (why) problems.push({ job: j, why: j.state === 'skipped' ? why + ' (it was already there, yours was skipped)' : why });
        }
      };
      await Promise.all([worker(), worker()]);
    } catch (e) {
      if (!signal.aborted) error = e.message;
    }
    verifying = null;
    updateTotal();
    drawVerify(jobs.length, problems, signal.aborted, error);
    if (verifyQueue.length) startVerify();
  }
  // remoteHashes asks the server for content hashes, a few hundred files
  // or about a gigabyte at a time.
  async function remoteHashes(paths, sizes, signal) {
    const out = new Map();
    for (let i = 0; i < paths.length && !signal.aborted;) {
      const group = [];
      let bytes = 0;
      while (i < paths.length && group.length < 300 && (bytes < (1 << 30) || !group.length)) { bytes += sizes[i]; group.push(paths[i++]); }
      const r = await fetch('/api/files/hashes', { method: 'POST', headers: { 'X-AV': '1', 'Content-Type': 'application/json' }, body: JSON.stringify({ paths: group }), signal });
      if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || r.statusText);
      for (const it of (await r.json()).items) out.set(it.path, it);
    }
    return out;
  }
  function drawVerify(n, problems, stopped, error) {
    const box = $('up-verify');
    if (error) return box.replaceChildren(el('div', { class: 'vf warn' }, icon('triangle-alert'), el('span', {}, 'Could not check the uploads: ' + error)));
    if (stopped) return box.replaceChildren(el('div', { class: 'vf' }, icon('info'), el('span', {}, 'Checking stopped.')));
    if (!problems.length) {
      return box.replaceChildren(el('div', { class: 'vf ok' }, icon('shield-check'),
        el('span', {}, n === 1 ? 'Checked: the file on AeroVault is identical to yours' : `Checked: all ${n} files on AeroVault are identical to yours`)));
    }
    const list = el('div', { class: 'vf-list' }, ...problems.slice(0, 50).map((p) => el('div', { class: 'vf-item', title: p.job.path },
      el('b', {}, p.job.rel), el('span', {}, p.why))));
    if (problems.length > 50) list.append(el('div', { class: 'vf-item' }, el('span', {}, `…and ${problems.length - 50} more`)));
    box.replaceChildren(el('div', { class: 'vf warn' }, icon('triangle-alert'),
      el('span', { class: 'grow' }, `${problems.length} of ${n} file${n > 1 ? 's are' : ' is'} not right on AeroVault`),
      el('button', { class: 'btn small', onclick: () => { box.replaceChildren(); reupload(problems.map((p) => p.job)); } }, icon('upload'), 'Upload again')), list);
  }
  // reupload sends files again over whatever is there now.
  function reupload(jobs) {
    const batch = { ...newBatch(), dest: '/', conflict: 'replace' };
    enqueue(jobs.map((j) => ({ file: j.file, rel: (j.at || j.path).slice(1) })), batch);
  }

  // ---------- check a folder against one on this computer ----------
  // Lists both, then compares: missing here or there, different size,
  // different content (hashes), and which copy is newer by its date.
  let ck = null;
  function openCheck(path) {
    if (ck && ck.ctrl) ck.ctrl.abort();
    ck = { path, ctrl: null, upload: [] };
    const name = path === '/' ? 'My files' : base(path);
    $('ck-title').textContent = `Check "${name}" against my computer`;
    $('ck-text').textContent = `Choose the same folder on this computer (the one you uploaded "${name}" from). Every file in it is compared with ${path === '/' ? 'My files' : path} on AeroVault: what is missing, what is different, and which copy is newer. Nothing is changed until you choose to upload.`;
    $('ck-status').textContent = '';
    $('ck-results').replaceChildren();
    $('ck-meter').classList.add('hidden');
    $('ck-pick').classList.remove('hidden');
    $('ck-pick').disabled = false;
    $('ck-upload').classList.add('hidden');
    $('ck-content-row').classList.remove('hidden');
    if (!$('check').open) $('check').showModal();
  }
  $('check').addEventListener('close', () => { if (ck && ck.ctrl) ck.ctrl.abort(); });
  const ckStatus = (t) => { $('ck-status').textContent = t; };
  const ckMeter = (frac) => {
    $('ck-meter').classList.toggle('hidden', frac == null);
    $('ck-meter').classList.toggle('busy', frac === -1);
    if (frac != null && frac >= 0) $('ck-meter').firstElementChild.style.width = (frac * 100).toFixed(1) + '%';
  };

  // pickLocalFolder resolves to [{rel, file}] (rel without the folder's own
  // name), or null when nothing was chosen.
  async function pickLocalFolder(signal) {
    const files = [];
    if (typeof window.showDirectoryPicker === 'function') {
      let dir;
      try { dir = await window.showDirectoryPicker({ id: 'av-check', mode: 'read' }); }
      catch (e) { if (e.name === 'AbortError') return null; dir = null; }
      if (dir) {
        ckMeter(-1);
        const tick = setInterval(() => ckStatus(`Reading your folder… ${files.length} files`), 250);
        try { await walkHandle(dir, '', (f) => files.push(f), { get cancelled() { return signal.aborted; } }); }
        finally { clearInterval(tick); }
        return files;
      }
    }
    // the classic folder picker: the browser reads the whole folder first
    return new Promise((resolve) => {
      const input = el('input', { type: 'file', webkitdirectory: '', multiple: '', class: 'hidden' });
      document.body.append(input);
      const done = (v) => { input.remove(); removeEventListener('focus', back); resolve(v); };
      const back = () => setTimeout(() => { if (input.isConnected) { ckStatus('Reading your folder…'); ckMeter(-1); } }, 300);
      input.onchange = () => done([...input.files].filter((f) => !JUNK.test(f.name))
        .map((f) => ({ file: f, rel: (f.webkitRelativePath || f.name).split('/').slice(1).join('/') || f.name })));
      input.oncancel = () => done(null);
      addEventListener('focus', back, { once: true });
      input.click();
    });
  }

  $('ck-pick').onclick = async () => {
    const c = ck;
    c.ctrl = new AbortController();
    const signal = c.ctrl.signal;
    const content = $('ck-content').checked;
    $('ck-pick').disabled = true;
    $('ck-results').replaceChildren();
    $('ck-upload').classList.add('hidden');
    try {
      const local = await pickLocalFolder(signal);
      if (!local) { ckStatus(''); ckMeter(null); return; }
      if (signal.aborted) return;
      ckStatus(`Listing ${c.path === '/' ? 'My files' : base(c.path)} on AeroVault…`);
      ckMeter(-1);
      const tree = await api('GET', '/api/files/tree?path=' + q(c.path));
      const remote = new Map(tree.files.map((f) => [f.path, f]));
      const res = { same: 0, missing: [], onlyThere: [], newerHere: [], newerThere: [], differ: [] };
      const sorted = (f, r) => (f.lastModified > r.mtime + 2000 ? res.newerHere : r.mtime > f.lastModified + 2000 ? res.newerThere : res.differ);
      const toHash = [];
      const seen = new Set();
      for (const { rel, file } of local) {
        seen.add(rel);
        const r = remote.get(rel);
        if (!r) res.missing.push({ rel, file });
        else if (r.size !== file.size) sorted(file, r).push({ rel, file, why: `${fmtSize(file.size)} here, ${fmtSize(r.size)} on AeroVault` });
        else if (content) toHash.push({ rel, file, r });
        else res.same++;
      }
      for (const r of tree.files) if (!seen.has(r.path) && !JUNK.test(base('/' + r.path))) res.onlyThere.push({ rel: r.path });
      if (toHash.length) {
        const all = toHash.reduce((a, x) => a + x.file.size, 0);
        let doneBytes = 0;
        const show = () => { ckStatus(`Comparing contents… ${fmtSize(doneBytes)} of ${fmtSize(all)}`); ckMeter(all ? doneBytes / all : 1); };
        show();
        const hashes = await remoteHashes(toHash.map((x) => join(c.path, x.rel)), toHash.map((x) => x.file.size), signal);
        let next = 0;
        const worker = async () => {
          while (next < toHash.length && !signal.aborted) {
            const x = toHash[next++];
            const r = hashes.get(join(c.path, x.rel));
            let h = '';
            try { h = await window.avHash.contentHash(x.file, { signal, progress: (n) => { doneBytes += n; show(); } }); }
            catch (e) { if (signal.aborted) return; }
            if (r && !r.missing && !r.error && h && h === r.hash) res.same++;
            else sorted(x.file, x.r).push({ rel: x.rel, file: x.file, why: !h ? 'could not be read here' : r && r.error ? 'could not be read on AeroVault' : 'same size, different content' });
          }
        };
        await Promise.all([worker(), worker()]);
      }
      if (signal.aborted) return;
      ckMeter(null);
      drawCheck(c, res, local.length, tree.truncated, content);
    } catch (e) {
      if (!signal.aborted) { ckMeter(null); ckStatus('Could not check: ' + e.message); }
    } finally {
      $('ck-pick').disabled = false;
      $('ck-pick').querySelector('span').textContent = 'Choose another folder…';
    }
  };

  function drawCheck(c, res, n, truncated, content) {
    const problems = res.missing.length + res.newerHere.length + res.newerThere.length + res.differ.length;
    ckStatus(problems ? `${n} files on this computer: ${res.same} identical, ${problems} to look at.`
      : `All ${n} files on this computer are on AeroVault and identical${content ? ' (contents compared)' : ' (same size)'}.`);
    const group = (items, title, cls, help, open) => {
      if (!items.length) return null;
      const list = el('div', { class: 'ck-list' }, ...items.slice(0, 300).map((x) => el('div', { class: 'ck-item', title: x.rel },
        el('span', {}, x.rel), x.why ? el('span', { class: 'muted' }, x.why) : null)));
      if (items.length > 300) list.append(el('div', { class: 'ck-item muted' }, `…and ${items.length - 300} more`));
      return el('details', { class: 'ck-group ' + cls, open: open || null },
        el('summary', {}, el('b', {}, String(items.length)), ' ', title), el('p', { class: 'muted small' }, help), list);
    };
    $('ck-results').replaceChildren(...[
      !problems ? el('div', { class: 'vf ok' }, icon('shield-check'), el('span', {}, 'Everything is backed up correctly.')) : null,
      group(res.missing, 'missing on AeroVault', 'bad', 'On this computer but not on AeroVault (never uploaded, or deleted there).', true),
      group(res.newerHere, 'newer on this computer', 'bad', 'Changed here after the copy on AeroVault: uploading replaces the old copy (it is kept under Versions if versioning is on).', true),
      group(res.differ, 'different, same date', 'bad', 'Same name and date but not the same file: the copy on AeroVault may be damaged. Uploading replaces it with yours.', true),
      group(res.newerThere, 'newer on AeroVault', 'warn', 'Changed on AeroVault after the copy on this computer (edited in the browser, or from another device). Left as they are.', false),
      group(res.onlyThere, 'only on AeroVault', 'info', 'Not in the folder on this computer. Left as they are.', false),
      truncated ? el('p', { class: 'muted small' }, 'This folder is very large: only the first 200,000 files on AeroVault were compared.') : null,
    ].filter(Boolean));
    c.upload = [...res.missing, ...res.newerHere, ...res.differ];
    const b = $('ck-upload');
    b.classList.toggle('hidden', !c.upload.length);
    b.querySelector('span').textContent = `Upload ${c.upload.length} missing and changed`;
    $('ck-pick').classList.toggle('hidden', c.upload.length > 0);
  }
  $('ck-upload').onclick = () => {
    const c = ck;
    if (!c || !c.upload.length) return;
    const batch = { ...newBatch(), dest: c.path, conflict: 'replace' };
    enqueue(c.upload.map((x) => ({ file: x.file, rel: x.rel })), batch);
    $('check').close();
  };

  // existsThere looks the file up in its folder's listing, fetched once per
  // folder and upload batch.
  async function existsThere(job) {
    const b = job.batch;
    const dir = parent(job.path);
    b.listings = b.listings || new Map();
    if (!b.listings.has(dir)) {
      b.listings.set(dir, api('GET', '/api/files?path=' + q(dir))
        .then((d) => new Set(d.entries.filter((e) => !e.isDir).map((e) => e.name)), () => new Set()));
    }
    return (await b.listings.get(dir)).has(base(job.path));
  }

  // askReplace asks what to do with a file that is already there, one
  // question at a time, and can answer for the rest of the upload.
  let asking = Promise.resolve();
  function askReplace(job) {
    const b = job.batch;
    const p = asking.then(async () => {
      if (b.conflict) return b.conflict === 'replace';
      if (job.ctrl.signal.aborted) return false;
      const many = b.count > 1 || b.scanning;
      const v = await modal({
        title: 'File already exists', text: `"${job.path}" is already there.`, ok: 'OK',
        fields: [{ id: 'do', label: 'What to do', type: 'select', value: 'replace', options: [
          ['replace', 'Replace it'], ['skip', 'Skip it'],
          ...(many ? [['replace-all', 'Replace all files already there'], ['skip-all', 'Skip all files already there']] : [])] }],
      });
      const d = v ? v.do : 'skip';
      if (d.endsWith('-all')) b.conflict = d.slice(0, -4);
      return d.startsWith('replace');
    });
    asking = p.catch(() => {});
    return p;
  }

  // waitForServer returns once the server answers again (Wi-Fi back, Pi
  // back up). Uploads wait for it instead of failing.
  let offlineWaiters = 0;
  async function waitForServer(signal) {
    offlineWaiters++;
    updateTotal();
    try {
      for (;;) {
        if (signal.aborted) throw new DOMException('Cancelled', 'AbortError');
        try {
          const r = await fetch('/healthz', { cache: 'no-store', signal });
          if (r.ok) return;
        } catch (e) { if (signal.aborted) throw e; }
        await new Promise((res) => {
          const done = () => { clearTimeout(t); removeEventListener('online', done); signal.removeEventListener('abort', done); res(); };
          const t = setTimeout(done, 5000);
          addEventListener('online', done);
          signal.addEventListener('abort', done);
        });
      }
    } finally { offlineWaiters--; updateTotal(); }
  }

  // uploadFile resolves to done, skipped, failed or cancelled.
  async function uploadFile(job) {
    const { file, path, row } = job;
    const signal = job.ctrl.signal;
    const bar = row.querySelector('.bar i');
    const meta = row.querySelector('.m');
    const started = performance.now();
    let overwrite = job.batch.conflict === 'replace'; // "Upload again" and fixes from a check replace at once
    let sent = 0;
    let up = null;
    const count = (n) => { sent += n; sentBytes += n; };
    const pause = (ms) => new Promise((res) => setTimeout(res, ms));
    const aborted = () => new DOMException('Cancelled', 'AbortError');
    // run a request again once the server is back, if the network dropped
    const net = async (fn) => {
      for (;;) {
        try { return await fn(); } catch (e) {
          if (signal.aborted || !(e instanceof TypeError)) throw e;
          meta.textContent = 'Waiting for connection…';
          await waitForServer(signal);
        }
      }
    };
    const doneText = () => {
      const secs = (performance.now() - started) / 1000;
      meta.textContent = `${fmtSize(file.size)} · done in ${secs < 1 ? '<1' : Math.round(secs)} s`;
    };
    meta.textContent = 'Starting…';
    try {
      // Already there? Decide before sending anything, so a replaced file
      // goes up once (not first refused, then sent again).
      if (!overwrite && await existsThere(job)) {
        if (!(await askReplace(job))) return 'skipped';
        overwrite = true;
      }
      if (signal.aborted) throw aborted();
      if (file.size <= SMALL_FILE) {
        // One request: no session, no finish call. Most photos take this path.
        const put = async () => {
          for (let attempt = 1; ; attempt++) {
            let r;
            try {
              r = await fetch(`/api/files/content?path=${q(path)}&overwrite=${overwrite ? 1 : 0}&mtime=${file.lastModified || 0}`, { method: 'PUT', headers: { 'X-AV': '1' }, body: file, signal });
            } catch (e) {
              if (signal.aborted) throw e;
              if (attempt >= 3 || !navigator.onLine) {
                meta.textContent = 'Waiting for connection…';
                await waitForServer(signal);
                meta.textContent = 'Starting…';
                attempt = 0;
                continue;
              }
              meta.textContent = `Connection hiccup, retrying (${attempt})…`;
              await pause(1000 * attempt);
              continue;
            }
            if (r.ok) return;
            const msg = (await r.json().catch(() => ({}))).error || r.statusText;
            if (r.status >= 500 && attempt < 5 && !signal.aborted) { await pause(1000 * attempt); continue; }
            throw new Error(msg);
          }
        };
        try { await put(); }
        catch (e) {
          if (signal.aborted || !/exists/.test(e.message)) throw e;
          if (!(await askReplace(job))) return 'skipped';
          overwrite = true;
          await put();
        }
        count(file.size);
        posterFromUpload(file, path);
        bar.style.width = '100%';
        doneText();
        return 'done';
      }
      try {
        up = await net(() => api('POST', '/api/uploads', { path, size: file.size, overwrite }));
      } catch (e) {
        if (!/exists/.test(e.message)) throw e;
        if (!(await askReplace(job))) return 'skipped';
        overwrite = true;
        up = await api('POST', '/api/uploads', { path, size: file.size, overwrite });
      }
      if (signal.aborted) throw aborted();
      const chunk = up.chunkSize;
      const offsets = [];
      for (let o = 0; o < file.size; o += chunk) offsets.push(o);
      const progress = () => {
        bar.style.width = (file.size ? (sent / file.size) * 100 : 100).toFixed(1) + '%';
        const secs = (performance.now() - started) / 1000;
        const rate = sent / Math.max(secs, 0.001);
        const left = rate > 0 ? Math.max(0, (file.size - sent) / rate) : 0;
        meta.textContent = `${fmtSize(sent)} of ${fmtSize(file.size)} · ${fmtSize(rate)}/s` + (left > 3 ? ` · ${Math.ceil(left)} s left` : '');
        updateTotal();
      };
      const worker = async () => {
        while (offsets.length && !signal.aborted) {
          const off = offsets.shift();
          const blob = file.slice(off, off + chunk);
          for (let attempt = 1; ; attempt++) {
            try {
              const r = await fetch(`/api/uploads/${up.id}?offset=${off}`, { method: 'PUT', headers: { 'X-AV': '1' }, body: blob, signal });
              if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || r.statusText);
              break;
            } catch (e) {
              if (signal.aborted) throw e;
              if (e instanceof TypeError && (attempt >= 3 || !navigator.onLine)) {
                // network gone: wait for it, then carry on where this file was
                meta.textContent = 'Waiting for connection…';
                await waitForServer(signal);
                attempt = 0;
                continue;
              }
              if (attempt >= 5) throw e;
              meta.textContent = `Connection hiccup, retrying (${attempt})…`;
              await pause(1000 * attempt);
            }
          }
          count(blob.size);
          progress();
        }
      };
      await Promise.all(Array.from({ length: Math.min(PARALLEL, offsets.length) }, worker));
      if (signal.aborted) throw aborted();
      await net(() => api('POST', `/api/uploads/${up.id}/finish?overwrite=${overwrite ? 1 : 0}&mtime=${file.lastModified || 0}`));
      posterFromUpload(file, path);
      progress();
      doneText();
      return 'done';
    } catch (e) {
      if (signal.aborted) {
        if (up) fetch(`/api/uploads/${up.id}`, { method: 'DELETE', headers: { 'X-AV': '1' } }).catch(() => {});
        sentBytes -= sent;
        return 'cancelled';
      }
      bar.style.width = '100%';
      meta.textContent = 'Failed: ' + e.message;
      sentBytes += file.size - sent;
      return 'failed';
    }
  }

  // ---------- admin: users ----------
  async function loadUsers() {
    document.title = 'Admin · ' + window.avTheme.name();
    let users;
    try { users = await api('GET', '/api/admin/users'); } catch (e) { return toast(e.message, true); }
    $('users').replaceChildren(...users.map((u) => el('tr', {},
      el('td', {}, el('div', { class: 'user' }, el('div', { class: 'avatar' }, u.username.slice(0, 1)), u.username, u.isAdmin ? el('span', { class: 'pill admin' }, 'admin') : null,
        u.twoFactor ? el('span', { class: 'pill tfa', title: '2-step login is on' }, '2FA') : null)),
      el('td', { class: 'num muted' }, fmtSize(u.usedBytes)),
      el('td', { class: 'num muted hide-sm' }, u.quotaBytes ? fmtSize(u.quotaBytes) : 'Unlimited'),
      el('td', { class: 'acts' },
        el('button', { class: 'icon-btn', title: 'Edit quota and role', onclick: () => editUser(u) }, icon('pencil')),
        el('button', { class: 'icon-btn', title: 'Reset password', onclick: () => resetPw(u) }, icon('key-round')),
        u.twoFactor ? el('button', { class: 'icon-btn', title: 'Turn off 2-step login (lost phone)', onclick: () => reset2FA(u) }, icon('fingerprint')) : null,
        u.id === me.id ? null : el('button', { class: 'icon-btn danger', title: 'Delete user', onclick: () => delUser(u) }, icon('trash-2'))))));
  }

  $('form-user').onsubmit = async (e) => {
    e.preventDefault();
    try {
      await api('POST', '/api/admin/users', {
        username: $('nu-name').value.trim(), password: $('nu-pass').value,
        isAdmin: $('nu-admin').checked, quotaBytes: Math.round((+$('nu-quota').value || 0) * 1024 ** 3),
      });
      e.target.reset();
      toast('User created');
      loadUsers();
    } catch (err) { toast(err.message, true); }
  };

  async function editUser(u) {
    const v = await modal({ title: 'Edit ' + u.username, fields: [
      { id: 'quota', label: 'Quota in GB (0 = unlimited)', type: 'number', value: u.quotaBytes ? String(+(u.quotaBytes / 1024 ** 3).toFixed(2)) : '0' },
      { id: 'role', label: 'Role', type: 'select', value: u.isAdmin ? 'admin' : 'user', options: [['user', 'User'], ['admin', 'Administrator']] }], ok: 'Save' });
    if (!v) return;
    try {
      await api('POST', '/api/admin/users/' + u.id, { isAdmin: v.role === 'admin', quotaBytes: Math.round((+v.quota || 0) * 1024 ** 3) });
      toast('Saved');
      loadUsers(); loadMe();
    } catch (e) { toast(e.message, true); }
  }

  async function reset2FA(u) {
    const v = await modal({ title: 'Turn off 2-step login for ' + u.username + '?', text: 'Only do this when they have lost their phone and their recovery codes. They can turn it on again in Settings.', ok: 'Turn off', danger: true });
    if (!v) return;
    try { await api('POST', `/api/admin/users/${u.id}/2fa-off`); toast('2-step login turned off for ' + u.username); loadUsers(); if (u.id === me.id) loadMe(); }
    catch (e) { toast(e.message, true); }
  }

  async function resetPw(u) {
    const v = await modal({ title: 'Reset password for ' + u.username, text: 'This signs the user out on every device.',
      fields: [{ id: 'pw', label: 'New password (min 8 characters)', type: 'password' }], ok: 'Reset password' });
    if (!v) return;
    try { await api('POST', `/api/admin/users/${u.id}/password`, { password: v.pw }); toast('Password reset'); }
    catch (e) { toast(e.message, true); }
  }

  async function delUser(u) {
    const v = await modal({ title: `Delete ${u.username}?`, text: 'The account and all of its files are permanently deleted. Existing backups are not touched.', ok: 'Delete user', danger: true });
    if (!v) return;
    try { await api('DELETE', '/api/admin/users/' + u.id); toast('User deleted'); loadUsers(); }
    catch (e) { toast(e.message, true); }
  }

  // ---------- admin: backups ----------
  let backupPoll;
  // ---------- off-site copy ----------
  let osPoll;
  function drawOffsite(d) {
    const c = d.config;
    if (d.force || !(document.activeElement && document.activeElement.closest('#offsite'))) {
      $('os-on').checked = c.enabled;
      $('os-endpoint').value = c.endpoint; $('os-region').value = c.region; $('os-bucket').value = c.bucket;
      $('os-prefix').value = c.prefix; $('os-access').value = c.accessKey;
      $('os-secret').placeholder = d.hasSecret ? 'saved (type to change)' : '';
      $('os-pass').placeholder = d.hasPassphrase ? 'saved (type to change: starts a new copy)' : '';
      $('os-secret').value = ''; $('os-pass').value = '';
    }
    const st = d.status;
    let t;
    if (st.running) t = `${st.phase[0].toUpperCase() + st.phase.slice(1)}… ${st.total ? `${st.done} of ${st.total} files, ${fmtSize(st.bytes)}` : ''}`;
    else if (st.lastAt) t = (st.lastOk ? 'Last copy ' : 'Last try failed ') + fmtDate(st.lastAt) + ': ' + st.lastText;
    else t = c.enabled ? 'Not sent yet: it goes after the next backup, or use Send now.' : '';
    $('os-status').textContent = t;
    $('os-status').className = 'small ' + (st.running ? '' : st.lastAt && !st.lastOk ? 'error' : 'muted');
    $('os-run').disabled = st.running;
    clearTimeout(osPoll);
    if (st.running && view === 'admin') osPoll = setTimeout(async () => { try { drawOffsite(await api('GET', '/api/admin/offsite')); } catch { /* ignore */ } }, 1500);
  }
  async function loadOffsite() {
    try { drawOffsite({ ...(await api('GET', '/api/admin/offsite')), force: true }); } catch { /* ignore */ }
  }
  const offsiteBody = () => ({ enabled: $('os-on').checked, endpoint: $('os-endpoint').value, region: $('os-region').value, bucket: $('os-bucket').value,
    prefix: $('os-prefix').value, accessKey: $('os-access').value, secretKey: $('os-secret').value, passphrase: $('os-pass').value });
  async function saveOffsite() {
    try { drawOffsite({ ...(await api('PUT', '/api/admin/offsite', offsiteBody())), force: true }); toast('Saved'); return true; } catch (e) { toast(e.message, true); return false; }
  }
  $('os-save').onclick = saveOffsite;
  $('os-on').onchange = saveOffsite;
  $('os-test').onclick = async () => {
    if ($('os-secret').value || $('os-pass').value) { if (!(await saveOffsite())) return; }
    $('os-test').disabled = true;
    try { await api('POST', '/api/admin/offsite/test'); toast('Connected, wrote, read back and decrypted a test file'); } catch (e) { toast(e.message, true); }
    finally { $('os-test').disabled = false; }
  };
  $('os-run').onclick = async () => {
    try { drawOffsite(await api('POST', '/api/admin/offsite/run')); } catch (e) { toast(e.message, true); }
  };

  async function loadBackups() {
    let d;
    try { d = await api('GET', '/api/admin/backups'); } catch (e) { return toast(e.message, true); }
    $('backup-info').textContent = (d.schedule === 'off' ? 'Scheduled backups are off.' : `Runs daily at ${d.schedule}.`) +
      ` Keeps the last ${d.keep} snapshots. Unchanged files are hard-linked, so every snapshot is a full copy that only stores what changed.` +
      ' After each backup AeroVault test-restores it: the database is opened like a restore would, and files are read back and compared with yours.';
    $('btn-backup').disabled = d.running;
    $('btn-backup').querySelector('span').textContent = d.phase === 'checking' ? 'Checking backup…' : d.running ? 'Backup running…' : 'Backup now';
    $('btn-backup-latest').classList.toggle('hidden', !d.snapshots.some((s) => s.onDisk));
    const checkPill = (c) => !c ? el('span', { class: 'muted small' }, '—')
      : el('span', { class: 'pill ' + (c.ok ? 'ok' : 'failed'), title: checkText(c) }, c.ok ? (c.full ? 'Verified (full)' : 'Verified') : 'Problem');
    $('backups').replaceChildren(...d.snapshots.map((s) => el('tr', {},
      el('td', {}, s.name),
      el('td', { class: 'hide-sm' }, el('span', { class: 'pill ' + s.status, title: s.error || '' }, s.status), s.onDisk ? null : el('span', { class: 'muted small' }, ' pruned')),
      el('td', {}, s.status !== 'ok' ? el('span', { class: 'pill ' + s.status, title: s.error || '' }, s.status === 'failed' ? 'Backup failed' : s.status)
        : s.onDisk ? checkPill(s.check) : el('span', { class: 'muted small' }, 'pruned')),
      el('td', { class: 'num muted hide-sm' }, s.files ? `${s.files} (${s.linked} linked)` : '—'),
      el('td', { class: 'num muted hide-sm' }, s.status === 'ok' ? fmtSize(s.bytes) : '—'),
      el('td', { class: 'acts' }, s.onDisk ? el('div', { class: 'btnrow' },
        el('button', { class: 'icon-btn', title: 'Test restore', disabled: d.running, onclick: (e) => {
          const r = e.currentTarget.getBoundingClientRect();
          openMenu(r.right - 230, r.bottom + 4, [
            { icon: 'shield-check', label: 'Quick check', run: () => startCheck(s.name, false) },
            { icon: 'file-search', label: 'Full check (reads every file)', run: () => startCheck(s.name, true) },
          ]);
        } }, icon('shield-check')),
        el('a', { class: 'icon-btn', href: `/api/admin/backups/${s.name}/download`, title: 'Download .tar.zst' }, icon('download'))) : null))));
    const latest = d.snapshots.find((s) => s.onDisk && s.check);
    const box = $('backup-check');
    box.classList.toggle('hidden', !latest && d.phase !== 'checking');
    if (d.phase === 'checking') {
      box.className = 'alert';
      box.replaceChildren(icon('shield-check'), el('span', {}, 'Test-restoring the backup: opening the database and reading files back…'));
    } else if (latest) {
      const c = latest.check;
      box.className = 'alert ' + (c.ok ? 'ok' : 'bad');
      box.replaceChildren(icon(c.ok ? 'shield-check' : 'shield-alert'), el('div', {},
        el('div', {}, el('b', {}, c.ok ? 'Latest backup restores correctly' : 'The latest backup has problems'), ` · ${latest.name}, checked ${fmtDate(c.at)}`),
        el('div', { class: 'small' }, checkText(c)),
        ...(c.problems || []).slice(0, 5).map((p) => el('div', { class: 'small' }, '• ' + p))));
    }
    clearTimeout(backupPoll);
    if (d.running && view === 'admin') backupPoll = setTimeout(loadBackups, 2000);
  }
  function checkText(c) {
    const db = c.db === 'ok' ? `Database OK (${c.users} account${c.users === 1 ? '' : 's'})` : 'Database: ' + c.db;
    const files = `${c.read.toLocaleString()} of ${c.files.toLocaleString()} files read back (${fmtSize(c.bytes)})`;
    const cmp = c.compared ? `, ${c.compared.toLocaleString()} identical to your files` : '';
    return `${db}. ${files}${cmp}. ${c.seconds < 1 ? '<1' : Math.round(c.seconds)} s.`;
  }
  async function startCheck(name, full) {
    try { await api('POST', `/api/admin/backups/${name}/check${full ? '?full=1' : ''}`); toast(full ? 'Full check started' : 'Check started'); loadBackups(); }
    catch (e) { toast(e.message, true); }
  }
  $('btn-backup').onclick = async () => {
    try { await api('POST', '/api/admin/backups'); toast('Backup started'); setTimeout(loadBackups, 500); }
    catch (e) { toast(e.message, true); }
  };

  // ---------- stars ----------
  async function setStar(f, on) {
    try {
      await api('POST', '/api/star', { path: f.path, starred: on });
      f.starred = on;
      const e = entries.find((x) => join(cwd, x.name) === f.path);
      if (e) { e.starred = on; if (view === 'files') renderFiles(); }
      if (view === 'home') loadHome();
      toast(on ? 'Starred' : 'Removed from starred');
      return true;
    } catch (e) { toast(e.message, true); return false; }
  }

  // ---------- markdown & text editor ----------
  const isMarkdown = (name) => ['md', 'markdown'].includes(ext(name));
  const editable = (f) => f && !f.isDir && kindOf(f.name) === 'text' && (f.size || 0) < 2e6;

  // resolve a link or image in a note: web links stay, relative paths point
  // at files next to the note
  function mdURL(notePath) {
    return (href, isImage) => {
      if (/^(https?:|mailto:)/i.test(href)) return isImage ? '' : href;
      if (href.startsWith('#')) return href;
      let target = href.split('#')[0].split('?')[0];
      try { target = decodeURIComponent(target); } catch { /* keep as typed */ }
      const parts = (target.startsWith('/') ? [] : parent(notePath).split('/')).concat(target.split('/'));
      const out = [];
      for (const s of parts) { if (s === '..') out.pop(); else if (s && s !== '.') out.push(s); }
      return contentURL('/' + out.join('/'));
    };
  }
  function renderMD(text, notePath, onTask) {
    const frag = window.avMarkdown.render(text, { url: mdURL(notePath), onTask });
    // external images are blocked by the security policy: show them as links
    for (const img of frag.querySelectorAll('img')) img.onerror = () => img.replaceWith(el('span', { class: 'muted' }, '[image: ' + (img.alt || 'not found') + ']'));
    return frag;
  }

  async function newTextFile(kind) {
    const def = kind === 'md' ? 'Note.md' : 'Untitled.txt';
    const v = await modal({ title: kind === 'md' ? 'New Markdown note' : 'New text file', fields: [{ id: 'name', label: 'Name', value: def }], ok: 'Create' });
    let name = v && v.name.trim();
    if (!name) return;
    if (!name.includes('.')) name += '.' + kind;
    const p = join(cwd, name);
    const body = kind === 'md' ? '# ' + name.replace(/\.[^.]+$/, '') + '\n\n' : '';
    try {
      const r = await fetch('/api/files/content?path=' + q(p), { method: 'PUT', headers: { 'X-AV': '1' }, body });
      const d = await r.json().catch(() => ({}));
      if (!r.ok) throw new Error(d.error || r.statusText);
      showCwd();
      openEditor({ name, path: p, size: body.length, mtime: d.mtime, version: d.version, new: true }, body);
    } catch (e) { toast(e.message, true); }
  }

  const ed = { f: null, saved: '', mtime: 0, mode: 'edit', md: false, saving: false, timer: 0 };
  const edText = $('ed-text');
  const dirty = () => ed.f && edText.value !== ed.saved;

  async function openEditor(f, text) {
    if (!editable(f) && text === undefined) return toast('This file is too big to edit here', true);
    if (text === undefined) {
      try {
        const r = await fetch(contentURL(f.path), { cache: 'no-store' });
        if (!r.ok) throw new Error(r.status === 404 ? 'not found' : r.statusText);
        text = await r.text();
        const lm = Date.parse(r.headers.get('Last-Modified') || '');
        f = { ...f, version: r.headers.get('X-AV-Version') || '' };
        if (lm) f.mtime = Math.floor(lm / 1000);
      } catch (e) { return toast('Could not open: ' + e.message, true); }
    }
    ed.f = f;
    ed.saved = text;
    ed.mtime = f.mtime;
    ed.version = f.version || '';
    ed.md = isMarkdown(f.name);
    edText.value = text;
    edText.classList.toggle('code', !ed.md && !['txt', 'text', 'log', ''].includes(ext(f.name)));
    $('ed-name').textContent = f.name;
    $('ed-mode').classList.toggle('hidden', !ed.md);
    $('ed-tools').classList.toggle('hidden', !ed.md);
    setMode(ed.md && text.trim().split('\n').length > 3 && innerWidth > 900 ? 'split' : 'edit');
    edStatus();
    reveal($('editor'), true);
    document.body.style.overflow = 'hidden';
    const isNew = !!ed.f && text === ed.saved && f.new;
    const at = isNew ? text.length : 0; // a new note: carry on writing after the title
    edText.setSelectionRange(at, at);
    edText.scrollTop = 0;
    if (!matchMedia('(pointer: coarse)').matches || !text) edText.focus();
    document.title = f.name + ' · ' + window.avTheme.name();
  }

  function setMode(m) {
    if (m === 'split' && innerWidth <= 700) m = 'edit';
    ed.mode = ed.md ? m : 'edit';
    $('ed-body').dataset.mode = ed.mode;
    $('ed-mode').querySelectorAll('button').forEach((b) => b.classList.toggle('on', b.dataset.m === ed.mode));
    $('ed-tools').classList.toggle('off', ed.mode === 'preview');
    if (ed.mode !== 'edit') renderPreview();
    else edText.focus();
  }
  $('ed-mode').querySelectorAll('button').forEach((b) => { b.onclick = () => setMode(b.dataset.m); });

  function renderPreview() {
    if (!ed.md || ed.mode === 'edit') return;
    const box = $('ed-preview');
    const top = box.scrollTop;
    box.replaceChildren(renderMD(edText.value, ed.f.path, toggleTask));
    if (!box.childNodes.length) box.append(el('p', { class: 'muted' }, 'Nothing to preview yet.'));
    box.scrollTop = top;
  }
  // ticking a box in the preview edits the source line
  function toggleTask(line, on) {
    const lines = edText.value.split('\n');
    lines[line] = lines[line].replace(/\[([ xX])\]/, on ? '[x]' : '[ ]');
    edText.value = lines.join('\n');
    edStatus();
    renderPreview();
  }

  function edStatus() {
    const d = dirty();
    $('ed-status').textContent = ed.saving ? 'Saving…' : d ? 'Unsaved changes' : ed.mtime ? 'Saved · ' + fmtDate(ed.mtime) : 'Saved';
    $('ed-status').classList.toggle('warn', d);
    $('ed-save').disabled = !d || ed.saving;
  }
  edText.addEventListener('input', () => {
    edStatus();
    clearTimeout(ed.timer);
    ed.timer = setTimeout(renderPreview, 200);
  });

  async function saveEditor(force) {
    if (!ed.f || ed.saving || (!dirty() && !force)) return true;
    ed.saving = true;
    edStatus();
    const text = edText.value;
    try {
      const url = '/api/files/content?overwrite=1&path=' + q(ed.f.path) + (ed.version && !force ? '&ifVersion=' + encodeURIComponent(ed.version) : '');
      const r = await fetch(url, { method: 'PUT', headers: { 'X-AV': '1', 'Content-Type': 'text/plain; charset=utf-8' }, body: text });
      const d = await r.json().catch(() => ({}));
      if (r.status === 401) { location.href = '/login'; return false; }
      if (r.status === 412) {
        ed.saving = false;
        const v = await modal({ title: 'Changed somewhere else', text: `${ed.f.name} was saved from another device or app (${fmtDate(d.mtime)}) after you opened it. Save yours over it? The other copy is kept under Versions if versioning is on.`, ok: 'Save mine', danger: true });
        if (!v) { edStatus(); return false; }
        return saveEditor(true);
      }
      if (!r.ok) throw new Error(d.error || r.statusText);
      ed.saved = text;
      ed.mtime = d.mtime || Math.floor(Date.now() / 1000);
      ed.version = d.version || '';
      ed.f.size = new Blob([text]).size;
      if (view === 'files' && parent(ed.f.path) === cwd) loadFiles();
      return true;
    } catch (e) { toast('Not saved: ' + e.message, true); return false; }
    finally { ed.saving = false; edStatus(); }
  }
  $('ed-save').onclick = () => saveEditor();

  async function closeEditor() {
    if (dirty()) {
      const v = await modal({ title: 'Unsaved changes', text: `Save the changes to ${ed.f.name}?`, fields: [{ id: 'what', label: 'Before closing', type: 'select', value: 'save', options: [['save', 'Save them'], ['drop', 'Throw them away']] }], ok: 'Close' });
      if (!v) return;
      if (v.what === 'save' && !(await saveEditor())) return;
    }
    reveal($('editor'), false);
    document.body.style.overflow = '';
    ed.f = null;
    route();
  }
  $('ed-close').onclick = closeEditor;
  addEventListener('beforeunload', (e) => { if (dirty()) { e.preventDefault(); e.returnValue = ''; } });

  function editorKey(e) {
    if (document.querySelector('dialog[open]')) return;
    const mod = e.ctrlKey || e.metaKey;
    if (mod && e.key.toLowerCase() === 's') { e.preventDefault(); saveEditor(); }
    else if (e.key === 'Escape') { e.preventDefault(); closeEditor(); }
    else if (ed.md && mod && !e.shiftKey && !e.altKey && ['b', 'i', 'k'].includes(e.key.toLowerCase())) {
      e.preventDefault();
      edAction({ b: 'bold', i: 'italic', k: 'link' }[e.key.toLowerCase()]);
    }
  }

  // insert keeps the browser's undo history where it can
  function insert(text, selFrom, selTo) {
    edText.focus();
    const start = edText.selectionStart;
    const cmd = text === '' ? ['delete', false] : ['insertText', false, text];
    if (text === '' && edText.selectionStart === edText.selectionEnd) return;
    if (!document.execCommand || !document.execCommand(...cmd)) {
      edText.setRangeText(text, edText.selectionStart, edText.selectionEnd, 'end');
      edText.dispatchEvent(new Event('input'));
    }
    if (selFrom !== undefined) edText.setSelectionRange(start + selFrom, start + (selTo ?? selFrom));
  }
  function wrap(mark, placeholder) {
    const { selectionStart: a, selectionEnd: b, value } = edText;
    const sel = value.slice(a, b) || placeholder;
    insert(mark + sel + mark, mark.length, mark.length + sel.length);
  }
  // prefix toggles a marker at the start of every selected line
  function prefix(make, re) {
    const v = edText.value;
    const a = v.lastIndexOf('\n', edText.selectionStart - 1) + 1;
    let b = v.indexOf('\n', edText.selectionEnd - (edText.selectionEnd > edText.selectionStart ? 1 : 0));
    if (b < 0) b = v.length;
    const lines = v.slice(a, b).split('\n');
    const all = lines.every((l) => re.test(l));
    const out = lines.map((l, i) => (all ? l.replace(re, '') : make(i) + l.replace(/^(#{1,6} |> |[-*+] \[[ xX]\] |[-*+] |\d+[.)] )/, ''))).join('\n');
    edText.setSelectionRange(a, b);
    insert(out, 0, out.length);
  }
  function edAction(a) {
    if (ed.mode === 'preview') setMode('edit');
    const { selectionStart: s0, selectionEnd: s1, value } = edText;
    const sel = value.slice(s0, s1);
    const lineStart = value.lastIndexOf('\n', s0 - 1) + 1;
    const atLineStart = s0 === lineStart;
    switch (a) {
      case 'bold': return wrap('**', 'bold text');
      case 'italic': return wrap('*', 'italic text');
      case 'strike': return wrap('~~', 'text');
      case 'heading': {
        // cycles: none -> # -> ## -> ### -> none
        const line = value.slice(lineStart, (value.indexOf('\n', lineStart) + 1 || value.length + 1) - 1);
        const m = /^(#{1,6}) /.exec(line);
        const next = !m ? '# ' : m[1].length >= 3 ? '' : m[1] + '# ';
        edText.setSelectionRange(lineStart, lineStart + (m ? m[0].length : 0));
        return insert(next);
      }
      case 'ul': return prefix(() => '- ', /^[-*+] (?!\[[ xX]\] )/);
      case 'ol': return prefix((i) => i + 1 + '. ', /^\d+[.)] /);
      case 'task': return prefix(() => '- [ ] ', /^[-*+] \[[ xX]\] /);
      case 'quote': return prefix(() => '> ', /^> ?/);
      case 'link': {
        if (/^https?:\/\/\S+$/.test(sel)) return insert('[link text](' + sel + ')', 1, 10);
        const t = sel || 'link text';
        return insert('[' + t + '](https://)', t.length + 3, t.length + 11);
      }
      case 'code':
        if (sel.includes('\n') || (!sel && atLineStart)) {
          const body = sel || 'code';
          return insert((atLineStart ? '' : '\n') + '```\n' + body + '\n```\n', (atLineStart ? 4 : 5), (atLineStart ? 4 : 5) + body.length);
        }
        return wrap('`', 'code');
      case 'table': {
        const t = (atLineStart ? '' : '\n') + '\n| Column | Column |\n| ------ | ------ |\n| Text   | Text   |\n';
        return insert(t, t.indexOf('Column'), t.indexOf('Column') + 6);
      }
      case 'hr': return insert((atLineStart ? '' : '\n') + '\n---\n\n');
    }
  }
  $('ed-tools').querySelectorAll('button').forEach((b) => {
    b.onmousedown = (e) => e.preventDefault(); // keep the selection in the text
    b.onclick = () => edAction(b.dataset.a);
  });

  edText.addEventListener('keydown', (e) => {
    if (e.key === 'Tab' && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault();
      if (e.shiftKey) return;
      insert(['go', 'makefile'].includes(ext(ed.f.name)) || /^makefile$/i.test(ed.f.name) ? '\t' : '  ');
    } else if (e.key === 'Enter' && ed.md && !e.shiftKey && !e.isComposing && edText.selectionStart === edText.selectionEnd) {
      // keep a list going; Enter on an empty item ends it
      const v = edText.value;
      const pos = edText.selectionStart;
      const ls = v.lastIndexOf('\n', pos - 1) + 1;
      const line = v.slice(ls, pos);
      const m = /^(\s*)([-*+] \[[ xX]\] |[-*+] |(\d+)([.)]) |> )(.*)$/.exec(line);
      if (!m) return;
      e.preventDefault();
      if (!m[5].trim()) { edText.setSelectionRange(ls, pos); insert(''); return; }
      let marker = m[2];
      if (m[3]) marker = +m[3] + 1 + m[4] + ' ';
      else if (/\[[xX]\]/.test(marker)) marker = marker.replace(/\[[xX]\]/, '[ ]');
      insert('\n' + m[1] + marker);
    }
  });

  // ---------- home ----------
  let homeSeq = 0;
  async function loadHome() {
    document.title = 'Home · ' + window.avTheme.name();
    const hour = new Date().getHours();
    $('home-hello').textContent = (hour < 5 ? 'Good night' : hour < 12 ? 'Good morning' : hour < 18 ? 'Good afternoon' : 'Good evening') + (me ? ', ' + me.username : '');
    $('home-date').textContent = new Intl.DateTimeFormat(undefined, { weekday: 'long', day: 'numeric', month: 'long' }).format(new Date());
    const alerts = homeAlerts();
    const seq = ++homeSeq;
    let d;
    try { d = await api('GET', '/api/home'); } catch (e) { return toast(e.message, true); }
    if (seq !== homeSeq || view !== 'home') return;
    const fileList = (list) => list.filter((f) => !f.isDir);
    const openIn = (list, f) => {
      if (f.isDir) { location.hash = filesHash(f.path); return; }
      const files = fileList(list);
      openViewer(files, files.indexOf(f));
    };
    const homeMenu = (f, list) => [
      { icon: f.isDir ? 'folder-input' : 'external-link', label: 'Open', run: () => openIn(list, f) },
      !f.isDir && { icon: 'folder-input', label: 'Show in folder', run: () => { location.hash = filesHash(parent(f.path)); } },
      editable(f) && { icon: 'square-pen', label: 'Edit', run: () => openEditor(f) },
      { icon: 'download', label: f.isDir ? 'Download as .zip' : 'Download', run: () => download(f, f.path) },
      { icon: f.starred ? 'star-off' : 'star', label: f.starred ? 'Unstar' : 'Star', run: () => setStar(f, !f.starred) },
    ];
    const withMenu = (node, f, list) => {
      node.oncontextmenu = (e) => { e.preventDefault(); openMenu(e.clientX, e.clientY, homeMenu(f, list)); };
      const more = node.querySelector('.more');
      if (more) more.onclick = (e) => { e.stopPropagation(); const r = more.getBoundingClientRect(); openMenu(r.right - 200, r.bottom + 4, homeMenu(f, list)); };
      node.onclick = () => openIn(list, f);
    };

    // starred: folder cards
    $('home-starred').replaceChildren(...d.starred.map((f) => {
      const where = parent(f.path) === '/' ? 'My files' : base(parent(f.path));
      const t = folderCard(f, f.items == null ? where : itemCount(f.items));
      withMenu(t, f, d.starred);
      return t;
    }));
    $('home-starred').classList.toggle('hidden', !d.starred.length);
    $('home-starred-empty').classList.toggle('hidden', d.starred.length > 0);

    // newest photos and videos
    $('home-media-sec').classList.toggle('hidden', !d.media.length);
    $('home-media').replaceChildren(...d.media.map((f) => {
      const box = el('button', { class: 'ph', title: f.name }, iconFor(f.name));
      addPreview(box, f, f.path);
      box.onclick = () => openViewer(d.media, d.media.indexOf(f));
      return box;
    }));

    // recent files
    const drawRecent = (all) => $('home-recent').replaceChildren(...(all ? d.recent : d.recent.slice(0, 5)).map((f) => {
      const mini = el('div', { class: 'mini' }, iconFor(f.name));
      addPreview(mini, f, f.path);
      const folder = parent(f.path);
      const r = el('div', { class: 'row' },
        mini,
        el('div', { class: 'name', title: f.path }, el('div', {}, f.name, f.starred ? el('span', { class: 'star-inline' }, icon('star')) : null),
          el('div', { class: 'where muted small' }, folder === '/' ? 'My files' : folder.slice(1))),
        el('div', { class: 'c' }, fmtSize(f.size)),
        el('div', { class: 'c date' }, fmtDate(f.added || f.mtime)),
        el('div', { class: 'acts' }, el('button', { class: 'icon-btn more', title: 'More' }, icon('ellipsis-vertical'))));
      withMenu(r, f, d.recent);
      return r;
    }));
    drawRecent(false);
    $('home-recent-all').classList.toggle('hidden', d.recent.length <= 5);
    $('home-recent-all').onclick = () => { drawRecent(true); $('home-recent-all').classList.add('hidden'); };
    $('home-recent-empty').classList.toggle('hidden', d.recent.length > 0);
    await Promise.all([alerts, homeSide(seq)]);
  }
  // the cards beside it: space used, and for admins how the Pi is doing
  async function homeSide(seq) {
    const line = (ic, label, value) => el('div', { class: 'hs' }, ic ? icon(ic) : null, el('span', { class: 'grow' }, label), el('span', { class: 'muted' }, value));
    try {
      const d = await api('GET', '/api/storage');
      if (seq !== homeSeq) return;
      const total = d.quotaBytes || d.diskTotal;
      $('usage').textContent = fmtSize(d.usedBytes);
      $('usage-of').textContent = total ? `used of ${fmtSize(total)}` : 'used';
      usageBar(total ? d.usedBytes / total * 100 : null);
      const of = (n) => (d.breakdown.categories.find((c) => c.name === n) || { bytes: 0 }).bytes;
      const media = of('photos') + of('videos');
      $('usage-parts').replaceChildren(line('', 'Photos', fmtSize(of('photos'))), line('', 'Videos', fmtSize(of('videos'))),
        line('', 'Everything else', fmtSize(Math.max(0, d.usedBytes - media))));
    } catch { /* the page works without it */ }
    if (!me || !me.isAdmin || seq !== homeSeq) return;
    try {
      const h = await api('GET', '/api/admin/health');
      if (seq !== homeSeq) return;
      const bad = h.warnings.length, lb = h.lastBackup, t = h.report.cpu.tempC;
      const pi = /raspberry/i.test(h.report.model || '') ? 'Your Pi' : 'Your server';
      $('home-pi-title').textContent = bad ? `${pi} needs a look` : `${pi} is healthy`;
      $('home-pi').classList.toggle('warn', bad > 0);
      $('home-pi-rows').replaceChildren(
        ...h.warnings.slice(0, 2).map((w) => el('div', { class: 'hs warn' }, icon('triangle-alert'), el('span', { class: 'grow' }, w.text))),
        line('shield-check', 'Last backup', !lb ? 'None yet' : lb.status === 'failed' ? 'Failed' : fmtDate(lb.startedAt)),
        t ? line('thermometer', 'Temperature', Math.round(t) + ' °C') : line('clock', 'Running for', fmtDur(h.report.uptimeSystem || h.report.uptimeProcess)));
      $('home-pi').classList.remove('hidden');
    } catch { /* ignore */ }
  }

  // ---------- update notice (admins) ----------
  let updateInfo = null;
  const UPDATE_CMD = 'docker compose pull && docker compose up -d';
  async function loadUpdate(check) {
    if (!me || !me.isAdmin) return null;
    try { updateInfo = await api(check ? 'POST' : 'GET', '/api/admin/update'); } catch { return null; }
    $('admin-badge').classList.toggle('hidden', !(updateInfo.behind > 0));
    return updateInfo;
  }
  function updateBox(u, compact) {
    const n = u.behind;
    const box = el('div', { class: 'upd' },
      el('div', { class: 'upd-head' }, icon('sparkles'),
        el('div', { class: 'grow' }, el('b', {}, 'A new version of AeroVault is out'),
          el('div', { class: 'muted small' }, `${n} change${n > 1 ? 's' : ''} since yours (${u.current} → ${u.latest})`)),
        compact ? el('a', { class: 'btn small', href: '#/server' }, 'Details') : null));
    if (!compact) {
      const list = el('ul', { class: 'upd-list' }, ...u.commits.map((c) => el('li', {}, el('span', {}, c.message), el('span', { class: 'muted small' }, fmtDate(c.date)))));
      if (n > u.commits.length) list.append(el('li', { class: 'muted small' }, `…and ${n - u.commits.length} more`));
      box.append(list,
        el('p', { class: 'small' }, 'To update, run this on the Pi in the AeroVault folder. Your files and settings stay as they are:'),
        el('div', { class: 'copyrow' }, el('code', {}, UPDATE_CMD), el('button', { class: 'btn small', onclick: () => copy(UPDATE_CMD) }, icon('copy'), 'Copy')),
        el('p', { class: 'muted small' }, 'The image is built a few minutes after each change; if the pull finds nothing new yet, try again shortly.'),
        u.url ? el('a', { class: 'link small', href: u.url, target: '_blank', rel: 'noopener' }, 'All changes on GitHub') : null);
    }
    return box;
  }
  async function homeAlerts() {
    const box = $('home-alerts');
    const u = await loadUpdate(false);
    box.replaceChildren();
    if (u && u.behind > 0 && view === 'home') box.append(updateBox(u, true));
  }
  const ver = (u) => (meInfo && meInfo.release && meInfo.release !== 'dev' ? `${meInfo.release} (${u.current})` : u.current || 'unknown');
  function renderUpdateCard(u) {
    const body = $('upd-body');
    if (!u) return body.replaceChildren(el('p', { class: 'muted small' }, 'Could not load the update status.'));
    const when = u.checkedAt ? 'Last checked ' + fmtDate(u.checkedAt) + '.' : 'Not checked yet.';
    if (!u.enabled) {
      body.replaceChildren(el('p', { class: 'muted small' }, `Version ${ver(u)}. ` +
        (u.error || 'Update checks are off (AV_UPDATE_CHECK=false).')));
    } else if (u.behind > 0) {
      body.replaceChildren(updateBox(u, false), el('p', { class: 'muted small' }, when));
    } else {
      body.replaceChildren(el('div', { class: 'upd-ok' }, icon('circle-check'),
        el('div', {}, el('b', {}, u.checkedAt && !u.error ? 'You are up to date' : 'Version ' + ver(u)),
          el('div', { class: 'muted small' }, `Version ${ver(u)}. ${when}` + (u.error ? ' ' + u.error : '') + ' AeroVault asks GitHub twice a day.'))));
    }
    $('upd-check').disabled = !u.enabled;
  }
  $('upd-check').onclick = async () => {
    const b = $('upd-check');
    b.disabled = true;
    b.querySelector('span').textContent = 'Checking…';
    renderUpdateCard(await loadUpdate(true));
    b.querySelector('span').textContent = 'Check now';
  };

  // ---------- security: 2-step login & app passwords ----------
  let security = null;
  async function loadSecurity() {
    loadPasskeys();
    try { security = await api('GET', '/api/me/security'); } catch (e) { return toast(e.message, true); }
    renderSecurity();
  }
  async function loadPasskeys() {
    let d;
    try { d = await api('GET', '/api/me/passkeys'); } catch { return; }
    const why = !window.avPasskey.supported() ? 'This browser cannot use passkeys here. They need the HTTPS address with a name, like https://raspberrypi.local:8443 or your own domain.' : d.unavailable;
    $('pk-text').textContent = 'Sign in with your fingerprint, face or phone instead of typing your password. Nothing to steal or phish.' + (why ? ' ' + why.charAt(0).toUpperCase() + why.slice(1) + '.' : '');
    $('pk-add').classList.toggle('hidden', !!why);
    $('pk-list').replaceChildren(...d.passkeys.map((p) => el('div', { class: 'app-pw' }, icon('fingerprint'),
      el('div', { class: 'grow' }, el('div', {}, p.name), el('div', { class: 'muted small' }, 'Added ' + fmtDate(p.createdAt) + ' · ' + (p.lastUsed ? 'last used ' + fmtDate(p.lastUsed) : 'never used'))),
      el('button', { type: 'button', class: 'icon-btn danger', title: 'Remove', onclick: async () => {
        if (!confirm(`Remove the passkey “${p.name}”? You can still sign in with your password.`)) return;
        try { await api('DELETE', '/api/me/passkeys/' + p.id); loadPasskeys(); } catch (e) { toast(e.message, true); }
      } }, icon('trash-2')))));
  }
  $('pk-add').onclick = async () => {
    try {
      const b = await api('POST', '/api/me/passkeys/begin', { name: '' });
      const answer = await window.avPasskey.create(b.options);
      await api('POST', '/api/me/passkeys/finish?ticket=' + q(b.ticket), answer);
      toast('Passkey added. Next time, choose “Sign in with a passkey”.');
      loadPasskeys();
    } catch (e) {
      toast(e.name === 'NotAllowedError' ? 'Cancelled' : e.name === 'InvalidStateError' ? 'This device already has a passkey here' : e.message, true);
    }
  };
  function renderSecurity() {
    const s = security;
    if (!s) return;
    $('sec-2fa-text').textContent = s.twoFactor
      ? `On. Signing in asks for a code from your authenticator app. ${s.recoveryLeft} recovery code${s.recoveryLeft === 1 ? '' : 's'} left.`
      : 'Off. Turn it on so a stolen password is not enough: signing in will also ask for a 6-digit code from an app on your phone.';
    $('sec-2fa').replaceChildren(icon(s.twoFactor ? 'x' : 'shield-check'), s.twoFactor ? 'Turn off' : 'Turn on');
    $('sec-2fa').className = 'btn small ' + (s.twoFactor ? 'danger' : 'primary');
    $('sec-recovery').classList.toggle('hidden', !s.twoFactor);
    $('sec-apps-text').textContent = 'For WebDAV and SFTP: Windows, Finder, phone apps, rclone. Give each app its own password, so you can take one back without changing yours.' +
      (s.twoFactor ? ' With 2-step login on, WebDAV and SFTP only take app passwords.' : '');
    $('sec-apps').replaceChildren(...s.appPasswords.map((a) => el('div', { class: 'app-pw' }, icon('key-round'),
      el('div', { class: 'grow' }, el('div', {}, a.name), el('div', { class: 'muted small' }, 'Created ' + fmtDate(a.createdAt) + ' · ' + (a.lastUsed ? 'last used ' + fmtDate(a.lastUsed) : 'never used'))),
      el('button', { type: 'button', class: 'icon-btn danger', title: 'Delete', onclick: () => deleteAppPassword(a) }, icon('trash-2')))));
    const where = (x) => [x.ip, x.lastSeen ? 'active ' + fmtDate(x.lastSeen) : '', 'signed in ' + fmtDate(x.createdAt)].filter(Boolean).join(' · ');
    $('sec-sessions').replaceChildren(...(s.sessions || []).map((x) => el('div', { class: 'app-pw' },
      icon(x.phone ? 'smartphone' : 'monitor'),
      el('div', { class: 'grow' },
        el('div', { title: x.device }, x.device, x.current ? el('span', { class: 'here' }, ' · this device') : null),
        el('div', { class: 'muted small' }, where(x))),
      x.current ? null : el('button', { type: 'button', class: 'icon-btn danger', title: 'Sign out', onclick: () => endSession(x) }, icon('log-out')))));
    $('sec-end-others').classList.toggle('hidden', !(s.sessions || []).some((x) => !x.current));
  }
  async function endSession(x) {
    const v = await modal({ title: 'Sign out this device?', text: `${x.device} (${x.ip || 'unknown address'}) is signed out at once.` + (x.app ? ' The app stops backing up photos until you sign in on it again.' : ''), ok: 'Sign out', danger: true });
    if (v) {
      try { await api('DELETE', '/api/me/sessions/' + x.id); toast('Signed out'); } catch (e) { toast(e.message, true); }
    }
    openSettings();
  }
  $('sec-end-others').onclick = async () => {
    const v = await modal({ title: 'Sign out all other devices?', text: 'Every other browser and phone app is signed out; this one stays signed in. WebDAV apps keep working: delete their app password to stop one. If you think someone knows your password, change it too.', ok: 'Sign out others', danger: true });
    if (v) {
      try { const r = await api('POST', '/api/me/sessions/end-others'); toast(`Signed out ${r.ended} device${r.ended === 1 ? '' : 's'}`); } catch (e) { toast(e.message, true); }
    }
    openSettings();
  };
  const METHOD = { web: '', '2fa': ' (2-step code)', webdav: ' (WebDAV)', sftp: ' (SFTP)', passkey: ' (passkey)' };
  async function showHistory() {
    let s;
    try { s = await api('GET', '/api/me/security'); } catch (e) { return toast(e.message, true); }
    const bad = s.history.filter((e) => !e.ok).length;
    $('hist-text').textContent = s.history.length
      ? `The last ${s.history.length} sign-ins${bad ? `, ${bad} of them failed` : ''}. A failed one you don't recognise means someone tried your account: use 2-step login, and change your password if it may be known.`
      : 'No sign-ins recorded yet.';
    $('hist-list').replaceChildren(...s.history.map((e) => el('div', { class: 'app-pw ' + (e.ok ? 'good' : 'bad') },
      icon(e.ok ? 'circle-check' : 'shield-alert'),
      el('div', { class: 'grow' },
        el('div', {}, (e.ok ? 'Signed in' : e.detail ? e.detail[0].toUpperCase() + e.detail.slice(1) : 'Failed') + (METHOD[e.method] || '')),
        el('div', { class: 'muted small' }, [e.device, e.ip, dateTimeFmt.format(new Date(e.at * 1000))].filter(Boolean).join(' · '))))));
    $('history').showModal();
  }
  $('sec-history').onclick = showHistory;

  function showSecret(title, text, value, filename) {
    $('sc-title').textContent = title;
    $('sc-text').textContent = text;
    $('sc-value').textContent = value;
    $('sc-copy').onclick = () => copy(value);
    $('sc-save').classList.toggle('hidden', !filename);
    $('sc-save').onclick = () => {
      const a = el('a', { href: URL.createObjectURL(new Blob([title + '\n\n' + value + '\n'], { type: 'text/plain' })), download: filename });
      document.body.append(a); a.click(); a.remove();
      setTimeout(() => URL.revokeObjectURL(a.href), 1000);
    };
    $('secret').showModal();
    return new Promise((resolve) => $('secret').addEventListener('close', resolve, { once: true }));
  }
  const showRecovery = (codes) => showSecret('Your recovery codes',
    'If you lose your phone, each of these lets you sign in once instead of a code. Save them somewhere safe, like a password manager or on paper. They are not shown again.',
    codes.join('\n'), 'aerovault-recovery-codes.txt');

  let tfSecret = '';
  $('sec-2fa').onclick = async () => {
    if (security && security.twoFactor) {
      const v = await modal({ title: 'Turn off 2-step login?', text: 'Signing in will only need your password again, and WebDAV apps can use your password again.', fields: [{ id: 'pw', label: 'Your password', type: 'password' }], ok: 'Turn off', danger: true });
      if (!v) return openSettings();
      try { await api('POST', '/api/me/2fa/disable', { password: v.pw }); toast('2-step login is off'); }
      catch (e) { toast(e.message, true); }
      return openSettings();
    }
    let d;
    try { d = await api('POST', '/api/me/2fa/setup'); } catch (e) { return toast(e.message, true); }
    tfSecret = d.secret;
    $('tf-qr').src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(d.qr);
    $('tf-secret').textContent = d.secret.replace(/(.{4})/g, '$1 ').trim();
    $('tf-link').href = d.uri;
    $('tf-copy').onclick = () => copy(d.secret);
    $('tf-code').value = '';
    $('tf-pass').value = '';
    $('tf-error').textContent = '';
    $('twofa').returnValue = '';
    $('twofa').showModal();
    $('tf-code').focus();
  };
  $('twofa-form').addEventListener('submit', async (e) => {
    if (e.submitter && e.submitter.value === 'cancel') return;
    e.preventDefault();
    $('tf-ok').disabled = true;
    $('tf-error').textContent = '';
    try {
      const d = await api('POST', '/api/me/2fa/enable', { secret: tfSecret, code: $('tf-code').value, password: $('tf-pass').value });
      $('twofa').close('ok');
      toast('2-step login is on');
      await showRecovery(d.recoveryCodes);
      openSettings();
    } catch (err) { $('tf-error').textContent = err.message; }
    finally { $('tf-ok').disabled = false; }
  });
  $('sec-recovery').onclick = async () => {
    const v = await modal({ title: 'New recovery codes', text: 'Your old recovery codes stop working.', fields: [{ id: 'pw', label: 'Your password', type: 'password' }], ok: 'Make new codes' });
    if (!v) return openSettings();
    try { const d = await api('POST', '/api/me/2fa/recovery', { password: v.pw }); await showRecovery(d.recoveryCodes); }
    catch (e) { toast(e.message, true); }
    openSettings();
  };
  $('sec-app-new').onclick = async () => {
    const v = await modal({ title: 'New app password', text: 'Name it after the app or device that will use it.', fields: [{ id: 'name', label: 'Name', value: '' }], ok: 'Create' });
    if (!v || !v.name.trim()) return openSettings();
    try {
      const d = await api('POST', '/api/me/app-passwords', { name: v.name.trim() });
      await showSecret('App password for ' + d.item.name, `Use it with your username ${me.username} in that app, instead of your password. It is shown only this once.`, d.password);
    } catch (e) { toast(e.message, true); }
    openSettings();
  };
  async function deleteAppPassword(a) {
    const v = await modal({ title: 'Delete app password?', text: `${a.name} will be signed out of WebDAV and SFTP.`, ok: 'Delete', danger: true });
    if (v) {
      try { await api('DELETE', '/api/me/app-passwords/' + a.id); toast('Deleted'); } catch (e) { toast(e.message, true); }
    }
    openSettings();
  }

  // ---------- activity ----------
  // Uploads of many files show as one line ("Uploaded 300 files to
  // /Trips"): entries of the same kind, folder and device close in time.
  const ACT = {
    upload: ['upload', 'Uploaded'], save: ['square-pen', 'Edited'], mkdir: ['folder-plus', 'Created folder'],
    move: ['folder-input', 'Moved'], rename: ['pencil', 'Renamed'], copy: ['copy', 'Copied'],
    trash: ['trash-2', 'Deleted'], delete: ['trash', 'Deleted for good'], restore: ['undo-2', 'Restored'],
    purge: ['trash', 'Removed from trash'], 'empty-trash': ['trash', 'Emptied the trash'], 'version-restore': ['history', 'Restored an older version of'],
    share: ['share-2', 'Shared'], unshare: ['ban', 'Stopped sharing'], 'share-open': ['eye', 'Share link opened:'],
    'share-download': ['download', 'Downloaded through a share link:'], 'share-upload': ['upload', 'Received through a file request:'],
    unzip: ['archive', 'Extracted'], guard: ['shield-alert', 'Protection paused a device:'], 'guard-release': ['shield-check', 'Allowed again:'], 'passkey-add': ['fingerprint', 'Added a passkey'],
  };
  let actItems = [], actTimer;
  async function loadActivity(reset) {
    document.title = 'Activity · ' + window.avTheme.name();
    $('act-all-row').classList.toggle('hidden', !(me && me.isAdmin));
    const mine = latest('activity');
    const before = reset ? [] : actItems;
    const params = new URLSearchParams({ q: $('act-q').value, action: $('act-action').value, limit: '300' });
    if ($('act-all').checked) params.set('all', '1');
    if (before.length) params.set('before', before[before.length - 1].id);
    let d;
    try { d = await api('GET', '/api/activity?' + params); } catch (e) { return toast(e.message, true); }
    if (!mine()) return;
    actItems = before.concat(d.items);
    $('act-more').classList.toggle('hidden', d.items.length < 300);
    drawActivity();
  }
  function actGroups(items) {
    const out = [];
    for (const e of items) {
      const g = out[out.length - 1];
      const dir = parent(e.path);
      if (g && g.action === e.action && g.dir === dir && g.device === e.device && g.user === e.user && g.last - e.at < 600 && e.path && !e.to) {
        g.items.push(e); g.last = e.at; g.size += e.size || 0;
      } else out.push({ action: e.action, dir, device: e.device, user: e.user, ip: e.ip, at: e.at, last: e.at, size: e.size || 0, items: [e] });
    }
    return out;
  }
  const dayFmt = new Intl.DateTimeFormat(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });
  const timeFmt = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' });
  function drawActivity() {
    const list = $('act-list');
    $('act-empty').classList.toggle('hidden', actItems.length > 0);
    const rows = [];
    let day = '';
    const link = (p, dir) => el('a', { class: 'act-link', href: filesHash(dir ? p : parent(p)), title: 'Show in folder' }, p);
    for (const g of actGroups(actItems)) {
      const d = dayFmt.format(new Date(g.at * 1000));
      if (d !== day) { day = d; rows.push(el('div', { class: 'act-day' }, d)); }
      const [ic, verb] = ACT[g.action] || ['info', g.action];
      const e = g.items[0];
      let what;
      if (g.items.length > 1) what = el('span', {}, `${verb} ${g.items.length} ${g.action === 'mkdir' ? 'folders' : 'files'} in `, link(g.dir, true));
      else if (e.to && e.to[0] === '@') what = el('span', {}, `${verb} `, link(e.path, g.action === 'mkdir'), g.action === 'share' ? ` with ${e.to.slice(1)}` : ` (by ${e.to.slice(1)})`);
      else if (e.to === 'request') what = el('span', {}, 'Made a file request for ', link(e.path, true));
      else if (e.to) what = el('span', {}, `${verb} `, link(e.path), ' → ', link(e.to));
      else if (e.path) what = el('span', {}, `${verb} `, link(e.path, g.action === 'mkdir'));
      else what = el('span', {}, verb + (e.size && /purge|empty/.test(g.action) ? ` (${e.size} item${e.size > 1 ? 's' : ''})` : ''));
      const meta = [timeFmt.format(new Date(g.at * 1000)), g.device, g.ip, g.user && $('act-all').checked ? g.user : '', g.size && /upload/.test(g.action) ? fmtSize(g.size) : ''].filter(Boolean).join(' · ');
      rows.push(el('div', { class: 'act-row' + (/guard/.test(g.action) ? ' warn' : '') }, icon(ic), el('div', { class: 'grow' }, what, el('div', { class: 'muted small' }, meta))));
    }
    list.replaceChildren(...rows);
  }
  $('act-q').oninput = () => { clearTimeout(actTimer); actTimer = setTimeout(() => loadActivity(true), 300); };
  $('act-action').onchange = () => loadActivity(true);
  $('act-all').onchange = () => loadActivity(true);
  $('act-more').onclick = () => loadActivity(false);

  // ---------- sharing ----------
  const shareURL = (t) => location.origin + '/s/' + t;
  const KINDS = { link: 'Link', request: 'File request', user: 'Shared with' };
  function shareSummary(sh) {
    const bits = [];
    if (sh.kind === 'user') bits.push((sh.canWrite ? 'can change' : 'view only'));
    if (sh.hasPassword) bits.push('password');
    if (sh.expiresAt) bits.push((sh.expired ? 'expired ' : 'until ') + new Date(sh.expiresAt * 1000).toLocaleDateString());
    if (sh.maxDownloads) bits.push(`${sh.downloads}/${sh.maxDownloads} downloads`);
    else if (sh.kind === 'link') bits.push(`${sh.views} view${sh.views === 1 ? '' : 's'}, ${sh.downloads} download${sh.downloads === 1 ? '' : 's'}`);
    if (sh.kind === 'request') bits.push(`${sh.uploads} upload${sh.uploads === 1 ? '' : 's'}`);
    if (sh.missing) bits.push('the item is gone');
    return bits.join(' · ');
  }
  function shareRow(sh, onChange, showPath) {
    const title = sh.kind === 'user' ? `Shared with ${sh.toName}` : KINDS[sh.kind];
    const kids = [
      el('div', { class: 'mini' }, icon(sh.kind === 'request' ? 'inbox' : sh.kind === 'user' ? 'users' : 'link')),
      el('div', { class: 'grow' },
        el('div', { class: 'name' }, showPath ? sh.path : title),
        el('div', { class: 'path' }, (showPath ? title + ' · ' : '') + shareSummary(sh))),
    ];
    const acts = el('div', { class: 'acts on' });
    if (sh.kind !== 'user') acts.append(el('button', { class: 'icon-btn', title: 'Copy link', onclick: () => copy(shareURL(sh.token)) }, icon('copy')));
    if (showPath) acts.append(el('button', { class: 'icon-btn', title: 'Show in folder', onclick: () => { location.hash = filesHash(sh.isDir ? sh.path : parent(sh.path)); } }, icon('folder-input')));
    acts.append(el('button', { class: 'icon-btn', title: 'Stop sharing', onclick: async () => {
      try { await api('DELETE', '/api/shares/' + sh.id); toast('Stopped sharing'); onChange(); } catch (e) { toast(e.message, true); }
    } }, icon('ban')));
    return el('div', { class: 'row share-row' + (sh.expired || sh.missing ? ' dim' : '') }, ...kids, acts);
  }
  let shareFor = null;
  async function openShare(p, isDir, kind) {
    shareFor = { path: p, isDir };
    const d = $('share-dlg');
    $('shd-title').textContent = 'Share “' + base(p) + '”';
    $('shd-err').textContent = '';
    for (const id of ['shd-pass', 'shd-exp', 'shd-note']) $(id).value = '';
    $('shd-max').value = '0';
    $('shd-write').checked = false;
    $('shd-kind').querySelector('[value=request]').disabled = !isDir;
    $('shd-kind').value = kind || 'link';
    shareKind();
    if (!d.open) d.showModal();
    drawShareExisting();
    try {
      const n = await api('GET', '/api/users/names');
      $('shd-user').replaceChildren(...n.names.map((u) => el('option', { value: u }, u)));
      $('shd-kind').querySelector('[value=user]').disabled = !n.names.length;
    } catch { /* ignore */ }
  }
  async function drawShareExisting() {
    const mine1 = latest('share-dlg');
    let d;
    try { d = await api('GET', '/api/shares'); } catch { return; }
    if (!mine1()) return;
    const mine = d.owned.filter((sh) => sh.path === shareFor.path);
    $('shd-existing').replaceChildren(...mine.map((sh) => shareRow(sh, drawShareExisting, false)));
    $('shd-new-h').classList.toggle('hidden', !mine.length);
  }
  function shareKind() {
    const k = $('shd-kind').value;
    $('shd-user-f').classList.toggle('hidden', k !== 'user');
    $('shd-link-f').classList.toggle('hidden', k === 'user');
    $('shd-max-f').classList.toggle('hidden', k !== 'link');
    $('shd-write').closest('label').classList.toggle('hidden', !shareFor || !shareFor.isDir);
  }
  $('shd-kind').onchange = shareKind;
  $('sh-new').onclick = async () => {
    const p = await chooseFolder('Share which folder?', '/', 'Share');
    if (p === '/') return toast('Choose a folder inside My files. To share one file, use its ⋮ menu.', true);
    if (p) openShare(p, true);
  };
  $('shd-create').onclick = async () => {
    const k = $('shd-kind').value;
    const exp = $('shd-exp').value ? Math.floor(new Date($('shd-exp').value + 'T23:59:59').getTime() / 1000) : 0;
    const body = { path: shareFor.path, kind: k, password: $('shd-pass').value, expiresAt: exp, maxDownloads: +$('shd-max').value || 0,
      note: $('shd-note').value, toUser: $('shd-user').value, canWrite: $('shd-write').checked };
    $('shd-create').disabled = true;
    try {
      const sh = await api('POST', '/api/shares', body);
      if (k === 'user') toast(`Shared with ${body.toUser}. It shows up under Shared for them.`);
      else { await copy(shareURL(sh.token)); toast('Link copied'); }
      $('shd-pass').value = ''; $('shd-note').value = '';
      drawShareExisting();
      if (view === 'shared') loadShared();
    } catch (e) { $('shd-err').textContent = e.message; }
    finally { $('shd-create').disabled = false; }
  };
  async function loadShared() {
    document.title = 'Shared · ' + window.avTheme.name();
    const mine = latest('shared');
    let d;
    try { d = await api('GET', '/api/shares'); } catch (e) { return toast(e.message, true); }
    if (!mine()) return;
    $('sh-in').replaceChildren(...d.withMe.map((sh) => el('div', { class: 'row share-row', onclick: (e) => { if (!e.target.closest('button')) location.href = '/s/' + sh.token; } },
      el('div', { class: 'mini' }, icon(sh.isDir ? 'folder-input' : 'file-text')),
      el('div', { class: 'grow' }, el('div', { class: 'name' }, base(sh.path) || 'Files'),
        el('div', { class: 'path' }, `From ${sh.owner} · ${sh.canWrite ? 'you can change it' : 'view only'}`)),
      el('div', { class: 'acts on' }, el('button', { class: 'icon-btn', title: 'Leave', onclick: async () => {
        try { await api('DELETE', '/api/shares/' + sh.id); loadShared(); } catch (e) { toast(e.message, true); }
      } }, icon('x'))))));
    $('sh-in-empty').classList.toggle('hidden', d.withMe.length > 0);
    $('sh-out').replaceChildren(...d.owned.map((sh) => shareRow(sh, loadShared, true)));
    $('sh-out-empty').classList.toggle('hidden', d.owned.length > 0);
  }

  // ---------- alerts & protection (settings) ----------
  async function loadAlerts() {
    try {
      const a = await api('GET', '/api/me/alerts');
      $('al-url').value = a.url || '';
      $('al-events').querySelectorAll('input').forEach((i) => { i.checked = a.events.includes(i.value); });
    } catch { /* ignore */ }
    try { drawGuard(await api('GET', '/api/me/guard')); } catch { /* ignore */ }
  }
  const alertBody = () => ({ url: $('al-url').value.trim(), events: [...$('al-events').querySelectorAll('input:checked')].map((i) => i.value) });
  $('al-save').onclick = async () => {
    try { await api('PUT', '/api/me/alerts', alertBody()); toast($('al-url').value.trim() ? 'Alerts saved' : 'Alerts turned off'); } catch (e) { toast(e.message, true); }
  };
  $('al-test').onclick = async () => {
    try { await api('POST', '/api/me/alerts/test', { url: $('al-url').value.trim() }); toast('Test sent. Check your phone.'); } catch (e) { toast(e.message, true); }
  };
  function drawGuard(g) {
    $('gd-on').checked = g.enabled;
    $('gd-text').textContent = `If one WebDAV or SFTP device or app deletes or overwrites ${g.threshold} files within ${g.minutes} minutes, AeroVault stops it from changing anything else, keeps the old copies in the trash and versions, and alerts you. The website and the phone app are never stopped.`;
    $('gd-blocks').replaceChildren(...(g.blocks.length ? [
      el('div', { class: 'gd-warn' }, icon('shield-alert'), el('div', { class: 'grow' },
        el('b', {}, 'Stopped: '), g.blocks.map((b) => `${b.client} (${b.ip}) at ${new Date(b.at).toLocaleString()}`).join(', '),
        el('div', { class: 'muted small' }, 'Check your files and the Activity page first. If it was you (a big sync or clean-up), allow it again.')),
        el('button', { type: 'button', class: 'btn small', onclick: async () => {
          try { drawGuard(await api('POST', '/api/me/guard/release')); toast('Allowed again'); } catch (e) { toast(e.message, true); }
        } }, 'Allow again')),
    ] : []));
  }
  $('gd-on').onchange = async () => {
    try { drawGuard(await api('PUT', '/api/me/guard', { enabled: $('gd-on').checked })); } catch (e) { toast(e.message, true); }
  };

  // ---------- boot ----------
  // ---------- folder picker (for rules and anything else that asks for a folder) ----------
  function chooseFolder(title, start, okLabel) {
    pickerMoving = [];
    $('picker-title').textContent = title;
    const ok = $('picker-ok'), was = ok.textContent;
    ok.textContent = okLabel || 'Choose';
    $('picker').returnValue = '';
    $('picker').showModal();
    pickerGo(start || '/');
    return new Promise((resolve) => {
      $('picker').addEventListener('close', () => {
        ok.textContent = was;
        resolve($('picker').returnValue === 'ok' ? pickerPath : null);
      }, { once: true });
    });
  }

  // ---------- tags ----------
  const TAG_COLORS = ['#e5484d', '#f76b15', '#f5b400', '#30a46c', '#12a594', '#4f8cff', '#8e4ec6', '#d6409f', '#a07553', '#8b93a3'];
  let tags = [];
  const tagById = (id) => tags.find((t) => t.id === id);
  function tagChip(t) {
    const c = el('span', { class: 'tag-chip', title: t.name }, t.name);
    if (t.color) c.style.setProperty('--tc', t.color);
    return c;
  }
  function tagChips(ids) {
    const list = (ids || []).map(tagById).filter(Boolean);
    return list.length ? el('span', { class: 'tag-chips' }, ...list.map(tagChip)) : null;
  }
  async function loadTags() {
    try { tags = (await api('GET', '/api/tags')).tags; } catch { return; }
    const nav = $('nav-tags');
    nav.replaceChildren(el('div', { class: 'nav-sub' }, 'Tags'), ...tags.map((t) => {
      const dot = el('span', { class: 'dot' });
      if (t.color) dot.style.setProperty('--tc', t.color);
      const a = el('a', { href: '#/tags/' + t.id, title: t.name }, dot, el('span', { class: 'grow' }, t.name));
      if (t.count) a.append(el('span', { class: 'count' }, String(t.count)));
      return a;
    }));
    nav.classList.toggle('hidden', !tags.length);
    markNav(view);
    if (view === 'files') renderFiles();
  }

  // The Tags… dialog: tick the tags the items should have, or make a new one.
  let tagColor = TAG_COLORS[5];
  async function openTags(paths) {
    if (!paths.length) return;
    // which tags the items have now
    const now = new Map(); // tag id -> how many of the items have it
    let have = {};
    try { have = (await api('POST', '/api/tags/of', { paths })).tags; } catch (e) { return toast(e.message, true); }
    for (const p of paths) for (const id of have[p] || []) now.set(id, (now.get(id) || 0) + 1);
    const want = new Map(); // tag id -> true/false/undefined (unchanged)
    const d = $('tag-dlg');
    $('tag-dlg-title').textContent = paths.length === 1 ? `Tags for "${base(paths[0])}"` : `Tags for ${paths.length} items`;
    const draw = () => {
      $('tag-dlg-list').replaceChildren(...tags.map((t) => {
        const n = now.get(t.id) || 0;
        const cb = el('input', { type: 'checkbox' });
        const state = want.has(t.id) ? want.get(t.id) : n === paths.length ? true : n === 0 ? false : null;
        cb.checked = state === true;
        cb.indeterminate = state === null;
        cb.onchange = () => want.set(t.id, cb.checked);
        return el('label', {}, cb, tagChip(t));
      }));
      if (!tags.length) $('tag-dlg-list').append(el('p', { class: 'muted small' }, 'No tags yet: make your first one below.'));
      $('tag-dlg-colors').replaceChildren(...TAG_COLORS.map((c) => {
        const b = el('button', { type: 'button', class: 'swatch' + (c === tagColor ? ' on' : ''), title: c, onclick: () => { tagColor = c; draw(); } });
        b.style.setProperty('--c', c);
        return b;
      }));
    };
    const add = async () => {
      const name = $('tag-dlg-new').value.trim();
      if (!name) return $('tag-dlg-new').focus();
      try {
        const t = await api('POST', '/api/tags', { name, color: tagColor });
        tags.push(t); tags.sort((a, b) => a.name.localeCompare(b.name));
        want.set(t.id, true);
        $('tag-dlg-new').value = '';
        draw();
      } catch (e) { toast(e.message, true); }
    };
    $('tag-dlg-add').onclick = add;
    $('tag-dlg-new').onkeydown = (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); add(); } };
    $('tag-dlg-new').value = '';
    draw();
    d.returnValue = '';
    d.showModal();
    d.addEventListener('close', async () => {
      if (d.returnValue !== 'ok') { loadTags(); return; }
      if ($('tag-dlg-new').value.trim()) await add();
      try {
        for (const [id, on] of want) await api('POST', `/api/tags/${id}/items`, { paths, on });
        if (want.size) toast(paths.length === 1 ? 'Tags saved' : `Tags saved on ${paths.length} items`);
      } catch (e) { toast(e.message, true); }
      await loadTags();
      refreshCurrent();
    }, { once: true });
  }

  // #/tags/<id>: everything with one tag
  let tagViewItems = [], tagViewID = 0;
  async function loadTagView(id) {
    tagViewID = id;
    if (!tags.length) await loadTags();
    const t = tagById(id);
    if (!t) { location.hash = '#/home'; return; }
    $('tag-title').textContent = t.name;
    document.title = t.name + ' · ' + window.avTheme.name();
    let d;
    try { d = await api('GET', `/api/tags/${id}/items`); } catch (e) { return toast(e.message, true); }
    if (tagViewID !== id || view !== 'tags') return;
    tagViewItems = d.items;
    const files = d.items.filter((f) => !f.isDir);
    const openIt = (f) => (f.isDir ? (location.hash = filesHash(f.path)) : openViewer(files, files.indexOf(f)));
    const menu = (f) => [
      { icon: f.isDir ? 'folder-input' : 'external-link', label: 'Open', run: () => openIt(f) },
      { icon: 'folder-input', label: 'Show in folder', run: () => { location.hash = filesHash(parent(f.path)); } },
      { icon: 'download', label: f.isDir ? 'Download as .zip' : 'Download', run: () => download(f, f.path) },
      { icon: 'tag', label: 'Tags…', run: () => openTags([f.path]) },
      { icon: 'x', label: 'Remove this tag', run: async () => { await api('POST', `/api/tags/${id}/items`, { paths: [f.path], on: false }).catch((e) => toast(e.message, true)); loadTags(); loadTagView(id); } },
    ];
    const wire = (n, f) => {
      n.onclick = () => openIt(f);
      n.oncontextmenu = (e) => { e.preventDefault(); openMenu(e.clientX, e.clientY, menu(f)); };
      n.querySelector('.more').onclick = (e) => { e.stopPropagation(); const r = e.currentTarget.getBoundingClientRect(); openMenu(r.right - 200, r.bottom + 4, menu(f)); };
      return n;
    };
    const where = (f) => (parent(f.path) === '/' ? 'My files' : base(parent(f.path)));
    const dirs = d.items.filter((f) => f.isDir);
    const many = (n, w) => n && `${n} ${w}${n === 1 ? '' : 's'}`;
    $('tag-lead').textContent = d.items.length ? 'Tag on ' + [many(dirs.length, 'folder'), many(files.length, 'file')].filter(Boolean).join(' and ') : 'Tag';
    $('tag-items').replaceChildren(
      ...(dirs.length ? [el('h2', {}, 'Folders'), el('div', { class: 'folders' }, ...dirs.map((f) => wire(folderCard(f, f.items == null ? where(f) : itemCount(f.items)), f)))] : []),
      ...(files.length ? [el('h2', {}, 'Files'), el('div', { class: 'grid' }, ...files.map((f) => {
        const thumb = el('div', { class: 'thumb' }, iconFor(f.name));
        addPreview(thumb, f, f.path);
        return wire(el('div', { class: 'tile' }, el('button', { class: 'icon-btn more', title: 'More' }, icon('ellipsis-vertical')),
          thumb, el('div', { class: 'info' }, el('div', { class: 'name', title: f.path }, f.name), el('div', { class: 'meta' }, where(f)), tagChips(f.tags))), f);
      }))] : []));
    $('tag-empty').classList.toggle('hidden', d.items.length > 0);
  }
  $('tag-edit').onclick = async () => {
    const t = tagById(tagViewID);
    if (!t) return;
    const v = await modal({ title: 'Rename or recolour tag', fields: [
      { id: 'name', label: 'Name', value: t.name },
      { id: 'color', label: 'Colour', type: 'select', value: t.color, options: TAG_COLORS.map((c, i) => [c, ['Red', 'Orange', 'Yellow', 'Green', 'Teal', 'Blue', 'Purple', 'Pink', 'Brown', 'Grey'][i]]) },
    ], ok: 'Save' });
    if (!v) return;
    try { await api('PUT', '/api/tags/' + t.id, { name: v.name, color: v.color }); } catch (e) { return toast(e.message, true); }
    await loadTags();
    loadTagView(t.id);
  };
  $('tag-del').onclick = async () => {
    const t = tagById(tagViewID);
    if (!t) return;
    const ok = await modal({ title: `Delete the tag "${t.name}"?`, text: 'The files and folders stay as they are; only the tag goes.', ok: 'Delete tag', danger: true });
    if (!ok) return;
    try { await api('DELETE', '/api/tags/' + t.id); } catch (e) { return toast(e.message, true); }
    await loadTags();
    location.hash = '#/home';
  };

  // ---------- name, logo and wallpaper (admin) ----------
  function drawBrandCard() {
    const b = window.avTheme.brand || {};
    if (document.activeElement !== $('br-name')) $('br-name').value = b.name || '';
    for (const [k, on] of [['logo', b.logo], ['wall', b.wallpaper]]) {
      const box = $('br-' + k);
      box.textContent = on || k === 'wall' ? '' : 'None';
      if (k === 'wall' && !on) box.style.backgroundImage = 'url("/assets/wall.jpg")';
      else if (on) box.style.backgroundImage = `url("/branding/${k}?v=${+b.updated || 0}")`;
      else box.style.removeProperty('background-image');
      $(`br-${k}-rm`).classList.toggle('hidden', !on);
    }
  }
  async function loadBrandCard() {
    try { window.avTheme.setBrand(await api('GET', '/api/branding')); } catch { /* shown from the cache */ }
    drawBrandCard();
  }
  document.addEventListener('avbrand', () => { if (view === 'admin') drawBrandCard(); });
  $('br-save').onclick = async () => {
    try { window.avTheme.setBrand(await api('PUT', '/api/admin/branding', { name: $('br-name').value })); toast('Name saved'); drawBrandCard(); }
    catch (e) { toast(e.message, true); }
  };
  async function brandPicture(which, file) {
    try {
      const r = await fetch('/api/admin/branding/' + which, { method: file ? 'PUT' : 'DELETE', headers: { 'X-AV': '1', 'Content-Type': 'application/octet-stream' }, body: file || undefined });
      const d = await r.json().catch(() => ({}));
      if (!r.ok) throw new Error(d.error || r.statusText);
      window.avTheme.setBrand(d);
      drawBrandCard();
      toast(file ? (which === 'logo' ? 'Logo saved' : 'Wallpaper saved') : 'Removed');
    } catch (e) { toast(e.message, true); }
  }
  for (const k of ['logo', 'wall']) {
    $(`br-${k}-up`).onclick = () => {
      const inp = el('input', { type: 'file', accept: 'image/png,image/jpeg,image/webp,image/gif' });
      inp.onchange = () => { if (inp.files[0]) brandPicture(k, inp.files[0]); };
      inp.click();
    };
    $(`br-${k}-rm`).onclick = () => brandPicture(k, null);
  }

  // ---------- auto-sort (Settings) ----------
  let sortRules = [];
  const RULE_KINDS = [
    ['PDFs', 'pdf'], ['Photos', 'jpg jpeg png heic webp gif'], ['Videos', 'mp4 mov mkv avi webm'],
    ['Documents', 'doc docx odt rtf txt md'], ['Spreadsheets', 'xls xlsx ods csv'], ['Archives', 'zip rar 7z tar gz'],
    ['Installers', 'exe msi dmg apk deb'], ['Music', 'mp3 flac m4a ogg wav'],
  ];
  function ruleText(r) {
    const what = [r.exts.length ? r.exts.map((e) => '.' + e).join(' ') : 'Files', r.contains ? `named "…${r.contains}…"` : ''].filter(Boolean).join(' ');
    return { what: `${what} in ${r.folder === '/' ? 'My files' : r.folder}`, where: `→ ${r.dest.replace('{year}', '‹year›').replace('{month}', '‹month›')}` + (r.moved ? ` · ${r.moved} moved` : '') };
  }
  async function loadSort() {
    let d;
    try { d = await api('GET', '/api/autosort'); } catch { return; }
    sortRules = d.rules;
    $('as-on').checked = d.enabled;
    $('as-rules').replaceChildren(...sortRules.map((r) => {
      const t = ruleText(r);
      return el('div', { class: 'rule' + (r.enabled ? '' : ' off') }, icon('wand'),
        el('div', { class: 'grow' }, el('div', { class: 'what' }, t.what), el('div', { class: 'muted small' }, t.where + (r.enabled ? '' : ' · off'))),
        el('button', { type: 'button', class: 'btn small', title: 'Sort the files already there now', onclick: () => runRule(r) }, 'Sort now'),
        el('button', { type: 'button', class: 'icon-btn', title: 'Edit', onclick: () => editRule(r) }, icon('pencil')));
    }));
    if (!sortRules.length) $('as-rules').append(el('p', { class: 'muted small' }, 'No rules yet.'));
  }
  $('as-on').onchange = async (e) => {
    try {
      await api('PUT', '/api/autosort', { enabled: e.target.checked });
      toast(e.target.checked ? (sortRules.length ? 'Auto-sort is on' : 'Auto-sort is on: add a rule to say what goes where') : 'Auto-sort is off');
    } catch (err) { toast(err.message, true); e.target.checked = !e.target.checked; }
  };
  async function runRule(r) {
    try {
      const d = await api('POST', `/api/autosort/rules/${r.id}/run`);
      toast(d.moved ? `Moved ${d.moved} file${d.moved > 1 ? 's' : ''}` : 'Nothing to move right now');
      loadSort();
      if (view === 'files') loadFiles();
    } catch (e) { toast(e.message, true); }
  }
  $('as-add').onclick = () => editRule(null);
  function editRule(r) {
    const d = $('rule-dlg');
    const dateRe = /\/\{year\}(\/\{month\})?$/;
    const st = { folder: r ? r.folder : '/Downloads', dest: r ? r.dest.replace(dateRe, '') : '' };
    const m = r && r.dest.match(dateRe);
    $('rule-title').textContent = r ? 'Edit rule' : 'New auto-sort rule';
    $('rule-exts').value = r ? r.exts.join(', ') : 'pdf';
    $('rule-contains').value = r ? r.contains : '';
    $('rule-date').value = m ? m[0] : '';
    $('rule-on').checked = r ? r.enabled : true;
    $('rule-del').classList.toggle('hidden', !r);
    const drawFolders = () => {
      $('rule-folder').querySelector('span').textContent = st.folder === '/' ? 'My files' : st.folder;
      $('rule-dest').querySelector('span').textContent = st.dest === '/' ? 'My files' : st.dest || 'Choose a folder';
    };
    const drawKinds = () => {
      const have = new Set($('rule-exts').value.toLowerCase().split(/[\s,]+/).map((x) => x.replace(/^\./, '')).filter(Boolean));
      $('rule-kinds').replaceChildren(...RULE_KINDS.map(([label, list]) => {
        const exts = list.split(' ');
        const on = exts.every((x) => have.has(x));
        return el('button', { type: 'button', class: 'chip' + (on ? ' on' : ''), onclick: () => {
          for (const x of exts) if (on) have.delete(x); else have.add(x);
          $('rule-exts').value = [...have].join(', ');
          drawKinds();
        } }, label);
      }));
    };
    $('rule-exts').oninput = drawKinds;
    $('rule-folder').onclick = async () => { const p = await chooseFolder('Watch which folder?', st.folder); if (p) { st.folder = p; drawFolders(); } };
    $('rule-dest').onclick = async () => { const p = await chooseFolder('Move the files to', st.dest || '/'); if (p) { st.dest = p; drawFolders(); } };
    $('rule-del').onclick = async () => {
      d.close('cancel');
      try { await api('DELETE', '/api/autosort/rules/' + r.id); toast('Rule deleted'); } catch (e) { toast(e.message, true); }
      loadSort();
    };
    drawFolders(); drawKinds();
    d.returnValue = '';
    d.showModal();
    const done = async () => {
      if (d.returnValue !== 'ok') return;
      if (!st.dest) { toast('Choose the folder to move the files to', true); d.showModal(); return d.addEventListener('close', done, { once: true }); }
      const body = { folder: st.folder, dest: (st.dest.replace(/\/+$/, '') + $('rule-date').value) || '/', exts: [$('rule-exts').value], contains: $('rule-contains').value, enabled: $('rule-on').checked };
      try {
        if (r) await api('PUT', '/api/autosort/rules/' + r.id, body);
        else await api('POST', '/api/autosort/rules', body);
      } catch (e) { toast(e.message, true); d.showModal(); return d.addEventListener('close', done, { once: true }); }
      if (!r && !$('as-on').checked) toast('Rule saved. Turn on "Sort new files with these rules" to use it.');
      loadSort();
    };
    d.addEventListener('close', done, { once: true });
  }

  loadMe().then(() => { route(); loadTags(); if (me.isAdmin) loadUpdate(false); }).catch(() => {});
})();
