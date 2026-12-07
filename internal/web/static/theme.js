// Applies the saved theme and accent colour before the page paints, so there is no flash.
// The settings are stored on the account (PUT /api/me/prefs) and cached here in localStorage.
(function () {
  var r = document.documentElement;
  function apply(p) {
    p = p || {};
    // dark unless the user picked Light, or System on a device set to light
    var light = p.theme === 'light' || (p.theme === 'system' && matchMedia('(prefers-color-scheme: light)').matches);
    if (light) r.dataset.theme = 'light'; else delete r.dataset.theme;
    if (/^#[0-9a-fA-F]{6}$/.test(p.accent || '')) r.style.setProperty('--accent', p.accent);
    else r.style.removeProperty('--accent');
    var m = document.querySelector('meta[name=theme-color]');
    if (m) m.content = light ? '#f5f6f8' : '#0f1115';
  }
  var prefs = {};
  try { prefs = JSON.parse(localStorage.getItem('av.prefs') || '{}'); } catch (e) { /* storage blocked */ }
  apply(prefs);
  matchMedia('(prefers-color-scheme: light)').addEventListener('change', function () { apply(window.avTheme.prefs); });
  window.avTheme = {
    prefs: prefs,
    apply: function (p) {
      window.avTheme.prefs = p;
      try { localStorage.setItem('av.prefs', JSON.stringify(p)); } catch (e) { /* ignore */ }
      apply(p);
    },
  };
})();
