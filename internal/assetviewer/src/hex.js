// The view for any other file: what its first bytes say it is, and the bytes.
import { t, ready, element, button, showInfo, toggleInfo } from './shell.js';
import { bytes as size } from './table.js';

const page = 4096;

const signatures = [
  ['4d5a', 'Windows program or library (PE)'],
  ['7f454c46', 'Linux or console program (ELF)'],
  ['cffaedfe', 'Apple program or library (Mach-O)'],
  ['cafebabe', 'Java class or Mach-O universal binary'],
  ['0061736d', 'WebAssembly module'],
  ['c1832a9e', 'Unreal Engine package'],
  ['556e697479', 'Unity asset bundle'],
  ['474450 43', 'Godot resource pack'],
  ['52535243', 'Godot resource'],
  ['424b4844', 'Wwise sound bank'],
  ['46534235', 'FMOD sound bank'],
  ['4d534346', 'Cabinet archive'],
  ['4d6963726f736f667420432f432b2b', 'Microsoft debug database (PDB)'],
  ['d0cf11e0', 'Legacy Office or Windows Installer file'],
  ['25504446', 'PDF'],
  ['89504e47', 'PNG picture'],
  ['ffd8ff', 'JPEG picture'],
  ['504b0304', 'Zip based file'],
  ['1f8b', 'Gzip data'],
  ['28b52ffd', 'Zstandard data'],
  ['53514c69746520', 'SQLite database'],
  ['4b444d56', 'VMware disk'],
  ['3082', 'DER certificate or key'],
];

export async function show(ctx) {
  const view = element('div', 'column');
  const dump = element('pre', 'hex fill scroll');
  view.append(dump);
  ctx.stage.append(view);
  const label = element('span', 'label');
  let start = 0;

  const read = async (from) => {
    const response = await fetch(ctx.url, { headers: { Range: `bytes=${from}-${from + page - 1}` } });
    if (response.status === 416) return new Uint8Array();
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    if (response.status === 206) return new Uint8Array(await response.arrayBuffer()).subarray(0, page);
    // The whole file came back: take only the first page of it.
    const reader = response.body.getReader();
    const { value } = await reader.read();
    reader.cancel().catch(() => {});
    return (value || new Uint8Array()).subarray(0, page);
  };

  const render = async (from) => {
    start = Math.max(0, Math.min(from, Math.floor(Math.max(0, ctx.size - 1) / page) * page));
    const data = await read(start);
    const lines = [];
    for (let at = 0; at < data.length; at += 16) {
      const row = [...data.subarray(at, at + 16)];
      const hex = row.map((b) => b.toString(16).padStart(2, '0'));
      const text = row.map((b) => (b >= 32 && b < 127 ? String.fromCharCode(b) : '·')).join('');
      lines.push(`${(start + at).toString(16).padStart(8, '0')}  ${hex.slice(0, 8).join(' ').padEnd(23)}  ${hex.slice(8).join(' ').padEnd(23)}  ${text}`);
    }
    dump.textContent = lines.join('\n');
    dump.scrollTop = 0;
    label.textContent = `${size(start)} – ${size(start + data.length)} / ${size(ctx.size)}`;
    return data;
  };

  const first = await render(0);
  const head = [...first.subarray(0, 32)].map((b) => b.toString(16).padStart(2, '0')).join('');
  const match = signatures.find(([magic]) => head.startsWith(magic.replaceAll(' ', '')));
  const rows = [[t('size'), size(ctx.size)]];
  if (match) rows.unshift([t('type'), match[1]]);
  showInfo(rows);
  // The card would cover the bytes, so the button brings it up.
  toggleInfo();
  if (match) view.prepend(element('div', 'title', match[1]));
  button('←', () => render(start - page));
  button('→', () => render(start + page));
  document.getElementById('tools').append(label);
  button(t('info'), toggleInfo);
  ready();
}
