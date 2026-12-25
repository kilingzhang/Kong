// Google Calendar through the interface its own pages use, with the page's
// session and API key. It only reads.
(async function calendar(cmd, arg, opt) {
  if (!(await google(opt.account))) return { signedOut: true };
  const key = (document.documentElement.innerHTML.match(/AIza[0-9A-Za-z_-]{35}/) || [])[0];
  if (!key) return { error: 'Calendar did not finish loading. Try again, or use it in your browser.' };
  let signedOut = false;
  const call = async (path, params, body) => {
    const u = new URL('https://clients6.google.com/calendar/v3/' + path);
    for (const [k, v] of Object.entries(params || {})) if (v !== undefined && v !== '') u.searchParams.set(k, v);
    u.searchParams.set('key', key);
    const headers = await google(opt.account);
    if (body) headers['Content-Type'] = 'application/json';
    const r = await fetch(u, { method: body ? 'POST' : 'GET', headers, body: body && JSON.stringify(body), credentials: 'include' });
    const got = await r.json().catch(() => ({}));
    if (r.status === 401) signedOut = true;
    if (!r.ok) throw new Error('Calendar error ' + r.status + ': ' + ((got.error && got.error.message) || '').slice(0, 300));
    return got;
  };
  // A day without a time is a day where the user is. Until takes in all of it.
  const moment = (text, until) => {
    const day = /^(\d{4})-(\d{2})-(\d{2})$/.exec(text);
    const at = day ? new Date(+day[1], day[2] - 1, +day[3] + (until ? 1 : 0)) : new Date(text);
    if (isNaN(at)) throw new Error(text + ' is not a time. Use 2026-12-31 or 2026-12-31T09:00:00+08:00.');
    return at;
  };
  const span = () => {
    const from = opt.from ? moment(opt.from, false) : new Date();
    const to = opt.to ? moment(opt.to, true) : new Date(from.getTime() + 7 * 86400e3);
    if (to <= from) throw new Error('to has to be after from');
    return { timeMin: from.toISOString(), timeMax: to.toISOString() };
  };
  const calendars = async () => {
    const out = [];
    for (let pageToken = '', pages = 0; pages < 10; pages++) {
      const r = await call('users/me/calendarList', { maxResults: 250, pageToken });
      out.push(...(r.items || []));
      if (!(pageToken = r.nextPageToken)) break;
    }
    return out.map((c) => ({ id: c.id, name: c.summaryOverride || c.summary, main: c.primary, shown: c.selected || c.primary || undefined, access: c.accessRole }));
  };
  const plain = (html) => (html || '').replace(/<br\s*\/?>|<\/p>/gi, '\n').replace(/<[^>]+>/g, '').trim().slice(0, 2000) || undefined;
  const row = (e, name) => {
    const allDay = Boolean(e.start && e.start.date);
    const mine = (e.attendees || []).find((g) => g.self);
    // The end of a whole day is the day after, which reads like one too many.
    const last = allDay && new Date(Date.parse(e.end.date) - 86400e3).toISOString().slice(0, 10);
    return {
      title: e.summary || '(no title)', calendar: name,
      start: allDay ? e.start.date : e.start.dateTime, end: allDay ? last : e.end.dateTime, all_day: allDay || undefined,
      where: e.location, call: e.hangoutLink, my_answer: mine && mine.responseStatus,
      organizer: e.organizer && !e.organizer.self ? e.organizer.displayName || e.organizer.email : undefined,
      guests: (e.attendees || []).filter((g) => !g.self && !g.resource).map((g) => (g.displayName ? g.displayName + ' <' + g.email + '>' : g.email) + ': ' + g.responseStatus),
      repeats: e.recurringEventId ? true : undefined, tentative: e.status === 'tentative' || undefined,
      notes: plain(e.description), link: e.htmlLink,
    };
  };
  try {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (cmd === 'calendars') return { value: { calendars: await calendars() } };
    if (cmd === 'events') {
      const all = await calendars();
      const from = arg ? all.filter((c) => c.id === arg || c.name === arg) : all.filter((c) => c.shown && c.access !== 'freeBusyReader');
      if (!from.length) return { error: 'There is no such calendar. list_calendars names them.' };
      const limit = opt.limit || 50, when = span();
      let more = false;
      const missing = [];
      const lists = await Promise.all(from.map(async (c) => {
        try {
          const r = await call('calendars/' + encodeURIComponent(c.id) + '/events', { ...when, singleEvents: true, orderBy: 'startTime', q: opt.query, maxResults: limit });
          more = more || Boolean(r.nextPageToken);
          return (r.items || []).filter((e) => e.start && e.end).map((e) => ({ at: e.start.date ? moment(e.start.date, false).getTime() : Date.parse(e.start.dateTime), row: row(e, c.name) }));
        } catch (err) {
          missing.push(c.name + ': ' + err.message);
          return [];
        }
      }));
      if (signedOut) return { signedOut };
      if (missing.length === from.length) return { error: missing[0] };
      const events = lists.flat().sort((a, b) => a.at - b.at);
      const note = more || events.length > limit ? 'There are more events than these. Ask for a shorter time.' : undefined;
      return { value: { zone, events: events.slice(0, limit).map((e) => e.row), note, missing: missing.length ? missing : undefined } };
    }
    if (cmd === 'busy') {
      const people = opt.people && opt.people.length ? opt.people : ['primary'];
      const r = await call('freeBusy', {}, { ...span(), timeZone: zone, items: people.map((id) => ({ id })) });
      const busy = Object.entries(r.calendars || {}).map(([who, c]) => (c.errors ? { who, unknown: 'Their calendar is not shared with the user.' } : { who, busy: c.busy }));
      return { value: { zone, people: busy } };
    }
  } catch (err) {
    return signedOut ? { signedOut } : { error: err.message };
  }
  return { error: 'unknown command ' + cmd };
})
