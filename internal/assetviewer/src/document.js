// Word, slides, OpenDocument, rich text, e-books and Apple documents. The
// layout is close to the original, not identical.
import { unzipSync, strFromU8 } from 'fflate';
import { renderAsync } from 'docx-preview';
import { t, progress, ready, fetchBuffer, element, button } from './shell.js';

export async function show(ctx) {
  const buffer = await fetchBuffer(ctx.url);
  progress(1, t('parsing'));
  const page = element('div', 'paper-scroll');
  ctx.stage.append(page);
  switch (ctx.ext) {
    case 'docx':
    case 'docm':
    case 'dotx':
      await renderAsync(buffer, page, undefined, { inWrapper: true, ignoreLastRenderedPageBreak: false });
      break;
    case 'pptx':
    case 'pptm':
    case 'ppsx':
      slides(page, unzip(buffer));
      break;
    case 'odt':
    case 'ott':
    case 'odp':
      openDocument(page, unzip(buffer));
      break;
    case 'rtf':
      sheet(page).append(element('pre', 'prose', richText(new TextDecoder('latin1').decode(buffer))));
      break;
    case 'epub':
      book(page, unzip(buffer));
      break;
    case 'pages':
    case 'key':
      page.remove();
      return showPreviewPicture(ctx, buffer);
    default:
      throw new Error(t('unsupported'));
  }
  safeLinks(page);
  ready();
}

// Apple's documents carry a picture of their first page.
export async function showPreviewPicture(ctx, buffer) {
  const files = unzip(buffer);
  const name = ['preview.jpg', 'QuickLook/Preview.jpg', 'QuickLook/Thumbnail.jpg', 'preview-web.jpg'].find((n) => files[n]);
  if (!name) throw new Error(t('noThumbnail'));
  const img = element('img', 'preview');
  img.src = URL.createObjectURL(new Blob([files[name]], { type: 'image/jpeg' }));
  const page = element('div', 'paper-scroll');
  page.append(img);
  ctx.stage.append(page);
  ready();
}

function unzip(buffer) {
  return unzipSync(new Uint8Array(buffer));
}

function xml(files, name) {
  return files[name] ? new DOMParser().parseFromString(strFromU8(files[name]), 'application/xml') : null;
}

const all = (node, name) => [...node.getElementsByTagName(name)];
const sheet = (page) => {
  const el = element('article', 'paper');
  page.append(el);
  return el;
};

// Only web and in-page links stay: a document must not run anything.
function safeLinks(root) {
  for (const link of root.querySelectorAll('a[href]')) {
    if (!/^(https?:|mailto:|#)/i.test(link.getAttribute('href'))) link.removeAttribute('href');
  }
}

function relations(files, part) {
  const slash = part.lastIndexOf('/');
  const dir = part.slice(0, slash + 1);
  const rels = xml(files, `${dir}_rels/${part.slice(slash + 1)}.rels`);
  const out = {};
  for (const rel of rels ? all(rels, 'Relationship') : []) {
    out[rel.getAttribute('Id')] = {
      type: rel.getAttribute('Type').split('/').pop(),
      target: new URL(rel.getAttribute('Target'), `zip:///${dir}`).pathname.slice(1),
    };
  }
  return out;
}

const imageTypes = { png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', gif: 'image/gif', svg: 'image/svg+xml', webp: 'image/webp', bmp: 'image/bmp' };

function picture(files, name) {
  const type = imageTypes[name.split('.').pop().toLowerCase()];
  return files[name] && type ? URL.createObjectURL(new Blob([files[name]], { type })) : '';
}

// Where a shape sits, or nothing when its layout decides.
function frame(shape) {
  const off = all(shape, 'a:off')[0];
  const ext = all(shape, 'a:ext').find((e) => e.hasAttribute('cx'));
  if (!off || !ext) return null;
  return [off.getAttribute('x'), off.getAttribute('y'), ext.getAttribute('cx'), ext.getAttribute('cy')].map(Number);
}

function placeholder(shape) {
  const ph = all(shape, 'p:ph')[0];
  return ph ? `${ph.getAttribute('type') || 'body'}:${ph.getAttribute('idx') || ''}` : '';
}

function slides(page, files) {
  const main = xml(files, 'ppt/presentation.xml');
  if (!main) throw new Error(t('unsupported'));
  const size = all(main, 'p:sldSz')[0];
  const width = Number(size.getAttribute('cx'));
  const height = Number(size.getAttribute('cy'));
  const rels = relations(files, 'ppt/presentation.xml');
  const names = all(main, 'p:sldId').map((s) => rels[s.getAttribute('r:id')].target);
  // Lengths are in EMUs; text sizes follow the slide's width.
  const percent = (value, whole) => `${(value / whole) * 100}%`;
  const points = (value) => `${(value * 12700 * 100) / width}cqw`;

  names.forEach((name, index) => {
    const slide = element('section', 'slide');
    slide.style.aspectRatio = `${width} / ${height}`;
    page.append(element('div', 'caption', `${index + 1} / ${names.length}`), slide);
    const own = relations(files, name);
    const layoutName = Object.values(own).find((r) => r.type === 'slideLayout')?.target;
    const layout = layoutName ? xml(files, layoutName) : null;
    const master = layoutName ? xml(files, Object.values(relations(files, layoutName)).find((r) => r.type === 'slideMaster')?.target) : null;
    const inherited = (key) => {
      for (const source of [layout, master]) {
        const match = source && all(source, 'p:sp').find((s) => {
          const other = placeholder(s);
          return other && (other === key || other.split(':')[0] === key.split(':')[0]);
        });
        const found = match && frame(match);
        if (found) return found;
      }
      return null;
    };

    const tree = xml(files, name);
    let stacked = 0;
    for (const shape of all(tree, '*').filter((n) => ['p:sp', 'p:pic', 'p:graphicFrame'].includes(n.nodeName))) {
      const key = placeholder(shape);
      const box = frame(shape) || (key && inherited(key)) || [width * 0.06, height * (0.08 + 0.2 * stacked++), width * 0.88, height * 0.18];
      const el = element('div', 'shape');
      Object.assign(el.style, { left: percent(box[0], width), top: percent(box[1], height), width: percent(box[2], width), height: percent(box[3], height) });
      const blip = all(shape, 'a:blip')[0];
      const source = blip && own[blip.getAttribute('r:embed')];
      if (source) {
        const img = element('img');
        img.src = picture(files, source.target);
        el.append(img);
      } else if (shape.nodeName === 'p:graphicFrame') {
        const grid = element('table');
        for (const tr of all(shape, 'a:tr')) {
          const row = element('tr');
          row.append(...all(tr, 'a:tc').map((tc) => element('td', '', all(tc, 'a:t').map((n) => n.textContent).join(''))));
          grid.append(row);
        }
        el.append(grid);
      } else {
        const title = /title/i.test(key);
        for (const paragraph of all(shape, 'a:p')) {
          const line = element('p');
          line.style.textAlign = { ctr: 'center', r: 'right' }[all(paragraph, 'a:pPr')[0]?.getAttribute('algn')] || '';
          for (const run of all(paragraph, 'a:r')) {
            const style = all(run, 'a:rPr')[0];
            const span = element('span', '', all(run, 'a:t')[0]?.textContent || '');
            span.style.fontSize = points(Number(style?.getAttribute('sz')) / 100 || (title ? 36 : 18));
            if (style?.getAttribute('b') === '1' || title) span.style.fontWeight = '600';
            line.append(span);
          }
          el.append(line);
        }
      }
      slide.append(el);
    }
  });
}

function openDocument(page, files) {
  const content = xml(files, 'content.xml');
  if (!content) throw new Error(t('unsupported'));
  const body = sheet(page);
  const walk = (node, into) => {
    for (const child of node.childNodes) {
      if (child.nodeType === 3) {
        into.append(child.textContent);
        continue;
      }
      const tags = { 'text:p': 'p', 'text:h': 'h3', 'text:list': 'ul', 'text:list-item': 'li', 'table:table': 'table', 'table:table-row': 'tr', 'table:table-cell': 'td', 'draw:page': 'section' };
      if (child.nodeName === 'text:s' || child.nodeName === 'text:tab') into.append(' ');
      else if (child.nodeName === 'text:line-break') into.append(element('br'));
      else if (child.nodeName === 'draw:image') {
        const img = element('img');
        img.src = picture(files, child.getAttribute('xlink:href') || '');
        into.append(img);
      } else if (tags[child.nodeName]) {
        const el = element(tags[child.nodeName]);
        into.append(el);
        walk(child, el);
      } else walk(child, into);
    }
  };
  walk(all(content, 'office:body')[0], body);
}

// richText keeps the words of an RTF file and drops its formatting.
function richText(source) {
  const skip = /^(fonttbl|colortbl|stylesheet|info|pict|object|header|footer|themedata|datastore|\*)/;
  const code = /windows-125\d/;
  const decoder = new TextDecoder(/\\ansicpg936/.test(source) ? 'gbk' : code.exec(source)?.[0] || 'windows-1252');
  let out = '';
  let pending = [];
  const flush = () => {
    if (pending.length) out += decoder.decode(new Uint8Array(pending));
    pending = [];
  };
  const stack = [];
  let hidden = false;
  const tokens = /\\'([0-9a-fA-F]{2})|\\([a-zA-Z]+)(-?\d+)? ?|\\([^a-zA-Z])|([{}])|([^\\{}\r\n]+)/g;
  for (let m; (m = tokens.exec(source));) {
    const [, hex, word, arg, symbol, brace, text] = m;
    if (hex) {
      if (!hidden) pending.push(parseInt(hex, 16));
      continue;
    }
    flush();
    if (brace === '{') stack.push(hidden);
    else if (brace === '}') hidden = stack.pop() || false;
    else if (symbol === '*') hidden = true;
    else if (word && skip.test(word)) hidden = true;
    else if (hidden) continue;
    else if (word === 'par' || word === 'line' || symbol === '\n' || symbol === '\r') out += '\n';
    else if (word === 'tab' || word === 'cell') out += '\t';
    else if (word === 'row') out += '\n';
    else if (word === 'u') {
      out += String.fromCharCode((Number(arg) + 65536) % 65536);
      // The character after \u is a fallback for older readers.
      if (source[tokens.lastIndex] === '?') tokens.lastIndex += 1;
      else if (source.startsWith("\\'", tokens.lastIndex)) tokens.lastIndex += 4;
    } else if (symbol === '\\' || symbol === '{' || symbol === '}') out += symbol;
    else if (text) out += text;
  }
  flush();
  return out;
}

// Chapters show in a frame that runs no scripts.
function book(page, files) {
  const container = xml(files, 'META-INF/container.xml');
  const root = container && all(container, 'rootfile')[0]?.getAttribute('full-path');
  const manifest = root && xml(files, root);
  if (!manifest) throw new Error(t('unsupported'));
  const resolve = (from, path) => decodeURIComponent(new URL(path, `zip:///${from}`).pathname.slice(1));
  const items = new Map(all(manifest, 'item').map((i) => [i.getAttribute('id'), resolve(root, i.getAttribute('href'))]));
  const chapters = all(manifest, 'itemref').map((r) => items.get(r.getAttribute('idref'))).filter((n) => files[n]);
  if (!chapters.length) throw new Error(t('empty'));
  const view = element('iframe', 'chapter');
  view.sandbox = '';
  page.append(view);
  let current = 0;
  const label = element('span', 'label');
  const open = (index) => {
    current = Math.min(chapters.length - 1, Math.max(0, index));
    const name = chapters[current];
    const doc = new DOMParser().parseFromString(strFromU8(files[name]), 'text/html');
    for (const img of doc.querySelectorAll('img[src]')) img.setAttribute('src', picture(files, resolve(name, img.getAttribute('src'))));
    view.srcdoc = `<style>body{font:16px/1.7 serif;margin:24px;background:#fff;color:#111}img{max-width:100%}</style>${doc.body.innerHTML}`;
    label.textContent = `${current + 1} / ${chapters.length}`;
  };
  button('←', () => open(current - 1));
  document.getElementById('tools').append(label);
  button('→', () => open(current + 1));
  open(0);
}
