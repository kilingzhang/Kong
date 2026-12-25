// Gmail as its page shows it: the conversations of a list, and one
// conversation message by message with who wrote each.
//
// The conversation part is adapted from Alma (github.com/yetone/alma, MIT, see
// third_party/alma/LICENSE).
(async function gmail(cmd, arg, opt) {
  // The address of the account stands in the title: "… - me@gmail.com - Gmail".
  const me = () => (document.title.match(/[\w.+-]+@[\w.-]+/g) || ['']).pop().toLowerCase();
  const shown = (el) => el.getClientRects().length > 0;
  const text = (el) => (el ? el.innerText.replace(/\s+/g, ' ').trim() : '');
  const each = (selector) => [...document.querySelectorAll(selector)].filter(shown);
  // Gmail builds a view piece by piece: it counts once it stayed the same.
  const settled = async (read, empty) => {
    let last = '', same = 0;
    for (let i = 0; i < 48; i++) {
      await new Promise((done) => setTimeout(done, 250));
      const now = read();
      const print = JSON.stringify(now);
      same = print === last ? same + 1 : 0;
      last = print;
      if (same >= (now.length ? 3 : 8) && (now.length || empty())) return now;
    }
    return read();
  };

  if (cmd === 'find') {
    const rows = () => each('tr.zA').map((r) => {
      const mark = r.querySelector('[data-legacy-thread-id]');
      const people = [...r.querySelectorAll('.yW span[email]')].map((s) => {
        const email = s.getAttribute('email').toLowerCase();
        return email === me() ? 'ME (the user)' : (s.getAttribute('name') || text(s)) + ' <' + email + '>';
      });
      const date = r.querySelector('td.xW span[title]');
      return {
        thread_id: mark ? mark.getAttribute('data-legacy-thread-id') : '',
        people: [...new Set(people)],
        subject: text(r.querySelector('.bog')),
        begins: text(r.querySelector('.y2')).replace(/^[-–—\s]+/, ''),
        date: date ? date.getAttribute('title') : '',
        unread: r.classList.contains('zE') || undefined,
      };
    }).filter((r) => r.thread_id);
    const found = await settled(rows, () => each('div[role=main]').length > 0);
    if (!found.length && !each('div[role=main]').length) return { error: 'Gmail did not finish loading. Try again, or use it in your browser.' };
    return { value: { me: me(), threads: found.slice(0, opt.limit || 25), more: found.length > (opt.limit || 25) || undefined } };
  }

  if (cmd === 'read') {
    const max = 6000;
    const messages = () => {
      const seen = new Set();
      return each('div.adn, div.kv').map((m) => {
        const s = m.querySelector('span.gD[email]');
        if (!s) return null;
        const email = s.getAttribute('email').toLowerCase();
        const at = m.querySelector('span.g3');
        const date = at ? at.getAttribute('title') || '' : '';
        if (seen.has(email + date)) return null;
        seen.add(email + date);
        const whole = m.querySelector('div.a3s');
        const words = whole ? whole.innerText : text(m.querySelector('.iA, .y2'));
        // What came before stands in the message it answers.
        const own = words.split(/\n[^\n]{0,80}于\s?\d{4}年[^\n]*写道|\nOn [^\n]{5,200}wrote:/)[0].trim();
        return {
          from: email === me() ? 'ME (the user)' : (s.getAttribute('name') || '') + ' <' + email + '>',
          date,
          text: own.slice(0, max),
          cut: own.length > max || !whole || undefined,
          files: [...new Set([...m.querySelectorAll('span.aV3')].map(text).filter(Boolean))],
        };
      }).filter(Boolean);
    };
    const found = await settled(messages, () => false);
    if (!found.length) return { error: 'Gmail shows no conversation with this ID. Look for it again with find_threads.' };
    const title = each('h2.hP')[0];
    // Gmail folds the middle of a long conversation and shows how many it hid.
    const folded = each('span.adx').reduce((n, s) => n + (parseInt(text(s), 10) || 0), 0);
    const note = folded ? folded + ' messages in the middle are folded and not in this list. When they matter, open this page in your browser and click the number.' : undefined;
    return { value: { me: me(), subject: text(title), messages: found, note } };
  }
  return { error: 'unknown command ' + cmd };
})
