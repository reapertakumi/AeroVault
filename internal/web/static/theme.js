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

  // ---- Adapt: a dark palette in the colours of the picture at the top ----
  // Worked out here from a small copy of the picture and kept in localStorage,
  // so the next page has it before it paints.
  var ADAPT = ['--bg', '--side-bg', '--surface', '--surface-2', '--surface-3', '--line', '--line-2', '--text', '--muted', '--faint', '--glass', '--accent'];
  var adapted = load('av.adapt'), busy = null;
  function wallURL() {
    return brand.wallpaper ? '/branding/wall?v=' + (+brand.updated || 0) : '/assets/wall.jpg';
  }
  // OKLab: equal steps look equal, so the words stay readable in every colour
  function toLab(r8, g8, b8) {
    var c = [r8, g8, b8].map(function (v) { v /= 255; return v <= .04045 ? v / 12.92 : Math.pow((v + .055) / 1.055, 2.4); });
    var l = Math.cbrt(.4122214708 * c[0] + .5363325363 * c[1] + .0514459929 * c[2]);
    var m = Math.cbrt(.2119034982 * c[0] + .6806995451 * c[1] + .1073969566 * c[2]);
    var s = Math.cbrt(.0883024619 * c[0] + .2817188376 * c[1] + .6299787005 * c[2]);
    return [.2104542553 * l + .793617785 * m - .0040720468 * s, 1.9779984951 * l - 2.428592205 * m + .4505937099 * s, .0259040371 * l + .7827717662 * m - .808675766 * s];
  }
  function toHex(L, C, h) {
    for (;;) { // less colour until the screen can show it
      var a = C * Math.cos(h), b = C * Math.sin(h);
      var l = Math.pow(L + .3963377774 * a + .2158037573 * b, 3), m = Math.pow(L - .1055613458 * a - .0638541728 * b, 3), s = Math.pow(L - .0894841775 * a - 1.291485548 * b, 3);
      var c = [4.0767416621 * l - 3.3077115913 * m + .2309699292 * s, -1.2684380046 * l + 2.6097574011 * m - .3413193965 * s, -.0041960863 * l - .7034186147 * m + 1.707614701 * s];
      if (C < .004 || c.every(function (v) { return v > -.001 && v < 1.001; })) break;
      C *= .9;
    }
    return '#' + c.map(function (v) {
      v = Math.min(1, Math.max(0, v));
      v = v <= .0031308 ? v * 12.92 : 1.055 * Math.pow(v, 1 / 2.4) - .055;
      return ('0' + Math.round(v * 255).toString(16)).slice(-2);
    }).join('');
  }
  function palette(px) {
    // sort the pixels by hue; the page takes the hue that covers most of the
    // picture, the accent the most colourful one
    var bins = [], n = px.length / 4, all = 0;
    for (var i = 0; i < 24; i++) bins.push([0, 0, 0, 0]); // a, b, how much, how vivid
    for (i = 0; i < px.length; i += 4) {
      var c = toLab(px[i], px[i + 1], px[i + 2]), C = Math.hypot(c[1], c[2]);
      var k = bins[Math.floor((Math.atan2(c[2], c[1]) / Math.PI + 1) * 12) % 24];
      k[0] += c[1]; k[1] += c[2]; k[2] += C; k[3] += C * C * C; all += C;
    }
    function top(f) { // neighbours count too: a hue can sit on the border of two
      var best = 0, at = 0;
      bins.forEach(function (_, i) {
        var v = bins[(i + 23) % 24][f] / 2 + bins[i][f] + bins[(i + 1) % 24][f] / 2;
        if (v > best) { best = v; at = i; }
      });
      return Math.atan2(bins[at][1], bins[at][0]);
    }
    var mean = all / n, h = top(2), ah = top(3);
    var t = Math.min(.045, mean * .75), ac = mean < .008 ? .02 : Math.min(.13, .07 + mean * .6);
    var bg = toHex(.175, t * .75, h);
    return {
      '--bg': bg, '--side-bg': toHex(.145, t * .65, h), '--surface': toHex(.212, t * .85, h), '--surface-2': toHex(.245, t, h), '--surface-3': toHex(.315, t * 1.2, h),
      '--line': toHex(.265, t, h), '--line-2': toHex(.35, t * 1.2, h), '--text': toHex(.95, Math.min(.012, t), h), '--muted': toHex(.735, Math.min(.035, t), h), '--faint': toHex(.57, Math.min(.04, t), h),
      '--glass': bg + 'e0', '--accent': toHex(.81, ac, ah),
    };
  }
  /** Promise of the colours for the picture shown now. */
  function adapt() {
    var url = wallURL();
    if (adapted.url === url && adapted.vars) return Promise.resolve(adapted.vars);
    if (busy && busy.url === url) return busy.job;
    var img = new Image();
    img.src = url;
    var job = img.decode().then(function () {
      var c = document.createElement('canvas'), x = c.getContext('2d', { willReadFrequently: true });
      c.width = 64; c.height = 40;
      x.drawImage(img, 0, 0, 64, 40);
      var vars = palette(x.getImageData(0, 0, 64, 40).data);
      if (url === wallURL()) { adapted = { url: url, vars: vars }; save('av.adapt', adapted); }
      return vars;
    });
    busy = { url: url, job: job };
    job.catch(function () { busy = null; }); // try again next time
    return job;
  }
  function wearAdapt(on) {
    // the last colours stay until those of a new picture are ready
    var v = on && adapted.vars;
    ADAPT.forEach(function (k) { if (v && v[k]) r.style.setProperty(k, v[k]); else r.style.removeProperty(k); });
    if (on && adapted.url !== wallURL()) {
      adapt().then(function () {
        if (adapted.url === wallURL()) { apply(window.avTheme.prefs); document.dispatchEvent(new CustomEvent('avadapt')); }
      }).catch(function () { /* no picture: Midnight */ });
    }
  }

  function apply(p) {
    p = p || {};
    var t = p.theme || '';
    wearAdapt(t === 'adapt');
    // light for Light and Sepia, or System on a device set to light
    var light = LIGHT[t] || (t === 'system' && matchMedia('(prefers-color-scheme: light)').matches);
    attr('data-theme', light ? 'light' : '');
    attr('data-palette', PALETTES[t] ? t : '');
    attr('data-density', pick(p.density, ['compact', 'comfy']));
    attr('data-text', pick(p.text, ['small', 'large']));
    attr('data-corners', pick(p.corners, ['square', 'round']));
    r.classList.toggle('no-wall', p.wall === 'off');
    if (/^#[0-9a-fA-F]{6}$/.test(p.accent || '')) r.style.setProperty('--accent', p.accent);
    else if (t !== 'adapt') r.style.removeProperty('--accent');
    // dark letters on a light accent, white ones on a deep accent
    var a = getComputedStyle(r).getPropertyValue('--accent').trim().match(/^#(..)(..)(..)$/);
    var lum = a ? [1, 2, 3].reduce(function (n, i) { return n + Math.pow(parseInt(a[i], 16) / 255, 2.2) * [0, .2126, .7152, .0722][i]; }, 0) : 1;
    r.style.setProperty('--on-accent', lum > .3 ? '#0b1626' : '#fff');
    var m = document.querySelector('meta[name=theme-color]');
    var cs = getComputedStyle(r), bg = cs.getPropertyValue('--bg').trim() || (light ? '#f5f6f8' : '#0b111b');
    if (m) m.content = bg;
    // the Android app paints the bars above and below the page
    var app = window.AeroVaultApp;
    if (app && app.setBars) app.setBars(bg, cs.getPropertyValue('--side-bg').trim() || bg, light);
  }
  function load(k) { try { return JSON.parse(localStorage.getItem(k) || '{}') || {}; } catch (e) { return {}; } }
  function save(k, v) { try { localStorage.setItem(k, JSON.stringify(v)); } catch (e) { /* storage blocked */ } }
  var brand = load('av.brand');
  var prefs = load('av.prefs');
  apply(prefs);
  matchMedia('(prefers-color-scheme: light)').addEventListener('change', function () { apply(window.avTheme.prefs); });

  // ---- the server's name, logo and wallpaper ----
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
    if (window.avTheme.prefs.theme === 'adapt') apply(window.avTheme.prefs);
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
    adapt: adapt,
    /** The server's name: AeroVault unless the admin gave it another. */
    name: function () { return brand.name || 'AeroVault'; },
    apply: function (p) {
      window.avTheme.prefs = p;
      save('av.prefs', p);
      apply(p);
    },
  };
})();
