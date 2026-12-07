// Small Markdown renderer (CommonMark basics + GitHub tables, task lists and
// strikethrough). It builds DOM nodes, never HTML strings, so nothing in a
// note can run script. window.avMarkdown.render(text, opts) -> DocumentFragment
//   opts.url(href, isImage) -> resolved URL or '' to drop it
//   opts.onTask(line, checked) -> called when a task box is clicked; without
//     it the boxes are read-only
(() => {
  const h = (tag, attrs, ...kids) => {
    const e = document.createElement(tag);
    for (const k in attrs || {}) if (attrs[k] != null && attrs[k] !== false) e.setAttribute(k, attrs[k] === true ? '' : attrs[k]);
    for (const c of kids) if (c != null) e.append(c);
    return e;
  };

  const RE = {
    fence: /^ {0,3}(`{3,}|~{3,})\s*([^`\s]*)/,
    heading: /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$/,
    hr: /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/,
    quote: /^ {0,3}> ?/,
    item: /^( {0,12})([-*+]|\d{1,9}[.)])(?:[ \t]+|$)(.*)$/,
    tableSep: /^ *\|? *:?-+:? *(?:\| *:?-+:? *)*\|? *$/,
    setext1: /^ {0,3}=+[ \t]*$/,
    setext2: /^ {0,3}-+[ \t]*$/,
    blank: /^\s*$/,
  };

  function startsBlock(t) {
    return RE.fence.test(t) || RE.heading.test(t) || RE.hr.test(t) || RE.quote.test(t) || RE.item.test(t);
  }

  function splitRow(t) {
    t = t.trim().replace(/^\|/, '').replace(/(?<!\\)\|$/, '');
    const cells = [];
    let cur = '';
    for (let i = 0; i < t.length; i++) {
      if (t[i] === '\\' && t[i + 1] === '|') { cur += '|'; i++; } else if (t[i] === '|') { cells.push(cur.trim()); cur = ''; } else cur += t[i];
    }
    cells.push(cur.trim());
    return cells;
  }

  // lines: [{t: text, n: source line number}]
  function blocks(lines, opts, out) {
    let i = 0;
    while (i < lines.length) {
      const { t } = lines[i];
      if (RE.blank.test(t)) { i++; continue; }
      let m;
      if ((m = RE.fence.exec(t))) {
        const fence = m[1];
        const body = [];
        i++;
        while (i < lines.length && !new RegExp('^ {0,3}' + fence[0] + '{' + fence.length + ',}\\s*$').test(lines[i].t)) body.push(lines[i++].t);
        i++;
        const code = h('code', m[2] ? { class: 'lang-' + m[2].replace(/[^\w+-]/g, '') } : {}, body.join('\n'));
        out.append(h('pre', {}, code));
        continue;
      }
      if ((m = RE.heading.exec(t))) {
        out.append(inline(h('h' + m[1].length), m[2] || '', opts));
        i++;
        continue;
      }
      if (RE.hr.test(t)) { out.append(h('hr')); i++; continue; }
      if (RE.quote.test(t)) {
        const inner = [];
        while (i < lines.length && !RE.blank.test(lines[i].t) && (RE.quote.test(lines[i].t) || !startsBlock(lines[i].t))) {
          inner.push({ t: lines[i].t.replace(RE.quote, ''), n: lines[i].n });
          i++;
        }
        const q = h('blockquote');
        blocks(inner, opts, q);
        out.append(q);
        continue;
      }
      if (RE.item.test(t)) { i = list(lines, i, opts, out); continue; }
      if (t.includes('|') && i + 1 < lines.length && RE.tableSep.test(lines[i + 1].t) && lines[i + 1].t.includes('-')) {
        const head = splitRow(t);
        const align = splitRow(lines[i + 1].t).map((c) => (c.startsWith(':') && c.endsWith(':') ? 'center' : c.endsWith(':') ? 'right' : c.startsWith(':') ? 'left' : ''));
        const cell = (tag, text, k) => { const c = inline(h(tag), text, opts); if (align[k]) c.classList.add('al-' + align[k]); return c; };
        const table = h('table', {}, h('thead', {}, h('tr', {}, ...head.map((c, k) => cell('th', c, k)))));
        const body = h('tbody');
        i += 2;
        while (i < lines.length && !RE.blank.test(lines[i].t) && lines[i].t.includes('|')) {
          const cells = splitRow(lines[i].t);
          body.append(h('tr', {}, ...head.map((_, k) => cell('td', cells[k] || '', k))));
          i++;
        }
        table.append(body);
        out.append(h('div', { class: 'md-table' }, table));
        continue;
      }
      // paragraph (or setext heading)
      const para = [];
      while (i < lines.length && !RE.blank.test(lines[i].t)) {
        if (para.length && RE.setext1.test(lines[i].t)) { out.append(inline(h('h1'), para.join('\n'), opts)); para.length = 0; i++; break; }
        if (para.length && RE.setext2.test(lines[i].t)) { out.append(inline(h('h2'), para.join('\n'), opts)); para.length = 0; i++; break; }
        if (para.length && startsBlock(lines[i].t)) break;
        para.push(lines[i].t.replace(/^ {0,3}/, ''));
        i++;
      }
      if (para.length) out.append(inline(h('p'), para.join('\n'), opts));
    }
    return out;
  }

  function list(lines, i, opts, out) {
    const first = RE.item.exec(lines[i].t);
    const indent = first[1].length;
    const ordered = /\d/.test(first[2]);
    const el = ordered ? h('ol') : h('ul');
    if (ordered && parseInt(first[2], 10) !== 1) el.setAttribute('start', parseInt(first[2], 10));
    let loose = false;
    let gapBefore = false; // a blank line ended the previous item
    while (i < lines.length) {
      const m = RE.item.exec(lines[i].t);
      if (!m || m[1].length !== indent || /\d/.test(m[2]) !== ordered) break;
      if (gapBefore) loose = true;
      const contentIndent = indent + m[2].length + 1;
      const startLine = lines[i].n;
      const body = [{ t: m[3], n: startLine }];
      i++;
      let blank = false;
      while (i < lines.length) {
        const t = lines[i].t;
        if (RE.blank.test(t)) { blank = true; body.push({ t: '', n: lines[i].n }); i++; continue; }
        const lead = t.length - t.trimStart().length;
        const sub = RE.item.exec(t);
        if (lead >= contentIndent || (sub && sub[1].length > indent)) {
          body.push({ t: t.slice(Math.min(lead, contentIndent)), n: lines[i].n });
          blank = false;
          i++;
          continue;
        }
        if (!blank && !startsBlock(t)) { body.push({ t: t.trim(), n: lines[i].n }); i++; continue; } // lazy continuation
        break;
      }
      gapBefore = false;
      while (body.length && body[body.length - 1].t === '') { body.pop(); gapBefore = true; }
      const li = h('li');
      const task = /^\[([ xX])\](?:[ \t]+|$)/.exec(body[0].t);
      if (task) {
        body[0] = { t: body[0].t.slice(task[0].length), n: startLine };
        const box = h('input', { type: 'checkbox', checked: task[1] !== ' ', disabled: !opts.onTask });
        if (opts.onTask) box.addEventListener('change', () => opts.onTask(startLine, box.checked));
        li.classList.add('task');
        li.append(box);
      }
      const inner = blocks(body, opts, document.createDocumentFragment());
      li.append(inner);
      el.append(li);
      // a blank line inside the item, between its paragraphs, makes it loose
      if (body.some((b, k) => b.t === '' && k + 1 < body.length && !/^\s/.test(body[k + 1].t) && !RE.item.test(body[k + 1].t))) loose = true;
    }
    if (!loose) for (const li of el.children) for (const p of [...li.children]) if (p.tagName === 'P') p.replaceWith(...p.childNodes);
    out.append(el);
    return i;
  }

  const SAFE = /^(https?:|mailto:|#|\/|\.{0,2}\/|[^:]*$)/i;

  // inline parses emphasis, code, links and images in s into parent.
  function inline(parent, s, opts) {
    let text = '';
    const flush = () => { if (text) { parent.append(text); text = ''; } };
    let i = 0;
    while (i < s.length) {
      const c = s[i];
      const rest = s.slice(i);
      let m;
      if (c === '\\' && i + 1 < s.length && /[!-/:-@[-`{-~]/.test(s[i + 1])) { text += s[i + 1]; i += 2; continue; }
      if (c === '\\' && s[i + 1] === '\n') { flush(); parent.append(h('br')); i += 2; continue; }
      if (c === ' ' && (m = /^ {2,}\n/.exec(rest))) { flush(); parent.append(h('br')); i += m[0].length; continue; }
      if (c === '`' && (m = /^(`+)([\s\S]*?[^`])\1(?!`)/.exec(rest))) {
        flush();
        parent.append(h('code', {}, m[2].replace(/^ (.*) $/, '$1')));
        i += m[0].length;
        continue;
      }
      if ((c === '!' || c === '[') && (m = /^(!?)\[((?:\\.|[^\]\\])*)\]\(\s*<?([^)\s>]*)>?(?:\s+"([^"]*)")?\s*\)/.exec(rest))) {
        const isImg = m[1] === '!';
        const href = SAFE.test(m[3]) && opts.url ? opts.url(m[3], isImg) : SAFE.test(m[3]) ? m[3] : '';
        flush();
        if (isImg && href) parent.append(h('img', { src: href, alt: m[2], title: m[4] || null, loading: 'lazy' }));
        else if (href) {
          const ext = /^https?:|^mailto:/i.test(href) || !href.startsWith('#');
          parent.append(inline(h('a', { href, title: m[4] || null, target: ext ? '_blank' : null, rel: ext ? 'noopener noreferrer' : null }), isImg ? m[2] || href : m[2], opts));
        } else parent.append(m[2]);
        i += m[0].length;
        continue;
      }
      if ((c === '<' && (m = /^<((?:https?:\/\/|mailto:)[^>\s]+)>/i.exec(rest))) ||
          ((c === 'h' || c === 'w') && /[\s(]|^$/.test(s[i - 1] || '') && (m = /^((?:https?:\/\/|www\.)[^\s<]+[^\s<.,:;"')\]!?*_~])/.exec(rest)))) {
        flush();
        const href = m[1].startsWith('www.') ? 'https://' + m[1] : m[1];
        parent.append(h('a', { href, target: '_blank', rel: 'noopener noreferrer' }, m[1]));
        i += m[0].length;
        continue;
      }
      if (c === '~' && (m = /^~~(?=\S)([\s\S]*?\S)~~/.exec(rest))) { flush(); parent.append(inline(h('del'), m[1], opts)); i += m[0].length; continue; }
      if ((c === '*' || c === '_') && (c === '*' || !/[\p{L}\p{N}]/u.test(s[i - 1] || ''))) {
        const d = c === '*' ? '\\*' : '_';
        const tail = c === '_' ? '(?![\\p{L}\\p{N}])' : '';
        if ((m = new RegExp(`^${d}${d}${d}(?=\\S)([\\s\\S]*?\\S)${d}${d}${d}${tail}`, 'u').exec(rest))) {
          flush(); parent.append(h('strong', {}, inline(h('em'), m[1], opts))); i += m[0].length; continue;
        }
        if ((m = new RegExp(`^${d}${d}(?=\\S)([\\s\\S]*?\\S)${d}${d}${tail}`, 'u').exec(rest))) {
          flush(); parent.append(inline(h('strong'), m[1], opts)); i += m[0].length; continue;
        }
        if ((m = new RegExp(`^${d}(?=[^\\s${d}])([\\s\\S]*?[^\\s${d}])${d}${tail}`, 'u').exec(rest))) {
          flush(); parent.append(inline(h('em'), m[1], opts)); i += m[0].length; continue;
        }
      }
      text += c;
      i++;
    }
    flush();
    return parent;
  }

  function render(src, opts = {}) {
    const lines = String(src).replace(/\r\n?/g, '\n').replace(/\t/g, '    ').split('\n').map((t, n) => ({ t, n }));
    return blocks(lines, opts, document.createDocumentFragment());
  }

  window.avMarkdown = { render };
})();
