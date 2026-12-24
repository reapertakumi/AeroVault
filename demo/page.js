// Runs in the app's pages before the app: downloads and links that a real
// server would answer go through the service worker.
(() => {
  'use strict';
  const BASE = '__BASE__';
  if (!navigator.serviceWorker || !navigator.serviceWorker.controller) { location.replace(BASE + '/' + location.hash); return; }
  async function download(url) {
    const r = await fetch(url);
    if (!r.ok) return;
    const a = document.createElement('a');
    a.download = decodeURIComponent((/filename\*=UTF-8''([^;]+)/.exec(r.headers.get('Content-Disposition') || '') || [])[1] || 'file');
    a.href = URL.createObjectURL(await r.blob());
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 60000);
  }
  // the app's "location.href = …"
  window.demoLocation = {
    set href(url) {
      if (url.startsWith('/api/')) download(url);
      else if (url === '/login' || url === '/') location.href = BASE + '/';
      else location.href = url;
    },
  };
  addEventListener('click', (e) => {
    const a = e.target.closest && e.target.closest('a[href]');
    if (!a) return;
    const url = a.getAttribute('href');
    if (url.startsWith('/api/')) { e.preventDefault(); if (/download=1|\/zip/.test(url)) download(url); else fetch(url).then((r) => r.blob()).then((b) => open(URL.createObjectURL(b))); }
    else if (url === '/' || url === '/login') { e.preventDefault(); location.href = BASE + '/'; }
  }, true);
  addEventListener('DOMContentLoaded', () => {
    const n = document.createElement('div');
    n.className = 'demo-note';
    n.innerHTML = '<span>Demo: nothing is saved</span><a href="https://github.com/reapertakumi/AeroVault" target="_blank" rel="noopener">Get AeroVault</a><button type="button" aria-label="Close">×</button>';
    n.lastChild.onclick = () => n.remove();
    document.body.append(n);
  });
})();
