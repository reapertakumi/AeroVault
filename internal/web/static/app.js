(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const PARALLEL = 3; // concurrent chunk requests per file
  let me = null;
  let cwd = decodeURIComponent(location.hash.slice(1)) || '/';

  // ---------- helpers ----------
  function el(tag, attrs = {}, ...kids) {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      if (k === 'class') e.className = v;
      else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
      else e.setAttribute(k, v);
    }
    for (const k of kids) if (k != null) e.append(k);
    return e;
  }
  const join = (dir, name) => (dir === '/' ? '' : dir) + '/' + name;
  const q = (p) => encodeURIComponent(p);

  function fmtSize(n) {
    if (!n) return '0 B';
    const u = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.min(Math.floor(Math.log(n) / Math.log(1024)), u.length - 1);
    return (n / 1024 ** i).toFixed(i ? 1 : 0) + ' ' + u[i];
  }
  const fmtDate = (s) => (s ? new Date(s * 1000).toLocaleString() : '—');

  let toastTimer;
  function toast(msg, isErr) {
    const t = $('toast');
    t.textContent = msg;
    t.className = isErr ? 'err' : '';
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => t.classList.add('hidden'), 3500);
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

  // Minimal modal: fields = [{id, label, type, value}]; resolves to values or null.
  function modal({ title, text = '', fields = [], ok = 'OK', danger = false }) {
    const d = $('modal');
    $('modal-title').textContent = title;
    $('modal-text').textContent = text;
    const box = $('modal-fields');
    box.replaceChildren(...fields.map((f) =>
      el('input', { id: 'mf-' + f.id, type: f.type || 'text', placeholder: f.label, value: f.value || '', autocomplete: 'off' })));
    $('modal-ok').textContent = ok;
    $('modal-ok').className = danger ? 'danger' : 'primary';
    d.returnValue = ''; // Esc must not reuse a previous "ok"
    d.showModal();
    const first = box.querySelector('input');
    if (first) { first.focus(); const dot = first.value.lastIndexOf('.'); first.setSelectionRange(0, dot > 0 ? dot : first.value.length); }
    return new Promise((resolve) => {
      d.addEventListener('close', () => {
        if (d.returnValue !== 'ok') return resolve(null);
        const out = {};
        for (const f of fields) out[f.id] = $('mf-' + f.id).value;
        resolve(out);
      }, { once: true });
    });
  }

  // ---------- session ----------
  async function loadMe() {
    const d = await api('GET', '/api/me');
    me = d.user;
    $('whoami').textContent = me.username;
    $('usage').textContent = fmtSize(d.usedBytes) + (me.quotaBytes ? ' / ' + fmtSize(me.quotaBytes) : ' used');
    $('nav-admin').classList.toggle('hidden', !me.isAdmin);
  }

  $('btn-logout').onclick = async () => { await api('POST', '/api/logout'); location.href = '/login'; };
  $('btn-password').onclick = async () => {
    const v = await modal({ title: 'Change password', fields: [
      { id: 'cur', label: 'Current password', type: 'password' },
      { id: 'n1', label: 'New password (min 8)', type: 'password' },
      { id: 'n2', label: 'Repeat new password', type: 'password' }], ok: 'Change' });
    if (!v) return;
    if (v.n1 !== v.n2) return toast('Passwords do not match', true);
    try { await api('POST', '/api/me/password', { current: v.cur, new: v.n1 }); toast('Password changed'); }
    catch (e) { toast(e.message, true); }
  };

  // ---------- views ----------
  document.querySelectorAll('header nav button').forEach((b) => {
    b.onclick = () => showView(b.dataset.view);
  });
  function showView(v) {
    document.querySelectorAll('header nav button').forEach((b) => b.classList.toggle('active', b.dataset.view === v));
    $('view-files').classList.toggle('hidden', v !== 'files');
    $('view-admin').classList.toggle('hidden', v !== 'admin');
    if (v === 'admin') { loadUsers(); loadBackups(); }
  }

  // ---------- files ----------
  function renderCrumbs() {
    const parts = cwd.split('/').filter(Boolean);
    const c = $('crumbs');
    c.replaceChildren(el('a', { href: '#/' }, 'Home'));
    let acc = '';
    for (const p of parts) {
      acc += '/' + p;
      c.append(el('span', { class: 'sep' }, '/'), el('a', { href: '#' + q(acc) }, p));
    }
  }

  async function loadFiles() {
    renderCrumbs();
    let data;
    try { data = await api('GET', '/api/files?path=' + q(cwd)); }
    catch (e) { toast(e.message, true); if (cwd !== '/') { location.hash = '/'; } return; }
    const tb = $('list');
    tb.replaceChildren();
    $('empty').classList.toggle('hidden', data.entries.length > 0);
    for (const f of data.entries) {
      const p = join(cwd, f.name);
      const link = f.isDir
        ? el('a', { href: '#' + q(p) }, el('span', { class: 'icon dir' }, '▣'), f.name)
        : el('a', { href: '/api/files/content?path=' + q(p), target: '_blank', rel: 'noopener' }, el('span', { class: 'icon' }, '▤'), f.name);
      const actions = el('td', { class: 'actions' },
        f.isDir
          ? el('a', { href: '/api/files/zip?path=' + q(p), title: 'Download as zip' }, el('button', { class: 'ghost', type: 'button' }, '⤓'))
          : el('a', { href: '/api/files/content?download=1&path=' + q(p), title: 'Download' }, el('button', { class: 'ghost', type: 'button' }, '⤓')),
        el('button', { class: 'ghost', title: 'Rename / move', onclick: () => renameItem(f.name) }, '✎'),
        el('button', { class: 'ghost danger', title: 'Delete', onclick: () => deleteItem(f.name, f.isDir) }, '🗑'));
      tb.append(el('tr', {},
        el('td', { class: 'name' }, link),
        el('td', { class: 'num muted hide-sm' }, f.isDir ? '—' : fmtSize(f.size)),
        el('td', { class: 'num muted hide-sm' }, fmtDate(f.mtime)),
        actions));
    }
  }

  window.addEventListener('hashchange', () => {
    cwd = decodeURIComponent(location.hash.slice(1)) || '/';
    showView('files');
    loadFiles();
  });

  $('btn-mkdir').onclick = async () => {
    const v = await modal({ title: 'New folder', fields: [{ id: 'name', label: 'Folder name' }], ok: 'Create' });
    if (!v || !v.name.trim()) return;
    try { await api('POST', '/api/files/mkdir', { path: join(cwd, v.name.trim()) }); loadFiles(); }
    catch (e) { toast(e.message, true); }
  };
  $('btn-zip').onclick = () => { location.href = '/api/files/zip?path=' + q(cwd); };

  async function renameItem(name) {
    const v = await modal({ title: 'Rename or move', text: 'Enter a new name, or a full path starting with / to move.',
      fields: [{ id: 'to', label: 'New name', value: name }], ok: 'Save' });
    if (!v || !v.to.trim() || v.to === name) return;
    const to = v.to.startsWith('/') ? v.to : join(cwd, v.to.trim());
    try { await api('POST', '/api/files/move', { from: join(cwd, name), to }); loadFiles(); }
    catch (e) { toast(e.message, true); }
  }

  async function deleteItem(name, isDir) {
    const v = await modal({ title: 'Delete ' + (isDir ? 'folder' : 'file') + '?',
      text: `"${name}"${isDir ? ' and everything inside it' : ''} will be permanently deleted.`, ok: 'Delete', danger: true });
    if (!v) return;
    try { await api('POST', '/api/files/delete', { paths: [join(cwd, name)] }); loadFiles(); loadMe(); }
    catch (e) { toast(e.message, true); }
  }

  // ---------- uploads ----------
  $('btn-upload').onclick = () => $('file-input').click();
  $('file-input').onchange = (e) => { enqueue([...e.target.files].map((f) => ({ file: f, rel: f.name }))); e.target.value = ''; };
  $('btn-uploads-close').onclick = () => $('uploads').classList.add('hidden');

  let dragDepth = 0;
  window.addEventListener('dragenter', (e) => { if (hasFiles(e)) { dragDepth++; $('drop').classList.remove('hidden'); } });
  window.addEventListener('dragleave', () => { if (--dragDepth <= 0) { dragDepth = 0; $('drop').classList.add('hidden'); } });
  window.addEventListener('dragover', (e) => { if (hasFiles(e)) e.preventDefault(); });
  window.addEventListener('drop', async (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    dragDepth = 0;
    $('drop').classList.add('hidden');
    if ($('view-files').classList.contains('hidden')) showView('files');
    const items = [...e.dataTransfer.items].map((i) => i.webkitGetAsEntry && i.webkitGetAsEntry()).filter(Boolean);
    const out = [];
    if (items.length) for (const it of items) await walkEntry(it, '', out);
    else for (const f of e.dataTransfer.files) out.push({ file: f, rel: f.name });
    enqueue(out);
  });
  const hasFiles = (e) => e.dataTransfer && [...e.dataTransfer.types].includes('Files');

  // Recursively collect files from a dropped folder.
  async function walkEntry(entry, prefix, out) {
    if (entry.isFile) {
      const file = await new Promise((res, rej) => entry.file(res, rej));
      out.push({ file, rel: prefix + file.name });
    } else if (entry.isDirectory) {
      const reader = entry.createReader();
      let batch;
      do {
        batch = await new Promise((res, rej) => reader.readEntries(res, rej));
        for (const c of batch) await walkEntry(c, prefix + entry.name + '/', out);
      } while (batch.length);
    }
  }

  const queue = [];
  let active = 0;
  function enqueue(list) {
    if (!list.length) return;
    $('uploads').classList.remove('hidden');
    const base = cwd;
    for (const { file, rel } of list) {
      const row = el('div', { class: 'up' }, el('div', { class: 'n' }, rel), el('div', { class: 'bar' }, el('i')), el('div', { class: 'meta' }, 'queued'));
      $('up-list').prepend(row);
      queue.push({ file, path: join(base, rel), row });
    }
    pump();
  }
  function pump() {
    while (active < 2 && queue.length) {
      const job = queue.shift();
      active++;
      uploadFile(job).finally(() => { active--; pump(); if (!active && !queue.length) { loadFiles(); loadMe(); } });
    }
  }

  async function uploadFile({ file, path, row }) {
    const bar = row.querySelector('i');
    const meta = row.querySelector('.meta');
    const started = performance.now();
    let overwrite = false;
    try {
      let up;
      try {
        up = await api('POST', '/api/uploads', { path, size: file.size, overwrite });
      } catch (e) {
        if (!/exists/.test(e.message)) throw e;
        const v = await modal({ title: 'File exists', text: `"${path}" already exists. Replace it?`, ok: 'Replace', danger: true });
        if (!v) { meta.textContent = 'skipped'; return; }
        overwrite = true;
        up = await api('POST', '/api/uploads', { path, size: file.size, overwrite });
      }
      const chunk = up.chunkSize;
      const offsets = [];
      for (let o = 0; o < file.size; o += chunk) offsets.push(o);
      let sent = 0;
      const progress = () => {
        const pct = file.size ? (sent / file.size) * 100 : 100;
        bar.style.width = pct.toFixed(1) + '%';
        const secs = (performance.now() - started) / 1000;
        meta.textContent = `${fmtSize(sent)} / ${fmtSize(file.size)} · ${fmtSize(sent / Math.max(secs, 0.001))}/s`;
      };
      const worker = async () => {
        while (offsets.length) {
          const off = offsets.shift();
          const blob = file.slice(off, off + chunk);
          for (let attempt = 1; ; attempt++) {
            try {
              const r = await fetch(`/api/uploads/${up.id}?offset=${off}`, { method: 'PUT', headers: { 'X-AV': '1' }, body: blob });
              if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || r.statusText);
              break;
            } catch (e) {
              if (attempt >= 5) throw e;
              meta.textContent = `retrying (${attempt})…`;
              await new Promise((res) => setTimeout(res, 1000 * attempt));
            }
          }
          sent += blob.size;
          progress();
        }
      };
      await Promise.all(Array.from({ length: Math.min(PARALLEL, offsets.length) }, worker));
      await api('POST', `/api/uploads/${up.id}/finish?overwrite=${overwrite ? 1 : 0}`);
      sent = file.size; progress();
      row.classList.add('done');
      meta.textContent += ' · done';
    } catch (e) {
      row.classList.add('err');
      bar.style.width = '100%';
      meta.textContent = 'failed: ' + e.message;
    }
  }

  // ---------- admin: users ----------
  async function loadUsers() {
    let users;
    try { users = await api('GET', '/api/admin/users'); } catch (e) { return toast(e.message, true); }
    $('users').replaceChildren(...users.map((u) => el('tr', {},
      el('td', {}, u.username, ' ', u.isAdmin ? el('span', { class: 'badge admin' }, 'admin') : null),
      el('td', { class: 'num muted' }, fmtSize(u.usedBytes)),
      el('td', { class: 'num muted hide-sm' }, u.quotaBytes ? fmtSize(u.quotaBytes) : 'none'),
      el('td', { class: 'actions' },
        el('button', { class: 'ghost', title: 'Edit quota / role', onclick: () => editUser(u) }, '✎'),
        el('button', { class: 'ghost', title: 'Reset password', onclick: () => resetPw(u) }, '🔑'),
        u.id === me.id ? null : el('button', { class: 'ghost danger', title: 'Delete user', onclick: () => delUser(u) }, '🗑')))));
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
    const v = await modal({ title: 'Edit ' + u.username, text: 'Quota in GB (0 = unlimited). Type "admin" or "user" for the role.', fields: [
      { id: 'quota', label: 'Quota GB', type: 'number', value: u.quotaBytes ? (u.quotaBytes / 1024 ** 3).toString() : '0' },
      { id: 'role', label: 'admin or user', value: u.isAdmin ? 'admin' : 'user' }], ok: 'Save' });
    if (!v) return;
    try {
      await api('POST', '/api/admin/users/' + u.id, { isAdmin: v.role.trim().toLowerCase() === 'admin', quotaBytes: Math.round((+v.quota || 0) * 1024 ** 3) });
      loadUsers(); loadMe();
    } catch (e) { toast(e.message, true); }
  }

  async function resetPw(u) {
    const v = await modal({ title: 'Reset password for ' + u.username, text: 'Signs the user out everywhere.',
      fields: [{ id: 'pw', label: 'New password (min 8)', type: 'password' }], ok: 'Reset' });
    if (!v) return;
    try { await api('POST', `/api/admin/users/${u.id}/password`, { password: v.pw }); toast('Password reset'); }
    catch (e) { toast(e.message, true); }
  }

  async function delUser(u) {
    const v = await modal({ title: 'Delete ' + u.username + '?', text: 'The account AND all of its files will be permanently deleted. Backups are not touched.', ok: 'Delete user', danger: true });
    if (!v) return;
    try { await api('DELETE', '/api/admin/users/' + u.id); loadUsers(); }
    catch (e) { toast(e.message, true); }
  }

  // ---------- admin: backups ----------
  let backupPoll;
  async function loadBackups() {
    let d;
    try { d = await api('GET', '/api/admin/backups'); } catch (e) { return toast(e.message, true); }
    $('backup-info').textContent = (d.schedule === 'off' ? 'Scheduled backups are off.' : `Daily at ${d.schedule}.`) +
      ` Keeping the last ${d.keep} snapshots. Unchanged files are hard-linked, so each snapshot is a full copy that only stores what changed.`;
    $('btn-backup').disabled = d.running;
    $('btn-backup').textContent = d.running ? 'Backup running…' : 'Backup now';
    $('btn-backup-latest').classList.toggle('hidden', !d.snapshots.some((s) => s.onDisk));
    $('backups').replaceChildren(...d.snapshots.map((s) => el('tr', {},
      el('td', {}, s.name),
      el('td', {}, el('span', { class: 'badge ' + s.status, title: s.error || '' }, s.status), s.onDisk ? null : el('span', { class: 'muted' }, ' (pruned)')),
      el('td', { class: 'num muted hide-sm' }, s.files ? `${s.files} (${s.linked} linked)` : '—'),
      el('td', { class: 'num muted hide-sm' }, s.status === 'ok' ? fmtSize(s.bytes) : '—'),
      el('td', { class: 'actions' }, s.onDisk
        ? el('a', { href: `/api/admin/backups/${s.name}/download`, title: 'Download .tar.zst' }, el('button', { class: 'ghost', type: 'button' }, '⤓'))
        : null))));
    clearTimeout(backupPoll);
    if (d.running) backupPoll = setTimeout(loadBackups, 2000);
  }
  $('btn-backup').onclick = async () => {
    try { await api('POST', '/api/admin/backups'); toast('Backup started'); setTimeout(loadBackups, 500); }
    catch (e) { toast(e.message, true); }
  };

  // ---------- boot ----------
  loadMe().then(loadFiles).catch(() => {});
})();
