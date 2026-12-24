// The photo and video editor. Photos are changed right here, on the graphics
// chip, so every slider answers at once; the result is uploaded. Videos are
// cut by the Pi (nothing is encoded again), and captions are drawn here and
// laid over the video there.
window.avStudio = (kit) => {
  'use strict';
  const { el, icon, api, toast, modal, reveal, menuFrom, ext, base, parent, join, q, contentURL, thumbURL, calm } = kit;
  const clamp = (v, a, b) => Math.min(b, Math.max(a, v));
  const nap = (ms) => new Promise((r) => setTimeout(r, ms));

  // ---------- what can be changed ----------
  const LIGHT = [['brightness', 'Brightness'], ['contrast', 'Contrast'], ['exposure', 'Exposure'], ['highlights', 'Highlights'], ['shadows', 'Shadows'], ['whites', 'Whites'], ['blacks', 'Blacks']];
  const COLOR = [['saturation', 'Saturation'], ['vibrance', 'Vibrance'], ['warmth', 'Warmth'], ['tint', 'Tint']];
  const DETAIL = [['sharpness', 'Sharpness', 0], ['fade', 'Fade', 0], ['vignette', 'Vignette']];
  const ADJ = [...LIGHT, ...COLOR, ...DETAIL].map((a) => a[0]);

  // Filters: a colour matrix (rows for red, green, blue) and a curve.
  const LUM = [0.2126, 0.7152, 0.0722];
  const satM = (s) => [0, 1, 2].flatMap((r) => LUM.map((l, c) => l * (1 - s) + (r === c ? s : 0)));
  const gain = (m, r, g, b) => m.map((v, i) => v * [r, g, b][Math.floor(i / 3)]);
  const FILTERS = [
    ['none', 'Original'],
    ['vivid', 'Vivid', satM(1.35), { m: [[0, 0], [0.25, 0.21], [0.75, 0.8], [1, 1]] }],
    ['punch', 'Punch', satM(1.15), { m: [[0, 0], [0.22, 0.13], [0.5, 0.5], [0.78, 0.88], [1, 1]] }],
    ['warm', 'Warm', gain(satM(1.08), 1.07, 1, 0.88), { m: [[0, 0], [0.5, 0.53], [1, 1]] }],
    ['golden', 'Golden', gain(satM(1.1), 1.12, 1.02, 0.78), { m: [[0, 0.02], [0.5, 0.54], [1, 1]] }],
    ['cool', 'Cool', gain(satM(1.02), 0.92, 1, 1.1), { m: [[0, 0], [0.5, 0.51], [1, 1]] }],
    ['teal', 'Teal', satM(1.12), { r: [[0, 0], [0.3, 0.24], [0.7, 0.76], [1, 1]], b: [[0, 0.05], [0.3, 0.35], [0.7, 0.65], [1, 0.95]] }],
    ['film', 'Film', gain(satM(0.88), 1.03, 1, 0.96), { m: [[0, 0.06], [0.25, 0.24], [0.75, 0.79], [1, 0.97]], b: [[0, 0.04], [1, 0.95]] }],
    ['matte', 'Matte', satM(0.8), { m: [[0, 0.12], [0.3, 0.32], [0.75, 0.76], [1, 0.93]] }],
    ['mono', 'Mono', satM(0), {}],
    ['noir', 'Noir', satM(0), { m: [[0, 0], [0.3, 0.16], [0.65, 0.76], [1, 1]] }],
    ['silver', 'Silver', satM(0), { m: [[0, 0.08], [0.5, 0.57], [1, 0.95]] }],
    ['sepia', 'Sepia', [0.42, 0.73, 0.17, 0.35, 0.66, 0.16, 0.27, 0.51, 0.12], { m: [[0, 0.02], [0.5, 0.48], [1, 0.95]] }],
  ];
  const line = () => [[0, 0], [1, 1]];
  const fresh = () => ({ adj: Object.fromEntries(ADJ.map((k) => [k, 0])), filter: 'none', strength: 100, curves: { m: line(), r: line(), g: line(), b: line() }, caps: [] });

  // A smooth curve through the points that never overshoots (monotone cubic).
  function curve(pts) {
    const n = pts.length, d = [], m = [];
    for (let i = 0; i < n - 1; i++) d.push((pts[i + 1][1] - pts[i][1]) / Math.max(1e-6, pts[i + 1][0] - pts[i][0]));
    for (let i = 0; i < n; i++) m.push(i === 0 ? d[0] : i === n - 1 ? d[n - 2] : d[i - 1] * d[i] <= 0 ? 0 : (d[i - 1] + d[i]) / 2);
    for (let i = 0; i < n - 1; i++) {
      if (!d[i]) { m[i] = m[i + 1] = 0; continue; }
      const a = m[i] / d[i], b = m[i + 1] / d[i], s = a * a + b * b;
      if (s > 9) { const t = 3 / Math.sqrt(s); m[i] = t * a * d[i]; m[i + 1] = t * b * d[i]; }
    }
    return (x) => {
      if (x <= pts[0][0]) return clamp(pts[0][1], 0, 1);
      if (x >= pts[n - 1][0]) return clamp(pts[n - 1][1], 0, 1);
      let i = 0;
      while (x > pts[i + 1][0]) i++;
      const h = pts[i + 1][0] - pts[i][0], t = (x - pts[i][0]) / h, t2 = t * t, t3 = t2 * t;
      return clamp((2 * t3 - 3 * t2 + 1) * pts[i][1] + (t3 - 2 * t2 + t) * h * m[i] + (3 * t2 - 2 * t3) * pts[i + 1][1] + (t3 - t2) * h * m[i + 1], 0, 1);
    };
  }
  // the overall curve and the one of each colour, as a table for the shader
  function table(c) {
    const m = curve(c.m || line()), ch = ['r', 'g', 'b'].map((k) => curve(c[k] || line())), out = new Uint8Array(256 * 4);
    for (let i = 0; i < 256; i++) {
      const v = m(i / 255);
      for (let k = 0; k < 3; k++) out[i * 4 + k] = Math.round(ch[k](v) * 255);
      out[i * 4 + 3] = 255;
    }
    return out;
  }

  // ---------- the graphics chip ----------
  const VERT = 'attribute vec2 p; varying vec2 uv; void main() { uv = vec2(p.x * .5 + .5, .5 - p.y * .5); gl_Position = vec4(p, 0., 1.); }';
  const FRAG = `precision highp float;
    varying vec2 uv;
    uniform sampler2D img, lut, flut;
    uniform vec2 px;
    uniform vec4 area;
    uniform vec3 gains;
    uniform mat3 fm;
    uniform float brightness, contrast, exposure, highlights, shadows, whites, blacks, saturation, vibrance, sharpness, fade, vignette, strength;
    const vec3 W = vec3(.2126, .7152, .0722);
    vec3 look(sampler2D t, vec3 c) {
      c = (clamp(c, 0., 1.) * 255. + .5) / 256.;
      return vec3(texture2D(t, vec2(c.r, .5)).r, texture2D(t, vec2(c.g, .5)).g, texture2D(t, vec2(c.b, .5)).b);
    }
    vec3 at(float x, float y) { return texture2D(img, uv + px * vec2(x, y)).rgb; }
    void main() {
      vec4 t = texture2D(img, uv);
      vec3 c = t.rgb;
      if (sharpness > 0.) {
        vec3 soft = (c * 4. + (at(-1., 0.) + at(1., 0.) + at(0., -1.) + at(0., 1.)) * 2. + at(-1., -1.) + at(1., -1.) + at(-1., 1.) + at(1., 1.)) / 16.;
        c = clamp(c + (c - soft) * sharpness * 3., 0., 1.);
      }
      if (exposure != 0. || gains != vec3(1.)) c = pow(pow(c, vec3(2.2)) * exp2(exposure * 2.) * gains, vec3(1. / 2.2));
      if (brightness != 0.) c = pow(max(c, 0.), vec3(exp2(-brightness)));
      c = (c - .5) * (contrast > 0. ? 1. + contrast : 1. + contrast * .7) + .5;
      float L = clamp(dot(c, W), 0., 1.), D = 1. - L;
      float d = shadows * 1.7 * L * D * D * D + highlights * 1.7 * D * L * L * L + whites * .3 * L * L * L + blacks * .3 * D * D * D;
      if (d != 0.) c = mix(c + d, c * (L + d) / max(L, .02), .5);
      c = clamp(c, 0., 1.);
      L = dot(c, W);
      c = mix(vec3(L), c, 1. + saturation);
      if (vibrance != 0.) c = mix(vec3(L), c, 1. + vibrance * (1. - (max(c.r, max(c.g, c.b)) - min(c.r, min(c.g, c.b)))));
      if (strength > 0.) c = mix(c, look(flut, fm * clamp(c, 0., 1.)), strength);
      c = look(lut, c);
      c = mix(c, c * .72 + .16, fade);
      vec2 g = area.xy + uv * area.zw - .5;
      float v = smoothstep(.12, 1., dot(g, g) * 2.) * vignette;
      c = v > 0. ? c * (1. - v * .85) : c + (1. - c) * -v * .7;
      gl_FragColor = vec4(clamp(c, 0., 1.), t.a);
    }`;
  class Engine {
    constructor(canvas) {
      this.c = canvas;
      const gl = this.gl = canvas.getContext('webgl', { alpha: true, premultipliedAlpha: false, antialias: false, preserveDrawingBuffer: true });
      if (!gl) throw new Error('this browser can\u2019t use the graphics chip (WebGL), which the photo editor needs');
      const sh = (type, src) => {
        const s = gl.createShader(type);
        gl.shaderSource(s, src); gl.compileShader(s);
        if (!gl.getShaderParameter(s, gl.COMPILE_STATUS) && !gl.isContextLost()) throw new Error(gl.getShaderInfoLog(s));
        return s;
      };
      const p = gl.createProgram();
      gl.attachShader(p, sh(gl.VERTEX_SHADER, VERT)); gl.attachShader(p, sh(gl.FRAGMENT_SHADER, FRAG));
      gl.linkProgram(p); gl.useProgram(p);
      gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
      gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
      const a = gl.getAttribLocation(p, 'p');
      gl.enableVertexAttribArray(a); gl.vertexAttribPointer(a, 2, gl.FLOAT, false, 0, 0);
      gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, false);
      this.u = new Proxy({}, { get: (o, k) => (k in o ? o[k] : (o[k] = gl.getUniformLocation(p, k))) });
      this.tex = [0, 1, 2].map((i) => {
        const t = gl.createTexture();
        gl.activeTexture(gl.TEXTURE0 + i); gl.bindTexture(gl.TEXTURE_2D, t);
        for (const [k, v] of [[gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE], [gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE], [gl.TEXTURE_MIN_FILTER, gl.LINEAR], [gl.TEXTURE_MAG_FILTER, gl.LINEAR]]) gl.texParameteri(gl.TEXTURE_2D, k, v);
        return t;
      });
      gl.uniform1i(this.u.img, 0); gl.uniform1i(this.u.lut, 1); gl.uniform1i(this.u.flut, 2);
    }
    image(src, w, h) {
      const gl = this.gl;
      this.w = w; this.h = h;
      gl.activeTexture(gl.TEXTURE0);
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, src);
    }
    // look sets everything that does not depend on the picture
    look(s) {
      const gl = this.gl, u = this.u, a = s.adj;
      for (const k of ADJ) if (k !== 'warmth' && k !== 'tint') gl.uniform1f(u[k], a[k] / 100);
      const w = a.warmth / 100, t = a.tint / 100;
      let g = [1 + 0.35 * w, 1 - 0.25 * t, 1 - 0.35 * w];
      const l = g[0] * LUM[0] + g[1] * LUM[1] + g[2] * LUM[2];
      g = w || t ? g.map((v) => v / l) : [1, 1, 1];
      gl.uniform3f(u.gains, ...g);
      const f = FILTERS.find((x) => x[0] === s.filter);
      gl.uniform1f(u.strength, f && f[2] ? s.strength / 100 : 0);
      const lut = (i, c) => { gl.activeTexture(gl.TEXTURE0 + i); gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, 256, 1, 0, gl.RGBA, gl.UNSIGNED_BYTE, table(c)); };
      if (f && f[2]) {
        const m = f[2];
        gl.uniformMatrix3fv(u.fm, false, [m[0], m[3], m[6], m[1], m[4], m[7], m[2], m[5], m[8]]);
        lut(2, f[3]);
      }
      lut(1, s.curves);
    }
    // draw paints the picture w x h big. It may be a part (area) of a bigger one.
    draw(w, h, area = [0, 0, 1, 1], step = 1) {
      const gl = this.gl;
      if (this.c.width !== w || this.c.height !== h) { this.c.width = w; this.c.height = h; }
      gl.viewport(0, 0, w, h);
      gl.uniform2f(this.u.px, step / this.w, step / this.h);
      gl.uniform4f(this.u.area, ...area);
      gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
    }
    free() { const x = this.gl.getExtension('WEBGL_lose_context'); if (x) x.loseContext(); }
  }
  const stepFor = (w, h) => Math.max(1, Math.max(w, h) / 2000); // sharpening looks the same on the big picture

  // ---------- captions ----------
  const FONTS = { sans: 'system-ui, -apple-system, "Segoe UI", Roboto, sans-serif', serif: 'Georgia, "Times New Roman", serif', mono: 'ui-monospace, Menlo, Consolas, monospace', hand: '"Segoe Print", "Bradley Hand", "Comic Sans MS", cursive' };
  const COLORS = ['#ffffff', '#000000', '#ffd84d', '#ff6b6b', '#ff8fc7', '#7ee0a1', '#7cc4ff', '#c5a3ff'];
  const newCap = () => ({ text: 'Your text', x: 0.5, y: 0.84, size: 0.08, color: '#ffffff', style: 'shadow', font: 'sans' });
  // drawCap writes a caption on a picture W x H big and returns the box it takes.
  function drawCap(ctx, c, W, H) {
    const px = Math.max(6, c.size * Math.min(W, H)), lh = px * 1.24, max = W * 0.94;
    ctx.save();
    ctx.font = `700 ${px}px ${FONTS[c.font] || FONTS.sans}`;
    ctx.textAlign = 'center'; ctx.textBaseline = 'middle'; ctx.lineJoin = 'round';
    const lines = [];
    for (const l of String(c.text).split('\n')) {
      let cur = '';
      for (const w of l.split(' ')) {
        const next = cur ? cur + ' ' + w : w;
        if (cur && ctx.measureText(next).width > max) { lines.push(cur); cur = w; } else cur = next;
      }
      lines.push(cur);
    }
    const w = Math.max(...lines.map((l) => ctx.measureText(l).width)), h = lines.length * lh, x = c.x * W, y = c.y * H, pad = px * 0.32;
    if (c.style === 'box') {
      ctx.fillStyle = c.color === '#000000' ? 'rgba(255, 255, 255, .8)' : 'rgba(0, 0, 0, .62)';
      ctx.beginPath();
      const r = px * 0.26, [l, t, ww, hh] = [x - w / 2 - pad, y - h / 2 - pad * 0.5, w + pad * 2, h + pad];
      ctx.moveTo(l + r, t); ctx.arcTo(l + ww, t, l + ww, t + hh, r); ctx.arcTo(l + ww, t + hh, l, t + hh, r); ctx.arcTo(l, t + hh, l, t, r); ctx.arcTo(l, t, l + ww, t, r);
      ctx.fill();
    }
    lines.forEach((l, i) => {
      const ly = y - h / 2 + lh * (i + 0.5);
      if (c.style === 'outline') { ctx.lineWidth = px * 0.17; ctx.strokeStyle = c.color === '#000000' ? '#fff' : '#000'; ctx.strokeText(l, x, ly); }
      if (c.style === 'shadow') { ctx.shadowColor = c.color === '#000000' ? 'rgba(255, 255, 255, .7)' : 'rgba(0, 0, 0, .75)'; ctx.shadowBlur = px * 0.22; ctx.shadowOffsetY = px * 0.04; }
      ctx.fillStyle = c.color;
      ctx.fillText(l, x, ly);
    });
    ctx.restore();
    return { x: x - w / 2 - pad, y: y - h / 2 - pad * 0.6, w: w + pad * 2, h: h + pad * 1.2 };
  }

  // ---------- the page ----------
  let ui = null, mode = '', gen = 0; // gen: which opening this is, so late answers are dropped
  let items = [], at = 0; // photos
  let state = fresh(), past = [], next = [], sel = -1, tab = '', chan = 'm', clean = '';
  let engine = null, pic = null, hist = null, boxes = [];
  const V = { f: null, video: null, info: null, dur: 0, start: 0, end: 0, edge: 1920, frame: 0 };

  const btn = (cls, ic, title, run, label) => el('button', { type: 'button', class: cls, title, 'aria-label': title, onclick: run }, icon(ic), label ? el('span', {}, label) : null);
  function build() {
    if (ui) return;
    ui = {};
    ui.name = el('div', { class: 'st-name' });
    ui.status = el('div', { class: 'muted small' });
    ui.undo = btn('icon-btn', 'undo-2', 'Undo (Ctrl+Z)', undo);
    ui.redo = btn('icon-btn', 'redo-2', 'Redo (Ctrl+Y)', redo);
    ui.eye = btn('icon-btn', 'eye', 'Hold to see the original', null);
    ui.save = btn('btn primary', 'save', 'Save', save, 'Save');
    ui.canvas = el('canvas', { class: 'st-pic' });
    ui.over = el('canvas', { class: 'st-over' });
    ui.fit = el('div', { class: 'st-fit' }, ui.canvas, ui.over);
    ui.busy = el('div', { class: 'st-busy hidden' });
    ui.stage = el('div', { class: 'st-stage' }, ui.fit, ui.busy);
    ui.strip = el('div', { class: 'st-strip hidden' });
    ui.time = el('div', { class: 'st-time hidden' });
    ui.tabs = el('div', { class: 'seg toggle st-tabs' });
    ui.pane = el('div', { class: 'st-pane' });
    ui.root = el('div', { id: 'studio', class: 'hidden', tabindex: '-1' },
      el('div', { class: 'ed-top' }, btn('icon-btn', 'x', 'Close (Esc)', () => close()), el('div', { class: 'ed-title' }, ui.name, ui.status), el('div', { class: 'spacer' }), ui.undo, ui.redo, ui.eye, ui.save),
      el('div', { class: 'st-body' }, el('div', { class: 'st-main' }, ui.stage, ui.strip, ui.time), el('div', { class: 'st-side' }, ui.tabs, ui.pane)));
    document.body.append(ui.root);
    const peekOn = (e) => { e.preventDefault(); ui.eye.setPointerCapture(e.pointerId); ui.eye.classList.add('on'); paint(true); };
    const peekOff = () => { ui.eye.classList.remove('on'); paint(); };
    ui.eye.onpointerdown = peekOn; ui.eye.onpointerup = ui.eye.onpointercancel = peekOff;
    ui.eye.oncontextmenu = (e) => e.preventDefault();
    new ResizeObserver(layout).observe(ui.stage);
    dragCaps();
    document.addEventListener('keydown', keys, true);
  }
  const isOpen = () => !!ui && kit.isOpen(ui.root);
  function show(name) {
    build();
    gen++;
    ui.name.textContent = name;
    ui.status.textContent = '';
    state = fresh(); past = []; next = []; sel = -1; boxes = []; pic = null; hist = null; clean = JSON.stringify(state);
    ui.busy.classList.add('hidden');
    ui.strip.classList.add('hidden'); ui.time.classList.add('hidden');
    ui.canvas.classList.toggle('hidden', mode !== 'photo');
    ui.eye.classList.toggle('hidden', mode !== 'photo');
    ui.fit.classList.remove('ready');
    ui.root.dataset.mode = mode;
    document.documentElement.classList.add('viewing');
    document.body.style.overflow = 'hidden';
    reveal(ui.root, true);
    ui.root.focus({ preventScroll: true });
    marks();
    return gen;
  }
  async function close(now) {
    if (!isOpen()) return;
    if (!now && dirty() && !saving) {
      const mine = gen;
      if (!(await modal({ title: 'Leave without saving?', text: 'Your changes are lost.', ok: 'Leave', danger: true }))) return;
      if (mine !== gen) return;
    }
    if (saving && mode === 'photo') { saving.stop = true; return; }
    gen++;
    saving = null;
    document.documentElement.classList.remove('viewing');
    document.body.style.overflow = '';
    reveal(ui.root, false);
    if (V.video) { V.video.pause(); V.video.removeAttribute('src'); V.video.load(); V.video.remove(); V.video = null; }
    cancelAnimationFrame(V.frame);
    setTimeout(() => { if (!isOpen()) { if (engine) { engine.free(); engine = null; ui.canvas.replaceWith(ui.canvas = el('canvas', { class: 'st-pic' })); } pic = null; ui.pane.replaceChildren(); ui.strip.replaceChildren(); ui.time.replaceChildren(); } }, 260);
  }
  const snap = () => JSON.stringify(mode === 'video' ? { caps: state.caps, start: V.start, end: V.end, edge: V.edge } : state);
  const dirty = () => snap() !== clean;

  // ---------- undo ----------
  let lastSnap = '';
  function commit() {
    const s = snap();
    if (s === lastSnap) return;
    past.push(lastSnap); if (past.length > 100) past.shift();
    next = []; lastSnap = s;
    marks();
  }
  function restore(s) {
    const d = JSON.parse(s);
    if (mode === 'video') { state.caps = d.caps; V.start = d.start; V.end = d.end; V.edge = d.edge; } else state = d;
    lastSnap = s;
    sel = clamp(sel, -1, state.caps.length - 1);
    marks(); pane(); paint(); if (mode === 'video') timeline();
  }
  function undo() { if (past.length) { next.push(lastSnap); restore(past.pop()); } }
  function redo() { if (next.length) { past.push(lastSnap); restore(next.pop()); } }
  function marks() {
    ui.undo.disabled = !past.length; ui.redo.disabled = !next.length;
    ui.save.disabled = !dirty() || !!saving;
  }
  function keys(e) {
    if (!isOpen() || e.defaultPrevented || document.querySelector('dialog[open]')) return;
    const typing = /TEXTAREA/.test(e.target.tagName) || (e.target.tagName === 'INPUT' && e.target.type !== 'range');
    const mod = e.ctrlKey || e.metaKey, k = e.key.toLowerCase();
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); if (typing) e.target.blur(); else close(); return; }
    if (mod && k === 's') { e.preventDefault(); if (!ui.save.disabled) ui.save.click(); return; }
    if (typing) return;
    if (mod && k === 'z') { e.preventDefault(); if (e.shiftKey) redo(); else undo(); } else if (mod && k === 'y') { e.preventDefault(); redo(); }
    else if (e.key === ' ' && mode === 'video' && e.target.tagName !== 'BUTTON') { e.preventDefault(); playPause(); }
    else if ((e.key === 'Delete' || e.key === 'Backspace') && sel >= 0) { e.preventDefault(); dropCap(sel); }
    e.stopPropagation();
  }

  // ---------- drawing ----------
  let W = 0, H = 0, wantPaint = 0, wantRaw = false;
  function layout() {
    const s = mode === 'photo' ? pic && [pic.width, pic.height] : V.video && V.video.videoWidth && [V.video.videoWidth, V.video.videoHeight];
    if (!s || !ui.stage.clientWidth) return;
    const cs = getComputedStyle(ui.stage), mw = ui.stage.clientWidth - 2 * parseFloat(cs.paddingLeft), mh = ui.stage.clientHeight - 2 * parseFloat(cs.paddingTop);
    const k = Math.min(mw / s[0], mh / s[1], mode === 'photo' ? Math.max(1, 480 / Math.max(...s)) : 9);
    W = Math.max(1, Math.round(s[0] * k)); H = Math.max(1, Math.round(s[1] * k));
    ui.fit.style.width = W + 'px'; ui.fit.style.height = H + 'px';
    const d = Math.min(3, devicePixelRatio || 1);
    ui.over.width = Math.round(W * d); ui.over.height = Math.round(H * d);
    paint();
  }
  function paint(raw) {
    wantRaw = !!raw;
    if (wantPaint) return;
    wantPaint = requestAnimationFrame(() => {
      wantPaint = 0;
      if (!isOpen()) return;
      if (mode === 'photo' && engine && pic) {
        engine.look(wantRaw ? fresh() : state);
        engine.draw(pic.width, pic.height, undefined, stepFor(pic.width, pic.height));
      }
      captions(wantRaw);
    });
  }
  const live = (c) => mode !== 'video' || (V.video && V.video.currentTime >= c.from - 0.02 && V.video.currentTime < c.to);
  function captions(none) {
    const c = ui.over, ctx = c.getContext('2d');
    ctx.clearRect(0, 0, c.width, c.height);
    boxes = [];
    if (none) return;
    const d = c.width / W;
    state.caps.forEach((cap, i) => {
      if (!live(cap)) return;
      const b = drawCap(ctx, cap, c.width, c.height);
      boxes.push({ i, ...b });
      if (i !== sel || (mode === 'video' && !V.video.paused)) return;
      ctx.save();
      ctx.strokeStyle = '#fff'; ctx.lineWidth = 1.5 * d; ctx.setLineDash([6 * d, 4 * d]);
      ctx.shadowColor = 'rgba(0, 0, 0, .8)'; ctx.shadowBlur = 3 * d;
      ctx.strokeRect(b.x, b.y, b.w, b.h);
      ctx.restore();
    });
  }
  // a caption is moved by dragging it on the picture
  function dragCaps() {
    let drag = null;
    const pos = (e) => { const r = ui.over.getBoundingClientRect(); return [(e.clientX - r.left) / r.width, (e.clientY - r.top) / r.height]; };
    const hit = (e) => { const [x, y] = pos(e), b = [...boxes].reverse().find((o) => x * ui.over.width >= o.x && x * ui.over.width <= o.x + o.w && y * ui.over.height >= o.y && y * ui.over.height <= o.y + o.h); return b ? b.i : -1; };
    ui.over.onpointerdown = (e) => {
      if (e.button) return;
      const i = hit(e);
      if (i < 0) { if (sel >= 0) { sel = -1; if (tab === 'text') pane(); paint(); } else if (mode === 'video') playPause(); return; }
      e.preventDefault();
      ui.over.setPointerCapture(e.pointerId);
      const [x, y] = pos(e), c = state.caps[i];
      if (mode === 'video') V.video.pause();
      drag = { dx: c.x - x, dy: c.y - y, c };
      if (sel !== i || tab !== 'text') { sel = i; tab = 'text'; tabsOn(); pane(); }
      paint();
    };
    ui.over.onpointermove = (e) => {
      if (!drag) { ui.over.style.cursor = e.pointerType === 'mouse' && hit(e) >= 0 ? 'move' : ''; return; }
      const [x, y] = pos(e), near = (v, t) => (Math.abs(v - t) < 0.012 ? t : v);
      drag.c.x = near(clamp(x + drag.dx, 0, 1), 0.5); drag.c.y = near(clamp(y + drag.dy, 0, 1), 0.5);
      paint();
    };
    ui.over.onpointerup = ui.over.onpointercancel = () => { if (drag) { drag = null; commit(); } };
  }

  // ---------- the panels ----------
  const TABS = { photo: [['filters', 'Filters', 'sparkles'], ['light', 'Light', 'sun'], ['color', 'Colour', 'droplet'], ['curves', 'Curves', 'spline'], ['text', 'Text', 'type']], video: [['trim', 'Trim', 'scissors'], ['text', 'Captions', 'captions']] };
  function setTabs() {
    tab = TABS[mode][0][0];
    ui.tabs.replaceChildren(...TABS[mode].map(([id, label, ic]) => { const b = btn('', ic, label, () => { tab = id; tabsOn(); pane(); }, label); b.dataset.t = id; return b; }));
    tabsOn();
  }
  const tabsOn = () => { for (const b of ui.tabs.children) b.classList.toggle('on', b.dataset.t === tab); };

  // slider: a row with a name, its value and the slider. A double click puts it back.
  function slider(label, min, max, get, set, show = (v) => (v > 0 && min < 0 ? '+' : '') + v, step = 1, reset = 0) {
    const out = el('output', {}), inp = el('input', { type: 'range', min, max, step, 'aria-label': label });
    const fill = () => {
      const v = +inp.value, p = (v - min) / (max - min) * 100, z = min < 0 ? -min / (max - min) * 100 : 0;
      inp.style.setProperty('--a', Math.min(p, z) + '%'); inp.style.setProperty('--b', Math.max(p, z) + '%');
      out.textContent = show(v);
      row.classList.toggle('set', v !== reset);
    };
    const row = el('div', { class: 'st-slide' }, el('div', {}, el('span', {}, label), out), inp);
    inp.value = get();
    inp.oninput = () => {
      if (min < 0 && Math.abs(inp.value) <= 2) inp.value = 0; // stops at the middle
      set(+inp.value); fill(); paint();
    };
    inp.onchange = commit;
    row.ondblclick = () => { inp.value = reset; set(reset); fill(); paint(); commit(); };
    fill();
    return row;
  }
  const adjust = (list) => list.map(([k, label, min = -100]) => slider(label, min, 100, () => state.adj[k], (v) => { state.adj[k] = v; }));
  function pane() {
    const top = ui.pane.dataset.t === tab ? ui.pane.scrollTop : 0;
    ui.pane.dataset.t = tab;
    ui.pane.replaceChildren(...{
      filters: filterPane, light: () => adjust(LIGHT), color: () => [...adjust(COLOR), el('div', { class: 'st-h' }, 'Detail'), ...adjust(DETAIL)], curves: curvePane, text: textPane, trim: trimPane,
    }[tab]());
    ui.pane.scrollTop = top;
  }
  const seg = (list, value, set) => {
    const s = el('div', { class: 'seg toggle' }, ...list.map(([v, label]) => el('button', { type: 'button', class: v === value() ? 'on' : '', onclick: (e) => {
      set(v);
      for (const b of s.children) b.classList.toggle('on', b === e.currentTarget);
    } }, label)));
    return s;
  };

  // ---- filters
  function filterPane() {
    const amount = el('div', { class: state.filter === 'none' ? 'off' : '' }, slider('Strength', 0, 100, () => state.strength, (v) => { state.strength = v; }, (v) => v + '%', 1, 100));
    const grid = el('div', { class: 'st-filters' });
    for (const [id, name] of FILTERS) {
      const c = el('canvas', { width: 132, height: 132 });
      const b = el('button', { type: 'button', class: id === state.filter ? 'on' : '', onclick: () => {
        state.filter = id;
        for (const x of grid.children) x.classList.toggle('on', x === b);
        amount.classList.toggle('off', id === 'none');
        paint(); commit();
      } }, c, el('span', {}, name));
      grid.append(b);
    }
    drawFilters(grid);
    return [grid, amount];
  }
  function drawFilters(grid) {
    if (!pic || !engine) return;
    const k = 132 / Math.min(pic.width, pic.height), w = Math.round(pic.width * k), h = Math.round(pic.height * k);
    const s = fresh();
    FILTERS.forEach(([id], i) => {
      s.filter = id;
      engine.look(s); engine.draw(w, h);
      grid.children[i].firstChild.getContext('2d').drawImage(engine.c, (w - 132) / 2, (h - 132) / 2, 132, 132, 0, 0, 132, 132);
    });
    engine.look(state);
    engine.draw(pic.width, pic.height, undefined, stepFor(pic.width, pic.height));
  }

  // ---- curves
  const CH = { m: ['All', 'var(--text)'], r: ['Red', '#ff6b6b'], g: ['Green', '#56d38a'], b: ['Blue', '#5aa2ff'] };
  function curvePane() {
    const NS = 'http://www.w3.org/2000/svg', S = 256;
    const mk = (t, at) => { const n = document.createElementNS(NS, t); for (const k in at) n.setAttribute(k, at[k]); return n; };
    const svg = mk('svg', { viewBox: `0 0 ${S} ${S}`, class: 'st-curve', role: 'application', 'aria-label': 'Curve: drag the line; double-click a point to remove it' });
    const back = mk('g', {}), others = mk('g', {}), path = mk('path', { class: 'cv' }), dots = mk('g', {});
    if (hist) { const top = Math.max(...hist.slice(2, -2)) || 1; back.append(mk('path', { class: 'hist', d: `M0 ${S}` + hist.map((v, i) => `L${(i / (hist.length - 1) * S).toFixed(1)} ${(S - Math.min(1, v / top) * S * 0.9).toFixed(1)}`).join('') + `L${S} ${S}Z` })); }
    for (let i = 1; i < 4; i++) back.append(mk('path', { class: 'grid', d: `M${i * 64} 0V${S}M0 ${i * 64}H${S}` }));
    back.append(mk('path', { class: 'grid diag', d: `M0 ${S}L${S} 0` }));
    svg.append(back, others, path, dots);
    const trace = (pts) => { const f = curve(pts); let d = ''; for (let i = 0; i <= 64; i++) d += (i ? 'L' : 'M') + i * 4 + ' ' + ((1 - f(i / 64)) * S).toFixed(1); return d; };
    const straight = (p) => p.length === 2 && p[0][0] === 0 && p[0][1] === 0 && p[1][0] === 1 && p[1][1] === 1;
    const draw = () => {
      const pts = state.curves[chan];
      svg.style.setProperty('--c', CH[chan][1]);
      others.replaceChildren(...Object.keys(CH).filter((k) => k !== chan && !straight(state.curves[k])).map((k) => { const p = mk('path', { class: 'other', d: trace(state.curves[k]) }); p.style.stroke = CH[k][1]; return p; }));
      path.setAttribute('d', trace(pts));
      dots.replaceChildren(...pts.map((p, i) => { const c = mk('circle', { cx: p[0] * S, cy: (1 - p[1]) * S, r: 6 }); if (i === held) c.classList.add('on'); return c; }));
    };
    let held = -1, lastDown = 0;
    const pos = (e) => { const r = svg.getBoundingClientRect(); return [clamp((e.clientX - r.left) / r.width, 0, 1), clamp(1 - (e.clientY - r.top) / r.height, 0, 1), r.width]; };
    svg.onpointerdown = (e) => {
      if (e.button) return;
      e.preventDefault();
      const pts = state.curves[chan], [x, y, w] = pos(e), reach = (e.pointerType === 'mouse' ? 14 : 24) / w;
      let best = reach; held = -1;
      pts.forEach((p, i) => { const d = Math.hypot(p[0] - x, p[1] - y); if (d < best) { best = d; held = i; } });
      const twice = Date.now() - lastDown < 350; lastDown = Date.now();
      if (held > 0 && held < pts.length - 1 && twice) { pts.splice(held, 1); held = -1; draw(); paint(); commit(); return; }
      if (held < 0) {
        if (pts.length >= 14 || x < 0.02 || x > 0.98) return;
        held = pts.findIndex((p) => p[0] > x);
        if (held < 1 || pts[held][0] - x < 0.02 || x - pts[held - 1][0] < 0.02) { held = -1; return; }
        pts.splice(held, 0, [x, y]);
      }
      svg.setPointerCapture(e.pointerId);
      draw(); paint();
    };
    svg.onpointermove = (e) => {
      if (held < 0) return;
      const pts = state.curves[chan], [x, y] = pos(e), last = pts.length - 1;
      pts[held] = [held === 0 ? clamp(x, 0, pts[1][0] - 0.02) : held === last ? clamp(x, pts[last - 1][0] + 0.02, 1) : clamp(x, pts[held - 1][0] + 0.02, pts[held + 1][0] - 0.02), y];
      draw(); paint();
    };
    svg.onpointerup = svg.onpointercancel = () => { if (held < 0) return; held = -1; draw(); commit(); };
    draw();
    return [seg(Object.entries(CH).map(([k, v]) => [k, v[0]]), () => chan, (v) => { chan = v; draw(); }), svg,
      el('p', { class: 'muted small' }, 'Drag the line up to brighten those tones, down to darken them. Double-click a point to remove it.'),
      el('div', { class: 'st-row' }, el('button', { type: 'button', class: 'btn small', onclick: () => { state.curves[chan] = line(); draw(); paint(); commit(); } }, 'Reset this curve'),
        el('button', { type: 'button', class: 'btn small', onclick: () => { state.curves = fresh().curves; draw(); paint(); commit(); } }, 'Reset all'))];
  }

  // ---- text and captions
  function addCap() {
    const c = newCap();
    if (mode === 'video') {
      c.size = 0.07;
      c.from = clamp(V.video.currentTime, V.start, Math.max(V.start, V.end - 0.5));
      c.to = Math.min(V.end, c.from + 3);
    } else if (state.caps.length) c.y = 0.16 + (state.caps.length * 0.14) % 0.7;
    state.caps.push(c);
    sel = state.caps.length - 1;
    pane(); paint(); commit(); if (mode === 'video') timeline();
    const t = ui.pane.querySelector('textarea');
    if (t && !matchMedia('(pointer: coarse)').matches) { t.focus(); t.select(); }
  }
  function dropCap(i) { state.caps.splice(i, 1); sel = Math.min(sel, state.caps.length - 1); if (sel === i) sel = -1; pane(); paint(); commit(); if (mode === 'video') timeline(); }
  const clock = (t) => { const s = Math.max(0, Math.round(t * 10) / 10); return Math.floor(s / 60) + ':' + (s % 60).toFixed(1).padStart(4, '0'); };
  const pickCap = (i) => {
    sel = i;
    const c = state.caps[i];
    if (mode === 'video' && c && !live(c)) seek(c.from);
    pane(); paint(); if (mode === 'video') timeline();
  };
  function textPane() {
    const out = [el('button', { type: 'button', class: 'btn', onclick: addCap }, icon('plus'), mode === 'video' ? 'Add a caption here' : 'Add text')];
    if (!state.caps.length) out.push(el('p', { class: 'muted small' }, mode === 'video' ? 'Go to where the caption should start and add it. Drag it on the picture to move it.' : 'Drag the text on the picture to move it.'));
    state.caps.forEach((c, i) => {
      const head = el('div', { class: 'st-cap' + (i === sel ? ' on' : '') },
        el('button', { type: 'button', class: 'st-cap-name', onclick: () => pickCap(i === sel ? -1 : i) }, el('span', {}, c.text.trim() || '(empty)'), c.to ? el('small', { class: 'muted' }, `${clock(c.from - V.start)} – ${clock(c.to - V.start)}`) : null),
        btn('icon-btn', 'trash-2', 'Remove', () => dropCap(i)));
      out.push(head);
      if (i !== sel) return;
      const area = el('textarea', { rows: 2, maxlength: 500, 'aria-label': 'Text' });
      area.value = c.text;
      area.oninput = () => { c.text = area.value; head.querySelector('span').textContent = c.text.trim() || '(empty)'; paint(); if (mode === 'video') timeline(); };
      area.onchange = commit;
      const colors = el('div', { class: 'swatches' }, ...COLORS.map((v) => {
        const b = el('button', { type: 'button', class: 'swatch' + (v === c.color ? ' on' : ''), title: v, onclick: () => { c.color = v; for (const x of colors.children) x.classList.toggle('on', x === b); paint(); commit(); } });
        b.style.setProperty('--c', v);
        return b;
      }));
      const box = el('div', { class: 'st-cap-edit' }, area,
        slider('Size', 2, 30, () => Math.round(c.size * 100), (v) => { c.size = v / 100; }, (v) => String(v), 1, mode === 'video' ? 7 : 8), colors,
        seg([['shadow', 'Shadow'], ['outline', 'Outline'], ['box', 'Box'], ['plain', 'Plain']], () => c.style, (v) => { c.style = v; paint(); commit(); }),
        seg([['sans', 'Sans'], ['serif', 'Serif'], ['mono', 'Mono'], ['hand', 'Hand']], () => c.font, (v) => { c.font = v; paint(); commit(); }));
      if (mode === 'video') {
        const set = (k) => () => {
          const t = V.video.currentTime;
          if (k === 'from') { c.from = t; if (c.to < t + 0.3) c.to = Math.min(V.end, t + 3); } else { c.to = t; if (c.from > t - 0.3) c.from = Math.max(V.start, t - 3); }
          pane(); paint(); timeline(); commit();
        };
        box.append(el('div', { class: 'st-row' }, el('button', { type: 'button', class: 'btn small', onclick: set('from') }, 'Starts here'), el('button', { type: 'button', class: 'btn small', onclick: set('to') }, 'Ends here')));
      }
      out.push(box);
    });
    if (mode === 'video' && state.caps.length) {
      if (Math.max(V.info.full.w, V.info.full.h) > 1920) {
        out.push(el('div', { class: 'st-h' }, 'Quality'), seg([[1920, '1080p'], [0, `Full (${V.info.full.w} × ${V.info.full.h})`]], () => V.edge, (v) => { V.edge = v; commit(); }));
      }
      out.push(el('p', { class: 'muted small' }, 'Captions are drawn into the picture, so the Pi has to encode the video again. That takes a while for long videos.'));
    }
    return out;
  }

  // ---------- photos ----------
  const JPEG = ['jpg', 'jpeg'];
  const outType = (f) => (JPEG.includes(ext(f.name)) ? 'image/jpeg' : ext(f.name) === 'png' ? 'image/png' : ext(f.name) === 'webp' ? 'image/webp' : '');
  async function photos(list) {
    mode = 'photo';
    items = list; at = 0;
    const g = show(list.length === 1 ? list[0].name : `${list.length} photos`);
    lastSnap = clean = snap();
    setTabs(); pane();
    if (list.length > 1) {
      ui.status.textContent = 'Changes go to all of them';
      ui.strip.classList.remove('hidden');
      ui.strip.replaceChildren(...list.map((f, i) => {
        const b = el('button', { type: 'button', title: f.name, class: i ? '' : 'on', onclick: () => { if (at !== i) { at = i; for (const x of ui.strip.children) x.classList.toggle('on', x === b); load(gen); } } });
        if (outType(f)) b.append(el('img', { alt: '', loading: 'lazy', src: thumbURL(f.path, f.mtime) })); else b.append(icon('image'));
        return b;
      }));
    }
    await load(g);
  }
  // A 2048 px copy is enough to work on, and there at once. The original is
  // only fetched for saving.
  async function load(g) {
    const f = items[at], busy = setTimeout(() => g === gen && at === items.indexOf(f) && busyBox('Loading…'), 250);
    try {
      let b = null;
      if (JPEG.includes(ext(f.name))) {
        const r = await fetch(thumbURL(f.path, f.mtime, true));
        if (r.ok) b = await createImageBitmap(await r.blob()).catch(() => null);
      }
      if (!b) {
        const r = await fetch(contentURL(f.path), { cache: 'no-store' });
        if (!r.ok) throw new Error('it could not be loaded');
        const full = await decode(await r.blob(), f), k = Math.min(1, 2048 / Math.max(full.width, full.height));
        b = k < 1 ? await createImageBitmap(full, { resizeWidth: Math.max(1, Math.round(full.width * k)), resizeHeight: Math.max(1, Math.round(full.height * k)), resizeQuality: 'high' }) : full;
      }
      if (g !== gen || items[at] !== f) return;
      if (!engine || engine.gl.isContextLost()) engine = new Engine(ui.canvas);
      pic = b;
      engine.image(b, b.width, b.height);
      hist = histogram(b);
      ui.busy.classList.add('hidden');
      ui.fit.classList.add('ready');
      layout();
      if (tab === 'filters' || tab === 'curves') pane();
    } catch (e) {
      if (g !== gen) return;
      toast(`${f.name}: ${e.message}`, true);
      if (items.length === 1) close(true); else busyBox('This one can\u2019t be shown');
    } finally { clearTimeout(busy); }
  }
  async function decode(blob, f) {
    try { return await createImageBitmap(blob); } catch {
      throw new Error(/^hei[cf]$/.test(ext(f.name)) ? 'this browser can\u2019t read HEIC photos. Safari can' : 'this browser can\u2019t read this picture');
    }
  }
  function histogram(b) {
    const c = el('canvas', { width: 96, height: 96 }), x = c.getContext('2d', { willReadFrequently: true });
    x.drawImage(b, 0, 0, 96, 96);
    const d = x.getImageData(0, 0, 96, 96).data, h = new Array(64).fill(0);
    for (let i = 0; i < d.length; i += 4) h[Math.min(63, (d[i] * LUM[0] + d[i + 1] * LUM[1] + d[i + 2] * LUM[2]) >> 2)]++;
    return h.map((v, i) => (v * 2 + (h[i - 1] || 0) + (h[i + 1] || 0)) / 4);
  }
  function busyBox(text, more) {
    const bar = el('i');
    ui.busy.replaceChildren(el('div', {}, el('div', { class: 'st-busy-t' }, text), more ? el('div', { class: 'meter' }, bar) : el('div', { class: 'spinner' }), ...(more || [])));
    ui.busy.classList.remove('hidden');
    return { text: (t) => { ui.busy.querySelector('.st-busy-t').textContent = t; }, bar: (p) => { bar.style.width = Math.round(p * 100) + '%'; } };
  }

  // full makes the finished picture from the original, piece by piece: a big
  // photo does not fit on the graphics chip at once.
  async function full(eng, bmp, s, type) {
    const ios = /iP(hone|ad|od)/.test(navigator.userAgent) || (/Mac/.test(navigator.platform) && navigator.maxTouchPoints > 1);
    const k = Math.min(1, Math.sqrt((ios ? 16.7e6 : 260e6) / (bmp.width * bmp.height)), 16000 / Math.max(bmp.width, bmp.height));
    const src = k < 1 ? await createImageBitmap(bmp, { resizeWidth: Math.floor(bmp.width * k), resizeHeight: Math.floor(bmp.height * k), resizeQuality: 'high' }) : bmp;
    const w = src.width, h = src.height, step = stepFor(w, h), pad = Math.ceil(step) + 2, T = 2048 - 2 * pad;
    const out = el('canvas', { width: w, height: h }), ctx = out.getContext('2d');
    if (!ctx) throw new Error('not enough memory for this picture');
    eng.look(s);
    for (let y = 0; y < h; y += T) {
      for (let x = 0; x < w; x += T) {
        const x0 = Math.max(0, x - pad), y0 = Math.max(0, y - pad), x1 = Math.min(w, x + T + pad), y1 = Math.min(h, y + T + pad), tw = x1 - x0, th = y1 - y0;
        const part = await createImageBitmap(src, x0, y0, tw, th);
        eng.image(part, tw, th);
        eng.draw(tw, th, [x0 / w, y0 / h, tw / w, th / h], step);
        if (eng.gl.isContextLost()) throw new Error('the graphics chip gave up on this picture');
        const cw = Math.min(T, w - x), ch = Math.min(T, h - y);
        ctx.drawImage(eng.c, x - x0, y - y0, cw, ch, x, y, cw, ch);
        part.close();
      }
    }
    for (const c of s.caps) drawCap(ctx, c, w, h);
    const blob = await new Promise((r) => out.toBlob(r, type, 0.93));
    out.width = out.height = 0;
    if (!blob) throw new Error('not enough memory for this picture');
    return blob;
  }

  // keepExif carries over what the camera wrote (date, place, camera). The
  // picture is already turned the right way up, and the small preview in there
  // would show the old picture, so those two are changed.
  async function keepExif(orig, blob) {
    const a = new Uint8Array(await orig.slice(0, 256 << 10).arrayBuffer());
    if (a[0] !== 0xff || a[1] !== 0xd8) return blob;
    for (let i = 2; i + 10 < a.length && a[i] === 0xff && a[i + 1] !== 0xda;) {
      const size = (a[i + 2] << 8) | a[i + 3], end = i + 2 + size;
      if (size < 2) return blob;
      if (a[i + 1] !== 0xe1 || String.fromCharCode(...a.subarray(i + 4, i + 10)) !== 'Exif\0\0') { i = end; continue; }
      if (end > a.length) return blob;
      const seg = a.slice(i, end), v = new DataView(seg.buffer, 10), le = v.byteLength > 8 && v.getUint16(0) === 0x4949;
      try {
        const ifd = v.getUint32(4, le), n = v.getUint16(ifd, le);
        for (let k = 0; k < n; k++) if (v.getUint16(ifd + 2 + k * 12, le) === 0x0112) v.setUint16(ifd + 10 + k * 12, 1, le);
        v.setUint32(ifd + 2 + n * 12, 0, le);
      } catch { return blob; }
      return new Blob([blob.slice(0, 2), seg, blob.slice(2)], { type: 'image/jpeg' });
    }
    return blob;
  }

  let saving = null;
  async function savePhotos(over) {
    const s = JSON.parse(JSON.stringify(state)), job = saving = { stop: false }, g = gen, total = items.length;
    s.caps = s.caps.filter((c) => c.text.trim());
    marks();
    const box = busyBox('Saving…', [el('button', { type: 'button', class: 'btn', onclick: () => { job.stop = true; } }, 'Stop')]);
    const done = [], bad = [];
    let eng = null;
    try {
      eng = new Engine(el('canvas'));
      for (const [i, f] of items.entries()) {
        if (job.stop) break;
        if (total > 1) box.text(`Saving ${i + 1} of ${total}`);
        box.bar(i / total);
        await nap(0);
        try {
          const r = await fetch(contentURL(f.path), { cache: 'no-store' });
          if (!r.ok) throw new Error('it could not be loaded');
          const orig = await r.blob(), type = outType(f) || 'image/jpeg';
          const bmp = await decode(orig, f);
          let blob = await full(eng, bmp, s, type);
          bmp.close();
          if (blob.type !== type) throw new Error('this browser can\u2019t write that kind of picture');
          if (type === 'image/jpeg' && JPEG.includes(ext(f.name))) blob = await keepExif(orig, blob);
          // the date stays, but for a second: the browser has to notice the new picture
          const day = Date.parse(r.headers.get('Last-Modified') || '') || Date.now();
          done.push(await upload(f, blob, over && outType(f), day, r.headers.get('X-AV-Version') || ''));
        } catch (e) { bad.push(`${f.name}: ${e.message}`); }
        box.bar((i + 1) / total);
      }
    } catch (e) { bad.push(e.message); }
    if (eng) eng.free();
    saving = null;
    if (g === gen) {
      ui.busy.classList.add('hidden');
      if (done.length && !bad.length && !job.stop) { clean = snap(); close(true); } else marks();
    }
    for (const m of bad.slice(0, 3)) toast(m, true);
    if (done.length) {
      toast(over ? (done.length === 1 ? `Saved ${base(done[0])}. The old one is under Versions.` : `Saved ${done.length} photos. The old ones are under Versions.`)
        : done.length === 1 ? `Saved as ${base(done[0])}` : `Saved ${done.length} copies next to the originals`);
      kit.done(done);
    } else if (job.stop) toast('Stopped. Nothing was saved.');
  }
  async function upload(f, blob, over, day, version) {
    const put = async (path, extra) => {
      const r = await fetch('/api/files/content?path=' + q(path) + extra, { method: 'PUT', headers: { 'X-AV': '1' }, body: blob });
      if (r.ok || r.status === 409) return r.status;
      let m = r.statusText;
      try { m = (await r.json()).error || m; } catch { /* no text */ }
      throw new Error(m);
    };
    if (over) { await put(f.path, `&overwrite=1&mtime=${day + 1000}` + (version ? '&ifVersion=' + q(version) : '')); return f.path; }
    const name = base(f.path), dot = name.lastIndexOf('.'), stem = dot > 0 ? name.slice(0, dot) : name, e = outType(f) ? name.slice(dot) : '.jpg';
    for (let i = 1; i < 500; i++) {
      const p = join(parent(f.path), `${stem} (edited${i > 1 ? ' ' + i : ''})${e}`);
      if (await put(p, `&mtime=${day}`) !== 409) return p;
    }
    throw new Error('no free name for the copy');
  }

  // ---------- videos ----------
  async function video(f) {
    mode = 'video';
    V.f = f; V.info = null; V.start = 0; V.end = 0; V.edge = 1920; V.dur = 0;
    const g = show(f.name), alive = () => g === gen;
    ui.tabs.replaceChildren(); ui.pane.replaceChildren();
    const box = busyBox('Loading…');
    try {
      V.info = await api('GET', '/api/video?path=' + q(f.path));
      if (!alive()) return;
      let v = await open(contentURL(f.path));
      if (!alive()) return;
      if (!v) { // HEVC and such: work on a copy; the original is what is cut
        const b = busyBox('Making a copy this browser can show…', []);
        const url = await kit.playable(f, (st) => { b.text(st.state === 'waiting' ? 'Waiting for another video to finish…' : `Making a copy this browser can show… ${Math.round(st.progress * 100)}%`); b.bar(st.progress); }, alive);
        if (!url || !alive()) return;
        v = await open(url);
        if (!alive()) return;
        if (!v) throw new Error('this browser can\u2019t show it');
      }
      box.text('');
      ui.busy.classList.add('hidden');
      V.video = v;
      V.dur = Number.isFinite(v.duration) && v.duration ? v.duration : V.info.info.duration;
      V.end = V.dur;
      ui.fit.prepend(v);
      ui.fit.classList.add('ready');
      lastSnap = clean = snap();
      for (const ev of ['play', 'pause', 'seeked']) v.addEventListener(ev, tick);
      buildTime(); setTabs(); pane(); layout(); timeline(); marks();
      strip(g, v.currentSrc);
    } catch (e) {
      if (!alive()) return;
      toast(`${f.name}: ${e.message}`, true);
      close(true);
    }
  }
  // open resolves to a video that shows a picture, or null.
  function open(src) {
    return new Promise((ok) => {
      const v = el('video', { class: 'st-pic', playsinline: true, preload: 'auto' });
      const end = (r) => { clearTimeout(t); v.onerror = v.onloadeddata = null; if (!r) { v.removeAttribute('src'); v.load(); } ok(r); };
      const t = setTimeout(() => end(v.videoWidth ? v : null), 20000);
      v.onerror = () => end(null);
      v.onloadeddata = () => end(v.videoWidth ? v : null);
      v.src = src;
    });
  }
  function playPause() {
    const v = V.video;
    if (!v) return;
    if (!v.paused) return v.pause();
    if (v.currentTime >= V.end - 0.05 || v.currentTime < V.start - 0.05) v.currentTime = V.start;
    v.play().catch(() => {});
  }
  let seekTo = null;
  function seek(t) { // one at a time: a slow video is not flooded
    const v = V.video;
    if (!v) return;
    seekTo = clamp(t, 0, Math.max(0, V.dur - 0.05));
    if (v.seeking) return;
    v.currentTime = seekTo; seekTo = null;
  }
  function tick() {
    const v = V.video;
    if (!v || !isOpen()) return;
    if (seekTo != null && !v.seeking) { v.currentTime = seekTo; seekTo = null; }
    if (!v.paused && v.currentTime >= V.end) { v.pause(); v.currentTime = V.end; }
    T.play.replaceChildren(icon(v.paused ? 'play' : 'pause'));
    head(); captions();
    cancelAnimationFrame(V.frame);
    if (!v.paused) V.frame = requestAnimationFrame(tick);
  }

  // ---- the timeline
  let T = {};
  const pct = (t) => clamp(t / V.dur, 0, 1) * 100 + '%';
  function buildTime() {
    T = { play: btn('icon-btn', 'play', 'Play (Space)', playPause), now: el('span', { class: 'st-now' }), frames: el('canvas', { width: 1200, height: 56 }), shadeA: el('i', { class: 'shade a' }), shadeB: el('i', { class: 'shade b' }),
      a: el('b', { class: 'grip a', tabindex: '0', role: 'slider', 'aria-label': 'Start' }), b: el('b', { class: 'grip b', tabindex: '0', role: 'slider', 'aria-label': 'End' }), head: el('i', { class: 'head' }), caps: el('div', { class: 'st-lane' }) };
    T.track = el('div', { class: 'st-track' }, T.frames, T.shadeA, T.shadeB, T.a, T.b, T.head);
    ui.time.replaceChildren(el('div', { class: 'st-row' }, T.play, T.now), T.track, T.caps);
    ui.time.classList.remove('hidden');
    const when = (e) => { const r = T.track.getBoundingClientRect(); return clamp((e.clientX - r.left) / r.width, 0, 1) * V.dur; };
    let held = '';
    const move = (t) => {
      if (held === 'a') { V.start = clamp(t, 0, V.end - 0.2); seek(V.start); }
      else if (held === 'b') { V.end = clamp(t, V.start + 0.2, V.dur); seek(V.end); }
      else seek(t);
      timeline(); if (tab === 'trim') pane();
    };
    T.track.onpointerdown = (e) => {
      if (e.button) return;
      e.preventDefault();
      V.video.pause();
      const r = T.track.getBoundingClientRect(), x = e.clientX - r.left, reach = e.pointerType === 'mouse' ? 12 : 24;
      const da = Math.abs(x - V.start / V.dur * r.width), db = Math.abs(x - V.end / V.dur * r.width);
      held = da < reach && da <= db ? 'a' : db < reach ? 'b' : 'head';
      T.track.setPointerCapture(e.pointerId);
      if (held === 'head') move(when(e));
    };
    T.track.onpointermove = (e) => { if (held) move(when(e)); };
    T.track.onpointerup = T.track.onpointercancel = () => { if (held && held !== 'head') commit(); held = ''; };
    for (const k of ['a', 'b']) {
      T[k].onkeydown = (e) => {
        const d = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
        if (!d) return;
        e.preventDefault();
        held = k; move((k === 'a' ? V.start : V.end) + d * (e.shiftKey ? 1 : 0.1)); held = ''; commit();
      };
    }
  }
  function head() {
    if (!T.head) return;
    const t = V.video.currentTime;
    T.head.style.transform = `translateX(${(clamp(t / V.dur, 0, 1) * T.track.clientWidth).toFixed(1)}px)`;
    T.now.textContent = `${clock(Math.max(0, t - V.start))} / ${clock(V.end - V.start)}`;
  }
  function timeline() {
    if (!T.track || !V.video) return;
    T.shadeA.style.width = pct(V.start); T.shadeB.style.left = pct(V.end);
    T.a.style.left = pct(V.start); T.b.style.left = pct(V.end);
    for (const [n, v] of [[T.a, V.start], [T.b, V.end]]) { n.setAttribute('aria-valuenow', v.toFixed(1)); n.setAttribute('aria-valuemax', V.dur.toFixed(1)); n.setAttribute('aria-valuetext', clock(v)); }
    T.caps.replaceChildren(...state.caps.map((c, i) => capBar(c, i)));
    T.caps.classList.toggle('hidden', !state.caps.length);
    head();
  }
  // a caption on the timeline: drag it, or its ends
  function capBar(c, i) {
    const b = el('div', { class: 'st-bar' + (i === sel ? ' on' : ''), title: c.text }, el('span', {}, c.text));
    const place = () => { b.style.left = pct(c.from); b.style.width = pct(c.to - c.from); };
    place();
    let d = null;
    b.onpointerdown = (e) => {
      if (e.button) return;
      e.preventDefault();
      const r = b.getBoundingClientRect(), x = e.clientX - r.left, end = Math.min(12, r.width / 3);
      d = { x: e.clientX, from: c.from, to: c.to, how: x < end ? 'from' : x > r.width - end ? 'to' : 'all', moved: false };
      b.setPointerCapture(e.pointerId);
    };
    b.onpointermove = (e) => {
      if (!d) return;
      const t = (e.clientX - d.x) / T.track.clientWidth * V.dur;
      if (!d.moved && Math.abs(e.clientX - d.x) < 3) return;
      d.moved = true;
      if (d.how === 'from') c.from = clamp(d.from + t, 0, c.to - 0.2);
      else if (d.how === 'to') c.to = clamp(d.to + t, c.from + 0.2, V.dur);
      else { const len = d.to - d.from; c.from = clamp(d.from + t, 0, V.dur - len); c.to = c.from + len; }
      place(); captions();
    };
    b.onpointerup = b.onpointercancel = () => {
      if (!d) return;
      const moved = d.moved; d = null;
      sel = i; tab = 'text'; tabsOn();
      if (moved) commit();
      pickCap(i);
    };
    return b;
  }
  // pictures along the timeline, taken from the video one after the other
  async function strip(g, src) {
    const v = el('video', { muted: true, playsinline: true, preload: 'auto' }), ctx = T.frames.getContext('2d'), n = 12, w = T.frames.width / n, h = T.frames.height;
    v.muted = true;
    const wait = (ev) => new Promise((ok) => { const t = setTimeout(ok, 6000); v.addEventListener(ev, () => { clearTimeout(t); ok(); }, { once: true }); });
    v.src = src;
    await wait('loadeddata');
    for (let i = 0; i < n && g === gen && v.videoWidth; i++) {
      v.currentTime = V.dur * (i + 0.5) / n;
      await wait('seeked');
      if (g !== gen) break;
      const k = Math.max(w / v.videoWidth, h / v.videoHeight), sw = w / k, sh = h / k;
      ctx.drawImage(v, (v.videoWidth - sw) / 2, (v.videoHeight - sh) / 2, sw, sh, i * w, 0, w, h);
    }
    v.removeAttribute('src'); v.load();
  }
  function trimPane() {
    const here = (k) => () => {
      const t = V.video.currentTime;
      if (k === 'a') V.start = clamp(t, 0, V.end - 0.2); else V.end = clamp(t, V.start + 0.2, V.dur);
      timeline(); pane(); commit();
    };
    const fact = (label, v) => el('div', { class: 'st-fact' }, el('span', { class: 'muted' }, label), el('b', {}, v));
    return [fact('Starts at', clock(V.start)), fact('Ends at', clock(V.end)), fact('Length', clock(V.end - V.start)),
      el('div', { class: 'st-row' }, el('button', { type: 'button', class: 'btn small', onclick: here('a') }, 'Start here'), el('button', { type: 'button', class: 'btn small', onclick: here('b') }, 'End here'),
        el('button', { type: 'button', class: 'btn small', onclick: () => { V.start = 0; V.end = V.dur; timeline(); pane(); commit(); } }, 'Whole video')),
      el('p', { class: 'muted small' }, 'Drag the two handles under the video. A trim without captions keeps the exact quality and takes only a moment.')];
  }

  async function saveVideo(over) {
    const f = V.f, g = gen, size = V.edge ? V.info.small : V.info.full, caps = [];
    const list = state.caps.filter((c) => c.text.trim() && c.to > V.start && c.from < V.end);
    if (!list.length && V.start < 0.05 && V.end > V.dur - 0.05) return toast('Nothing to save: the captions are outside the part you keep', true);
    V.video.pause();
    const c = el('canvas', { width: size.w, height: size.h }), ctx = c.getContext('2d');
    for (const cap of list) {
      ctx.clearRect(0, 0, c.width, c.height);
      const b = drawCap(ctx, cap, c.width, c.height), m = Math.ceil(cap.size * Math.min(size.w, size.h) * 0.4);
      const x = clamp(Math.floor(b.x) - m, 0, size.w - 2), y = clamp(Math.floor(b.y) - m, 0, size.h - 2), w = Math.min(size.w - x, Math.ceil(b.w) + 2 * m), h = Math.min(size.h - y, Math.ceil(b.h) + 2 * m);
      const part = el('canvas', { width: w, height: h });
      part.getContext('2d').drawImage(c, x, y, w, h, 0, 0, w, h);
      caps.push({ png: part.toDataURL('image/png').split(',')[1], x, y, from: cap.from, to: cap.to });
    }
    const end = V.end > V.dur - 0.05 ? 0 : V.end;
    let st;
    saving = {}; marks();
    try { st = await api('POST', '/api/video/edit', { path: f.path, start: V.start, end, edge: V.edge, overwrite: over, captions: caps }); }
    catch (e) { saving = null; marks(); return toast(e.message, true); }
    const id = st.id;
    let box = null, stopped = false;
    if (g === gen) {
      box = busyBox('Saving…', [el('div', { class: 'st-row' },
        el('button', { type: 'button', class: 'btn', onclick: () => { stopped = true; api('DELETE', '/api/video/jobs/' + id).catch(() => {}); } }, 'Stop'),
        el('button', { type: 'button', class: 'btn', onclick: () => { clean = snap(); close(true); toast('The Pi goes on in the background. You are told when it is done.'); } }, 'Go on in the background'))]);
    }
    for (let fails = 0; ;) {
      await nap(caps.length ? 900 : 350);
      try { st = await api('GET', '/api/video/jobs/' + id); fails = 0; } catch (e) { if (++fails > 20) { st = { state: 'failed', error: e.message }; } else continue; }
      if (box && g === gen) { box.text(st.state === 'waiting' ? 'Waiting for another video to finish…' : `Saving… ${Math.round(st.progress * 100)}%`); box.bar(st.progress); }
      if (st.state === 'done' || st.state === 'failed') break;
    }
    if (g === gen) saving = null;
    if (st.state === 'failed') {
      if (g === gen) { ui.busy.classList.add('hidden'); marks(); }
      return stopped ? toast('Stopped. Nothing was saved.') : toast(`${f.name}: ${st.error}`, true);
    }
    if (g === gen) { clean = snap(); close(true); }
    toast(over ? `Saved ${f.name}. The old one is under Versions.` : `Saved as ${base(st.result.path)}`);
    kit.done([st.result.path]);
  }

  // ---------- saving ----------
  async function save() {
    const vid = mode === 'video', n = vid ? 1 : items.length;
    const can = vid ? ['mp4', 'm4v', 'mov'].includes(ext(V.f.name)) : items.every((f) => outType(f));
    const go = vid ? saveVideo : savePhotos;
    menuFrom(ui.save, [
      { icon: 'copy', label: n > 1 ? `Save ${n} copies` : 'Save as a copy', run: () => go(false) },
      can && { icon: 'save', label: n > 1 ? `Overwrite the ${n} originals` : 'Overwrite the original', run: async () => {
        const kept = await kit.retention();
        if (!kept && !(await modal({ title: 'Overwrite for good?', text: 'You turned Versions off, so the old ' + (n > 1 ? 'photos are' : vid ? 'video is' : 'photo is') + ' gone afterwards.', ok: 'Overwrite', danger: true }))) return;
        if (n > 1 && kept && !(await modal({ title: `Overwrite ${n} photos?`, text: 'The old ones stay available under Versions.', ok: 'Overwrite' }))) return;
        go(true);
      } },
    ]);
  }

  return { photos, video, close, isOpen };
};
