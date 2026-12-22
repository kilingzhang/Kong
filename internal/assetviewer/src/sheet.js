import * as XLSX from 'xlsx';
import { t, progress, ready, fetchBuffer, control, element, button } from './shell.js';
import { table } from './table.js';

const rowLimit = 100000;

export async function show(ctx) {
  const buffer = await fetchBuffer(ctx.url);
  progress(1, t('parsing'));
  let book;
  try {
    book = XLSX.read(buffer, { dense: true, sheetRows: rowLimit });
  } catch (error) {
    // A Numbers file this cannot read still carries a picture of itself.
    if (ctx.ext !== 'numbers') throw error;
    const { showPreviewPicture } = await import('./document.js');
    return showPreviewPicture(ctx, buffer);
  }
  const holder = element('div', 'column');
  ctx.stage.append(holder);
  const open = (name) => {
    const rows = XLSX.utils.sheet_to_json(book.Sheets[name], { header: 1, raw: false, defval: '' });
    const width = rows.reduce((max, row) => Math.max(max, row.length), 0);
    const columns = ['', ...Array.from({ length: width }, (_, i) => XLSX.utils.encode_col(i))];
    holder.replaceChildren();
    table(holder, { columns, rows: rows.map((row, i) => [i + 1, ...row]) });
    if (rows.length >= rowLimit) holder.append(element('p', 'note', t('partial')));
  };
  const tabs = book.SheetNames.map((name, i) => button(name, () => {
    tabs.forEach((tab, j) => tab.classList.toggle('on', i === j));
    open(name);
  }, i === 0));
  open(book.SheetNames[0]);
  ready();
}
