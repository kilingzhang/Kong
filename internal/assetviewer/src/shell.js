// The page around every viewer: theme, strings, loading state, toolbar and
// the information card.
const stage = document.getElementById('stage');
const tools = document.getElementById('tools');
const info = document.getElementById('info');
const status = document.getElementById('status');

let strings = {};

export function t(key) {
  return strings[key] || key;
}

export function setup(query) {
  const config = JSON.parse(query.get('cfg') || '{}');
  strings = config.strings || {};
  for (const [name, value] of Object.entries(config.colors || {})) {
    document.documentElement.style.setProperty(`--${name}`, value);
  }
  document.documentElement.style.colorScheme = config.dark ? 'dark' : 'light';

  const file = query.get('file') || '';
  const name = file.split('/').pop();
  const dot = name.lastIndexOf('.');
  progress(0);
  return {
    stage,
    name,
    ext: dot >= 0 ? name.slice(dot + 1).toLowerCase() : '',
    // The project file, relative to the origin root.
    url: new URL('/' + file.split('/').map(encodeURIComponent).join('/'), location.href).href,
    size: Number(query.get('size')) || 0,
    dark: !!config.dark,
  };
}

export function progress(fraction, text) {
  status.hidden = false;
  status.classList.remove('error');
  status.querySelector('i').style.width = `${Math.round(Math.min(1, fraction) * 100)}%`;
  status.querySelector('p').textContent = text || t('loading');
}

export function ready() {
  status.hidden = true;
}

export function fail(error) {
  status.hidden = false;
  status.classList.add('error');
  const detail = error && error.message ? error.message : String(error || '');
  status.querySelector('p').textContent = `${t('failed')}\n${detail}`;
}

export async function fetchBuffer(url) {
  const response = await fetch(url);
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  const total = Number(response.headers.get('Content-Length')) || 0;
  if (!response.body || !total) return response.arrayBuffer();
  const out = new Uint8Array(total);
  const reader = response.body.getReader();
  let offset = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    if (offset + value.length > total) throw new Error('size changed while reading');
    out.set(value, offset);
    offset += value.length;
    progress(offset / total);
  }
  if (offset !== total) throw new Error('incomplete download');
  return out.buffer;
}

export function button(label, onClick, on) {
  const el = document.createElement('button');
  el.type = 'button';
  el.textContent = label;
  if (on !== undefined) el.classList.toggle('on', on);
  el.addEventListener('click', () => onClick(el));
  tools.append(el);
  return el;
}

export function toggle(label, initial, apply) {
  let value = initial;
  return button(label, (el) => {
    value = !value;
    el.classList.toggle('on', value);
    apply(value);
  }, initial);
}

export function control(el) {
  tools.append(el);
  return el;
}

export function element(tag, className, text) {
  const el = document.createElement(tag);
  if (className) el.className = className;
  if (text !== undefined) el.textContent = text;
  return el;
}

export function showInfo(rows, notes = []) {
  info.replaceChildren();
  const list = document.createElement('dl');
  for (const [key, value] of rows) {
    list.append(element('dt', '', key), element('dd', '', value));
  }
  info.append(list);
  for (const note of notes) info.append(element('p', '', note));
  info.hidden = false;
}

export function toggleInfo() {
  info.hidden = !info.hidden;
}
