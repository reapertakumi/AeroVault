// The page people see when they open a share link (/s/<token>).
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  function el(tag, attrs = {}, ...kids) {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
      else if (k === 'class') e.className = v;
      else e.setAttribute(k, v === true ? '' : v);
    }
    for (const k of kids.flat()) if (k != null && k !== false) e.append(k);
    return e;
  }
  const icon = (n) => {
    const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    s.setAttribute('class', 'ic');
    const u = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    u.setAttribute('href', '/assets/icons.svg#i-' + n);
    s.append(u);
    return s;
  };
  const q = encodeURIComponent;
  const join = (dir, name) => (dir === '/' ? '' : dir) + '/' + name;
  const ext = (n) => { const i = n.lastIndexOf('.'); return i > 0 ? n.slice(i + 1).toLowerCase() : ''; };
  const IMG = ['jpg', 'jpeg', 'png', 'gif', 'webp', 'heic', 'heif', 'avif', 'bmp'];
  const THUMB = IMG.concat(['mp4', 'mov', 'm4v', 'webm', 'mkv', 'pdf']);
  function fmtSize(n) {
    if (!n) return '0 B';
    const u = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.min(Math.floor(Math.log(n) / Math.log(1024)), u.length - 1);
    return (n / 1024 ** i).toFixed(i ? 1 : 0) + ' ' + u[i];
  }
  const dateFmt = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
  function toast(msg, isErr) {
    const t = el('div', { class: 'toast' + (isErr ? ' err' : '') }, icon(isErr ? 'info' : 'check'), el('span', {}, msg));
    $('toasts').append(t);
    setTimeout(() => t.remove(), isErr ? 5000 : 3000);
  }

  const token = location.pathname.split('/')[2] || '';
  const API = '/api/s/' + q(token);
  async function api(method, url, body) {
    const opts = { method, headers: { 'X-AV': '1' } };
    if (body !== undefined) { opts.headers['Content-Type'] = 'application/json'; opts.body = JSON.stringify(body); }
    const r = await fetch(API + url, opts);
    const d = await r.json().catch(() => ({}));
    if (!r.ok) { const e = new Error(d.error || r.statusText); e.status = r.status; e.locked = d.locked; throw e; }
    return d;
  }

  let meta = null;
  let cwd = '/';
  function show(id) {
    for (const s of ['sp-msg', 'sp-lock', 'sp-view', 'sp-request']) $(s).classList.toggle('hidden', s !== id);
  }
  function message(title, text) {
    $('sp-msg-title').textContent = title;
    $('sp-msg-text').replaceChildren(...[].concat(text));
    show('sp-msg');
  }

  async function start() {
    try { meta = await api('GET', ''); } catch (e) {
      if (e.locked) { show('sp-lock'); $('sp-pass').focus(); return; }
      if (e.status === 401) {
        return message('Sign in to open this', ['This folder was shared with a user of this vault. ',
          el('a', { class: 'link', href: '/login' }, 'Sign in'), ', then find it under Shared.']);
      }
      return message(e.status === 410 ? 'This link has expired' : 'Link not found', e.message);
    }
    $('sp-home').classList.toggle('hidden', !meta.signedIn);
    document.title = meta.name + ' · ' + ((window.avTheme && window.avTheme.name()) || 'AeroVault');
    if (meta.kind === 'request') return showRequest();
    cwd = '/';
    if (meta.isDir) {
      const h = decodeURIComponent(location.hash.slice(1));
      if (h.startsWith('/')) cwd = h;
    }
    show('sp-view');
    if (meta.note) { $('sp-note').textContent = meta.note; $('sp-note').classList.remove('hidden'); }
    $('sp-up').classList.toggle('hidden', !meta.canWrite);
    $('sp-mkdir').classList.toggle('hidden', !meta.canWrite);
    load();
  }

  $('sp-lock').onsubmit = async (e) => {
    e.preventDefault();
    try { await api('POST', '/unlock', { password: $('sp-pass').value }); $('sp-lock-err').textContent = ''; start(); }
    catch (err) { $('sp-lock-err').textContent = err.message; }
  };

  // ---------- browsing ----------
  async function load() {
    let d;
    try { d = await api('GET', '/list?path=' + q(cwd)); } catch (e) {
      if (e.status === 404 && cwd !== '/') { cwd = '/'; return load(); }
      return message(e.status === 410 ? 'This link has expired' : 'Could not open this', e.message);
    }
    cwd = d.path;
    if (meta.isDir) history.replaceState(null, '', cwd === '/' ? location.pathname : '#' + encodeURI(cwd));
    const parts = cwd.split('/').filter(Boolean);
    $('sp-title').textContent = parts.length ? parts[parts.length - 1] : meta.name;
    const crumbs = [el('a', { href: '#', onclick: (e) => { e.preventDefault(); go('/'); } }, meta.name)];
    parts.forEach((p, i) => {
      const to = '/' + parts.slice(0, i + 1).join('/');
      crumbs.push(icon('chevron-right'), el('a', { href: '#', onclick: (e) => { e.preventDefault(); go(to); } }, p));
    });
    $('sp-crumbs').replaceChildren(...(meta.isDir && parts.length ? crumbs : []));
    const bits = ['Shared by ' + meta.owner];
    if (meta.expiresAt) bits.push('until ' + dateFmt.format(new Date(meta.expiresAt * 1000)));
    if (meta.maxDownloads) bits.push(`${meta.downloadsLeft} download${meta.downloadsLeft === 1 ? '' : 's'} left`);
    $('sp-sub').textContent = bits.join(' · ');
    const zip = $('sp-zip');
    zip.classList.toggle('hidden', !meta.isDir);
    zip.href = API + '/zip?path=' + q(cwd);
    if (!meta.isDir && d.entries[0]) {
      zip.classList.remove('hidden');
      zip.href = API + '/file?download=1&path=' + q('/' + d.entries[0].name);
      zip.lastChild.textContent = 'Download';
    }
    const entries = d.entries.slice().sort((a, b) => (b.isDir - a.isDir) || a.name.localeCompare(b.name, undefined, { numeric: true }));
    $('sp-empty').classList.toggle('hidden', entries.length > 0);
    $('sp-list').replaceChildren(...entries.map(row));
  }
  function go(p) { cwd = p; load(); }
  addEventListener('hashchange', () => {
    const h = decodeURIComponent(location.hash.slice(1)) || '/';
    if (meta && meta.isDir && h !== cwd) go(h.startsWith('/') ? h : '/');
  });

  function row(f) {
    const p = meta.isDir ? join(cwd, f.name) : '/' + f.name;
    const mini = el('div', { class: 'mini' }, icon(f.isDir ? 'folder-input' : IMG.includes(ext(f.name)) ? 'image' : 'file-text'));
    if (!f.isDir && THUMB.includes(ext(f.name))) {
      const img = el('img', { alt: '', loading: 'lazy', src: `${API}/thumb?path=${q(p)}&v=${f.mtime}-${f.size}` });
      img.onload = () => img.classList.add('ok');
      img.onerror = () => img.remove();
      mini.append(img);
    }
    const acts = el('div', { class: 'acts on' });
    if (!f.isDir) acts.append(el('a', { class: 'icon-btn', title: 'Download', href: `${API}/file?download=1&path=${q(p)}` }, icon('download')));
    if (meta.canWrite) {
      acts.append(el('button', { class: 'icon-btn', title: 'Delete', onclick: async (e) => {
        e.stopPropagation();
        if (!confirm(`Delete “${f.name}”? It goes to ${meta.owner}'s trash.`)) return;
        try { await api('POST', '/delete', { paths: [p] }); toast('Deleted'); load(); } catch (err) { toast(err.message, true); }
      } }, icon('trash-2')));
    }
    return el('div', { class: 'row share-row', onclick: (e) => {
      if (e.target.closest('a,button')) return;
      if (f.isDir) return go(p);
      if (IMG.includes(ext(f.name))) return viewImage(p, f);
      window.open(`${API}/file?path=${q(p)}`, '_blank', 'noopener');
    } }, mini,
    el('div', { class: 'grow' }, el('div', { class: 'name' }, f.name),
      el('div', { class: 'path' }, f.isDir ? 'Folder' : fmtSize(f.size) + ' · ' + dateFmt.format(new Date(f.mtime * 1000)))),
    acts);
  }

  function viewImage(p, f) {
    const img = $('sp-v-img');
    img.src = `${API}/thumb?s=preview&path=${q(p)}&v=${f.mtime}-${f.size}`;
    img.classList.remove('ok');
    img.onload = () => img.classList.add('ok');
    img.onerror = () => { img.onerror = null; img.src = `${API}/file?path=${q(p)}`; };
    clearTimeout(leaving);
    $('sp-viewer').classList.remove('hidden', 'closing');
  }
  let leaving = 0;
  const closeImage = () => {
    const v = $('sp-viewer');
    if (v.classList.contains('hidden')) return;
    v.classList.add('closing');
    clearTimeout(leaving);
    leaving = setTimeout(() => { v.classList.add('hidden'); v.classList.remove('closing'); }, 190);
  };
  $('sp-v-close').onclick = closeImage;
  $('sp-viewer').onclick = (e) => { if (e.target === $('sp-viewer')) closeImage(); };
  addEventListener('keydown', (e) => { if (e.key === 'Escape') closeImage(); });

  $('sp-mkdir').onclick = async () => {
    const name = (prompt('Folder name') || '').trim();
    if (!name) return;
    try { await api('POST', '/mkdir', { path: join(cwd, name) }); load(); } catch (e) { toast(e.message, true); }
  };

  // ---------- uploads ----------
  function showRequest() {
    show('sp-request');
    $('sp-req-title').textContent = 'Send files to ' + meta.owner;
    $('sp-req-sub').textContent = `They go into “${meta.name}”.` + (meta.expiresAt ? ` Open until ${dateFmt.format(new Date(meta.expiresAt * 1000))}.` : '');
    if (meta.note) { $('sp-req-note').textContent = meta.note; $('sp-req-note').classList.remove('hidden'); }
  }
  $('sp-req-pick').onclick = () => $('sp-files').click();
  $('sp-up').onclick = () => $('sp-files').click();
  $('sp-files').onchange = () => { uploadAll([...$('sp-files').files]); $('sp-files').value = ''; };
  for (const ev of ['dragenter', 'dragover']) {
    document.addEventListener(ev, (e) => {
      if (!meta || !meta.canWrite || !e.dataTransfer || ![...e.dataTransfer.types].includes('Files')) return;
      e.preventDefault();
      document.body.classList.add('dropping');
    });
  }
  document.addEventListener('dragleave', (e) => { if (!e.relatedTarget) document.body.classList.remove('dropping'); });
  document.addEventListener('drop', (e) => {
    document.body.classList.remove('dropping');
    if (!meta || !meta.canWrite || !e.dataTransfer || !e.dataTransfer.files.length) return;
    e.preventDefault();
    uploadAll([...e.dataTransfer.files]);
  });

  let queue = Promise.resolve();
  function uploadAll(list) {
    const box = meta.kind === 'request' ? $('sp-sent') : $('sp-list');
    for (const file of list) {
      const bar = el('div', { class: 'bar' }, el('i'));
      const status = el('div', { class: 'path' }, 'Waiting…');
      const r = el('div', { class: 'row share-row' }, el('div', { class: 'mini' }, icon('upload')),
        el('div', { class: 'grow' }, el('div', { class: 'name' }, file.name), status, bar));
      box.prepend(r);
      queue = queue.then(() => upload(file, status, bar, r));
    }
    queue.then(() => { if (meta.kind !== 'request') load(); });
  }
  function upload(file, status, bar, r) {
    return new Promise((resolve) => {
      const x = new XMLHttpRequest();
      x.open('PUT', `${API}/upload?path=${q(cwd)}&name=${q(file.name)}`);
      x.setRequestHeader('X-AV', '1');
      x.upload.onprogress = (e) => {
        if (!e.lengthComputable) return;
        bar.firstChild.style.width = (100 * e.loaded / e.total).toFixed(1) + '%';
        status.textContent = `${fmtSize(e.loaded)} of ${fmtSize(e.total)}`;
      };
      x.onload = () => {
        let d = {};
        try { d = JSON.parse(x.responseText); } catch { /* ignore */ }
        bar.remove();
        if (x.status === 201) {
          status.textContent = 'Sent · ' + fmtSize(file.size) + (d.name && d.name !== file.name ? ` · saved as ${d.name}` : '');
          r.querySelector('.mini').replaceChildren(icon('circle-check'));
        } else {
          status.textContent = 'Failed: ' + (d.error || x.statusText);
          r.classList.add('failed');
        }
        resolve();
      };
      x.onerror = () => { bar.remove(); status.textContent = 'Failed: connection lost'; r.classList.add('failed'); resolve(); };
      x.send(file);
    });
  }

  start();
})();
