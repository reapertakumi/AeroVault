#!/usr/bin/env node
// Builds internal/web/static/icons.svg, one SVG sprite with every icon the UI uses.
//
//   npm pack lucide-static material-icon-theme   (in a scratch dir, then untar both)
//   node scripts/build-icons.mjs <lucide-static/package> <material-icon-theme/package>
//
// UI icons:   Lucide (ISC), drawn with a thin 1.5 stroke  -> <use href="#i-name">
// File icons: Material Icon Theme (MIT), full colour      -> <use href="#m-name">
import { readFileSync, writeFileSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const [lucide, material] = process.argv.slice(2);
if (!lucide || !material) {
  console.error('usage: build-icons.mjs <lucide-static pkg dir> <material-icon-theme pkg dir>');
  process.exit(1);
}

const LUCIDE = [
  'pencil', 'download', 'trash-2', 'upload', 'folder-plus', 'search', 'layout-grid', 'list',
  'images', 'hard-drive', 'users', 'archive', 'server', 'log-out', 'key-round', 'x',
  'chevron-left', 'chevron-right', 'ellipsis-vertical', 'check', 'copy', 'play', 'house',
  'arrow-down-up', 'cloud', 'refresh-cw', 'info', 'folder-input', 'plus', 'shield-check',
  'film', 'cloud-upload', 'menu', 'monitor', 'smartphone', 'terminal', 'external-link',
  'settings', 'sun', 'moon', 'sun-moon', 'rotate-ccw', 'undo-2', 'palette', 'trash', 'ban',
  'history', 'chart-pie', 'cpu', 'thermometer', 'memory-stick', 'activity', 'clock', 'files', 'eye',
  'zap', 'triangle-alert', 'circle-check', 'shield-alert', 'gauge', 'sliders-horizontal', 'file-search',
  'wifi', 'router', 'calendar', 'ruler', 'arrow-up', 'arrow-down',
  'save', 'bold', 'italic', 'heading', 'list-ordered', 'list-checks', 'link', 'quote', 'square-code',
  'columns-2', 'file-plus', 'sparkles', 'star-off', 'fingerprint', 'square-pen', 'strikethrough', 'minus', 'table',
  // folder icons the user can pick ("Color & icon…")
  'image', 'music', 'file-text', 'code', 'briefcase', 'heart', 'star', 'book-open', 'gamepad-2',
  'camera', 'graduation-cap', 'plane', 'wallet', 'lock', 'package', 'car', 'dumbbell',
  'utensils', 'gift', 'globe',
  'folder', 'share-2', 'bell', 'inbox', 'map-pin', 'map', 'book-image', 'text-cursor-input', 'tag', 'wand', 'type',
  'square', 'rows-3',
  // photo and video editors
  'scissors', 'captions', 'spline', 'contrast', 'droplet', 'redo-2', 'image-minus', 'pause', 'image-plus',
];

const MATERIAL = [
  'file', 'folder', 'folder-open', 'folder-images', 'folder-video', 'folder-audio', 'folder-docs',
  'folder-download', 'folder-desktop', 'folder-backup', 'folder-archive', 'folder-shared',
  'folder-src', 'image', 'video', 'audio', 'pdf', 'zip', 'document', 'word', 'table',
  'powerpoint', 'javascript', 'python', 'go', 'html', 'css', 'json', 'markdown', 'console',
  'database', 'font', 'lock', 'key', 'exe', 'svg', 'log', 'xml', 'yaml', 'settings', 'android',
  'disc', '3d',
];

// The stock folder is grey; recolour it so plain folders read well on a dark UI.
const RECOLOR = { folder: ['#90a4ae', '#5c9dff'], 'folder-open': ['#90a4ae', '#5c9dff'] };

function inner(svg) {
  return svg
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/^[\s\S]*?<svg[^>]*>/, '')
    .replace(/<\/svg>\s*$/, '')
    .replace(/\s*\n\s*/g, '')
    .replace(/ id="(folder|motive)"/g, "").trim();
}
const viewBox = (svg) => (svg.match(/viewBox="([^"]+)"/) || [, '0 0 24 24'])[1];

let out = '<svg xmlns="http://www.w3.org/2000/svg">\n';
out += '<!-- UI icons: Lucide (https://lucide.dev), ISC License. File icons: Material Icon Theme (https://github.com/material-extensions/vscode-material-icon-theme), MIT License. See THIRD_PARTY_LICENSES.md -->\n';
for (const n of LUCIDE) {
  const svg = readFileSync(join(lucide, 'icons', n + '.svg'), 'utf8');
  out += `<symbol id="i-${n}" viewBox="${viewBox(svg)}" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">${inner(svg)}</symbol>\n`;
}
for (const n of MATERIAL) {
  let svg = readFileSync(join(material, 'icons', n + '.svg'), 'utf8');
  if (RECOLOR[n]) svg = svg.replaceAll(RECOLOR[n][0], RECOLOR[n][1]);
  // keep a root fill="none": some icons have a full-size background path that must stay invisible
  const fill = /<svg[^>]*\sfill="none"/.test(svg) ? ' fill="none"' : '';
  out += `<symbol id="m-${n}" viewBox="${viewBox(svg)}"${fill}>${inner(svg)}</symbol>\n`;
}
// A plain folder filled with currentColor, for folders the user gave a colour.
{
  const svg = readFileSync(join(material, 'icons', 'folder.svg'), 'utf8').replace(/fill="#[0-9a-fA-F]+"/g, 'fill="currentColor"');
  out += `<symbol id="m-folder-tint" viewBox="${viewBox(svg)}">${inner(svg)}</symbol>\n`;
}
out += '</svg>\n';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
writeFileSync(join(root, 'internal/web/static/icons.svg'), out);
console.log(`icons.svg: ${LUCIDE.length} UI + ${MATERIAL.length} file icons, ${out.length} bytes`);
