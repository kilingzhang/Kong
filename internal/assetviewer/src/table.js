// A table that draws only the rows in view, for sheets, data and archives.
import { element } from './shell.js';

const rowHeight = 24;

// Han, kana and hangul take about twice the room of a Latin letter.
const units = (value) => String(value).length + (String(value).match(/[\u2e80-\u9fff\uac00-\ud7af\uff00-\uff60]/g)?.length || 0);

export function table(host, { columns, rows, onOpen }) {
  const scroller = element('div', 'grid');
  const sizer = element('div', 'sizer');
  const head = element('div', 'row head');
  const body = element('div', 'rows');
  const widths = columns.map((column, i) => {
    let longest = units(column);
    for (let r = 0; r < Math.min(rows.length, 200); r++) longest = Math.max(longest, units(rows[r][i] ?? ''));
    return Math.min(360, Math.max(48, longest * 7 + 18));
  });
  const template = widths.map((w) => `${w}px`).join(' ');
  head.style.gridTemplateColumns = template;
  head.append(...columns.map((column) => element('span', '', String(column))));
  sizer.style.height = `${rows.length * rowHeight}px`;
  sizer.style.width = `${widths.reduce((a, b) => a + b, 0)}px`;
  sizer.append(body);
  scroller.append(head, sizer);
  host.append(scroller);

  const draw = () => {
    const first = Math.max(0, Math.floor(scroller.scrollTop / rowHeight) - 10);
    const last = Math.min(rows.length, first + Math.ceil((scroller.clientHeight || 600) / rowHeight) + 20);
    body.style.transform = `translateY(${first * rowHeight}px)`;
    body.replaceChildren(...rows.slice(first, last).map((cells, offset) => {
      const row = element('div', onOpen ? 'row link' : 'row');
      row.style.gridTemplateColumns = template;
      row.append(...columns.map((_, i) => {
        const text = String(cells[i] ?? '');
        const cell = element('span', '', text);
        cell.title = text;
        return cell;
      }));
      if (onOpen) row.addEventListener('click', () => onOpen(first + offset));
      return row;
    }));
  };
  scroller.addEventListener('scroll', draw);
  new ResizeObserver(draw).observe(scroller);
  draw();
  return scroller;
}

export function bytes(n) {
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1 << 20)).toFixed(1)} MB`;
}
