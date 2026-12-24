// Applies the saved look (theme, accent colour, spacing, text size, corners)
// and the server's own name, logo and wallpaper before the page paints, so
// nothing flashes. The look is stored on the account (PUT /api/me/prefs) and
// cached here in localStorage; the branding comes from /api/branding.
(function () {
  var r = document.documentElement;
  var LIGHT = { light: 1, sepia: 1 };
  var PALETTES = { black: 1, nord: 1, forest: 1, sepia: 1, contrast: 1 };
  function pick(v, ok) { return ok.indexOf(v) >= 0 ? v : ''; }
  function attr(name, v) { if (v) r.setAttribute(name, v); else r.removeAttribute(name); }
  function apply(p) {
    p = p || {};
    var t = p.theme || '';
    // light for Light and Sepia, or System on a device set to light
    var light = LIGHT[t] || (t === 'system' && matchMedia('(prefers-color-scheme: light)').matches);
    attr('data-theme', light ? 'light' : '');
    attr('data-palette', PALETTES[t] ? t : '');
    attr('data-density', pick(p.density, ['compact', 'comfy']));
    attr('data-text', pick(p.text, ['small', 'large']));
    attr('data-corners', pick(p.corners, ['square', 'round']));
    r.classList.toggle('no-wall', p.wall === 'off');
    if (/^#[0-9a-fA-F]{6}$/.test(p.accent || '')) r.style.setProperty('--accent', p.accent);
    else r.style.removeProperty('--accent');
    // dark letters on a light accent, white ones on a deep accent
    var a = getComputedStyle(r).getPropertyValue('--accent').trim().match(/^#(..)(..)(..)$/);
    var lum = a ? [1, 2, 3].reduce(function (n, i) { return n + Math.pow(parseInt(a[i], 16) / 255, 2.2) * [0, .2126, .7152, .0722][i]; }, 0) : 1;
    r.style.setProperty('--on-accent', lum > .3 ? '#0b1626' : '#fff');
    var m = document.querySelector('meta[name=theme-color]');
    if (m) m.content = getComputedStyle(r).getPropertyValue('--bg').trim() || (light ? '#f5f6f8' : '#0b111b');
  }
  function load(k) { try { return JSON.parse(localStorage.getItem(k) || '{}') || {}; } catch (e) { return {}; } }
  function save(k, v) { try { localStorage.setItem(k, JSON.stringify(v)); } catch (e) { /* storage blocked */ } }
  var prefs = load('av.prefs');
  apply(prefs);
  matchMedia('(prefers-color-scheme: light)').addEventListener('change', function () { apply(window.avTheme.prefs); });

  // ---- the server's name, logo and wallpaper ----
  var brand = load('av.brand');
  function wall(b) {
    if (b.wallpaper) r.style.setProperty('--wall', 'url("/branding/wall?v=' + (+b.updated || 0) + '")');
    else r.style.removeProperty('--wall'); // app.css has the mountain
    r.classList.toggle('own-wall', !!b.wallpaper);
  }
  function brandDOM(b) {
    var name = b.name || '';
    document.querySelectorAll('[data-brand]').forEach(function (el) {
      if (!el._orig) el._orig = Array.prototype.map.call(el.childNodes, function (n) { return n.cloneNode(true); });
      el.replaceChildren();
      if (b.logo) {
        var img = document.createElement('img');
        img.className = 'brand-logo'; img.alt = ''; img.src = '/branding/logo?v=' + (+b.updated || 0);
        el.append(img);
      }
      if (name) {
        var s = document.createElement('span');
        s.className = 'brand-name'; s.textContent = name;
        el.append(s);
      } else {
        el._orig.forEach(function (n) { el.append(n.cloneNode(true)); });
      }
    });
    // the title says "<page> · <name>": swap the name in place
    var was = r._shownName || 'AeroVault', now = name || 'AeroVault';
    if (was !== now) document.title = document.title.split(was).join(now);
    r._shownName = now;
    var icon = document.querySelector('link[rel=icon]');
    if (icon) {
      if (!icon._orig) icon._orig = icon.href;
      icon.href = b.logo ? '/branding/logo?v=' + (+b.updated || 0) : icon._orig;
    }
  }
  wall(brand);
  function setBrand(b) {
    brand = b || {};
    window.avTheme.brand = brand;
    save('av.brand', brand);
    wall(brand);
    if (document.readyState !== 'loading') brandDOM(brand);
    document.dispatchEvent(new CustomEvent('avbrand', { detail: brand }));
  }
  document.addEventListener('DOMContentLoaded', function () {
    brandDOM(brand);
    fetch('/api/branding', { credentials: 'same-origin' }).then(function (x) { return x.ok ? x.json() : null; })
      .then(function (b) { if (b && JSON.stringify(b) !== JSON.stringify(brand)) setBrand(b); }).catch(function () { /* offline */ });
  });

  window.avTheme = {
    prefs: prefs,
    brand: brand,
    setBrand: setBrand,
    /** The server's name: AeroVault unless the admin gave it another. */
    name: function () { return brand.name || 'AeroVault'; },
    apply: function (p) {
      window.avTheme.prefs = p;
      save('av.prefs', p);
      apply(p);
    },
  };
})();
