// Lists what an archive holds, and opens the text and pictures inside it.
import { Archive } from 'libarchive.js';
import { t, progress, ready, fetchBuffer, button, element } from './shell.js';
import { table, bytes } from './table.js';

const pictures = { png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', gif: 'image/gif', webp: 'image/webp', svg: 'image/svg+xml', bmp: 'image/bmp', ico: 'image/x-icon' };
const textLimit = 1 << 20;

export async function show(ctx) {
  const buffer = await fetchBuffer(ctx.url);
  progress(1, t('parsing'));
  let entries;
  if (ctx.ext === 'gz' && !/\.tar\.gz$/i.test(ctx.name)) {
    const data = await new Response(new Blob([buffer]).stream().pipeThrough(new DecompressionStream('gzip'))).blob();
    entries = [{ path: ctx.name.slice(0, -3), size: data.size, read: async () => data }];
  } else {
    Archive.init({ workerUrl: new URL('archive/worker-bundle.js', import.meta.url).href });
    const archive = await Archive.open(new File([buffer], ctx.name));
    entries = (await archive.getFilesArray()).map(({ file, path }) => ({
      path: path + file.name,
      size: file.size,
      read: () => file.extract(),
    }));
    if (ctx.ext === 'unitypackage') entries = await unityAssets(entries);
  }
  list(ctx, entries.sort((a, b) => a.path.localeCompare(b.path)));
  ready();
}

// A Unity package stores each asset in a folder named by its id, with the
// project path in a file beside it.
async function unityAssets(entries) {
  const folders = new Map();
  for (const entry of entries) {
    const [folder, name] = entry.path.replace(/^\.\//, '').split('/');
    if (!folders.has(folder)) folders.set(folder, {});
    folders.get(folder)[name] = entry;
  }
  const assets = [];
  for (const files of folders.values()) {
    if (!files.pathname) continue;
    const path = (await (await files.pathname.read()).text()).split('\n')[0];
    assets.push({ path, size: files.asset ? files.asset.size : 0, read: files.asset && files.asset.read });
  }
  return assets.length ? assets : entries;
}

function list(ctx, entries) {
  const pane = element('div', 'column');
  const search = element('input', 'search');
  search.type = 'search';
  search.placeholder = t('search');
  const holder = element('div', 'fill');
  pane.append(search, holder);
  ctx.stage.append(pane);
  const summary = element('span', 'label', `${entries.length.toLocaleString()} ${t('files')} · ${bytes(entries.reduce((sum, e) => sum + e.size, 0))}`);
  document.getElementById('tools').append(summary);

  let shown = entries;
  const render = () => {
    holder.replaceChildren();
    table(holder, {
      columns: [t('name'), t('size')],
      rows: shown.map((e) => [e.path, bytes(e.size)]),
      onOpen: (i) => open(ctx, pane, shown[i]),
    });
  };
  search.addEventListener('input', () => {
    const needle = search.value.toLowerCase();
    shown = entries.filter((e) => e.path.toLowerCase().includes(needle));
    render();
  });
  render();
}

async function open(ctx, pane, entry) {
  if (!entry.read) return;
  const view = element('div', 'column over');
  const ext = entry.path.split('.').pop().toLowerCase();
  const body = element('div', 'fill scroll');
  const back = button(`← ${t('back')}`, () => {
    view.remove();
    back.remove();
  });
  view.append(element('div', 'title', entry.path), body);
  ctx.stage.append(view);
  const data = await entry.read();
  if (pictures[ext]) {
    const img = element('img');
    img.src = URL.createObjectURL(new Blob([data], { type: pictures[ext] }));
    body.append(img);
    return;
  }
  const head = new Uint8Array(await data.slice(0, textLimit).arrayBuffer());
  if (head.subarray(0, 8192).includes(0)) {
    body.append(element('p', 'note', t('noText')));
    return;
  }
  body.append(element('pre', '', new TextDecoder().decode(head)));
  if (data.size > textLimit) body.append(element('p', 'note', t('partial')));
}
