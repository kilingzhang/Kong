// A spreadsheet as its plain web view shows it: every tab, and the cells with
// the numbers and dates as the user sees them.
(async function sheets(cmd, arg, opt) {
  const text = (literal) => JSON.parse('"' + literal.replace(/\\x([0-9a-f]{2})/gi, '\\u00$1').replace(/\\'/g, "'") + '"');
  const tabs = [...document.documentElement.innerHTML.matchAll(/items\.push\(\{name: "((?:[^"\\]|\\.)*)", pageUrl: "(?:[^"\\]|\\.)*", gid: "(\d+)"/g)].map((m) => ({ name: text(m[1]), gid: m[2] }));
  if (!tabs.length) return { error: 'This account cannot open the spreadsheet, or there is none with this ID. Look for it with find_spreadsheets.' };
  const tab = opt.tab ? tabs.find((t) => t.name === opt.tab || t.gid === opt.tab) : tabs[0];
  const names = tabs.map((t) => t.name);
  if (!tab) return { error: 'There is no such tab. It has: ' + names.join(', ') };
  const r = await fetch(location.pathname.replace(/\/htmlview.*$/, '') + '/htmlview/sheet?headers=true&gid=' + tab.gid, { credentials: 'include' });
  if (!r.ok) return { error: 'Sheets error ' + r.status + ' for the tab ' + tab.name };
  // The page takes markup only from a policy.
  const markup = window.trustedTypes ? trustedTypes.createPolicy('kong-sheet', { createHTML: (s) => s }) : { createHTML: (s) => s };
  const table = new DOMParser().parseFromString(markup.createHTML(await r.text()), 'text/html').querySelector('table.waffle');
  const title = document.querySelector('#doc-title .name');
  // With one tab the title carries its name.
  const called = title ? title.textContent : '';
  const value = { title: tabs.length === 1 && called.endsWith(' : ' + tab.name) ? called.slice(0, -tab.name.length - 3) : called, tabs: names, tab: tab.name };
  if (!table) return { value: { ...value, rows: [], note: 'This tab has no cells, such as one with only a chart.' } };
  value.columns = [...table.querySelectorAll('thead th[id]')].map((th) => th.textContent.trim());
  const cell = (td) => {
    const box = td.querySelector('use');
    if (box && /checked/i.test(box.getAttribute('href') || box.getAttribute('xlink:href') || '')) return /unchecked/i.test(box.getAttribute('href') || box.getAttribute('xlink:href')) ? 'FALSE' : 'TRUE';
    for (const br of td.querySelectorAll('br')) br.replaceWith('\n');
    return td.textContent.trim();
  };
  // A merged cell stands at its first place, and the rest of it is empty.
  const taken = {};
  const rows = [];
  let line = 0;
  for (const tr of table.querySelectorAll('tbody tr')) {
    const number = parseInt((tr.querySelector('th') || {}).textContent, 10);
    if (!number) continue; // the line below frozen rows
    const cells = [];
    let column = 0;
    for (const td of tr.querySelectorAll('td:not(.freezebar-cell)')) {
      while (taken[line + ':' + column]) cells[column++] = '';
      cells[column] = cell(td);
      for (let y = 0; y < td.rowSpan; y++) for (let x = 0; x < td.colSpan; x++) taken[line + y + ':' + (column + x)] = true;
      column++;
    }
    line++;
    const whole = Array.from(cells, (c) => c || '');
    while (whole.length && !whole[whole.length - 1]) whole.pop();
    if (whole.length) rows.push({ row: number, cells: whole });
  }
  const from = rows.filter((r) => r.row >= (opt.first_row || 1)), limit = opt.limit || 200;
  value.rows = from.slice(0, limit);
  if (from.length > limit) value.next_row = from[limit].row;
  return { value };
})
