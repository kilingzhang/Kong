// Google Drive through the page of drive.google.com the user is signed in to:
// with the page's own session and API key, so there is no OAuth client and no
// token to keep. It only reads.
//
// Adapted from Alma (github.com/yetone/alma, MIT, see third_party/alma/LICENSE).
(async function drive(cmd, arg, opt) {
  const account = (location.pathname.match(/\/u\/(\d+)\//) || [])[1] || '0';
  if (!(await google(account))) return { signedOut: true };
  const call = async (key, path, params) => {
    const u = new URL('https://clients6.google.com/drive/v3/' + path);
    for (const [k, v] of Object.entries(params || {})) if (v !== undefined && v !== '') u.searchParams.set(k, v);
    u.searchParams.set('key', key);
    const r = await fetch(u, { headers: await google(account), credentials: 'include' });
    const text = await r.text();
    let body = {};
    try { body = JSON.parse(text); } catch (e) { /* an exported file */ }
    return { ok: r.ok, status: r.status, text, body };
  };
  const failed = (r) => ({ error: 'Drive error ' + r.status + ': ' + ((r.body.error && r.body.error.message) || JSON.stringify(r.body)).slice(0, 300) });
  // The page has several API keys, and only some may use the Drive API.
  let key = window.kongDriveKey;
  for (let tries = 0; !key && tries < 6; tries++) {
    if (tries) await new Promise((done) => setTimeout(done, 1000));
    for (const k of new Set(document.documentElement.innerHTML.match(/AIza[0-9A-Za-z_-]{35}/g) || [])) {
      if ((await call(k, 'about', { fields: 'user' })).ok) {
        key = window.kongDriveKey = k;
        break;
      }
    }
  }
  if (!key) return { error: 'Drive accepts none of the keys of its page. Reload the page and try again, or use Drive in your browser.' };

  const FILE = 'id,name,mimeType,size,modifiedTime,parents,webViewLink,trashed,resourceKey';
  const all = { supportsAllDrives: true, includeItemsFromAllDrives: true };
  const esc = (s) => String(s).replace(/\\/g, '\\\\').replace(/'/g, "\\'");
  const row = (f) => ({ id: f.id, name: f.name, type: (f.mimeType || '').replace('application/vnd.google-apps.', 'google-'), size: f.size ? +f.size : undefined, modified: f.modifiedTime, parents: f.parents, link: f.webViewLink });
  const list = async (q, orderBy) => {
    const r = await call(key, 'files', { ...all, q, orderBy, pageSize: opt.limit || 50, pageToken: opt.page, corpora: 'allDrives', fields: 'nextPageToken,files(' + FILE + ')' });
    return r.ok ? { value: { files: (r.body.files || []).map(row), next_page: r.body.nextPageToken } } : failed(r);
  };
  const EXPORTS = {
    'application/vnd.google-apps.document': ['document', 'md'],
    'application/vnd.google-apps.spreadsheet': ['spreadsheets', 'xlsx'],
    'application/vnd.google-apps.presentation': ['presentation', 'pptx'],
    'application/vnd.google-apps.drawing': ['drawings', 'png'],
  };
  const download = (f) => {
    const own = EXPORTS[f.mimeType];
    const format = own && encodeURIComponent(opt.format || own[1]);
    if (own && own[0] === 'drawings') return 'https://docs.google.com/drawings/u/' + account + '/d/' + f.id + '/export/' + format;
    if (own) return 'https://docs.google.com/' + own[0] + '/u/' + account + '/d/' + f.id + '/export?format=' + format;
    if (f.mimeType.startsWith('application/vnd.google-apps.')) return undefined; // a folder or a form has no file
    return 'https://drive.usercontent.google.com/download?id=' + f.id + '&export=download&confirm=t&authuser=' + account + (f.resourceKey ? '&resourcekey=' + encodeURIComponent(f.resourceKey) : '');
  };
  switch (cmd) {
    case 'list':
      return list("'" + esc(arg || 'root') + "' in parents and trashed = false", 'folder,name');
    case 'search':
      return list((opt.name_only ? 'name' : 'fullText') + " contains '" + esc(arg) + "' and trashed = false" + (opt.type ? " and mimeType = '" + esc(opt.type) + "'" : ''), opt.name_only ? 'modifiedTime desc' : '');
    case 'recent':
      return list('trashed = false', 'recency desc');
    case 'query':
      return list(arg, opt.order_by);
    case 'info': {
      const r = await call(key, 'files/' + encodeURIComponent(arg), { supportsAllDrives: true, fields: FILE + ',shortcutDetails' });
      if (!r.ok) return failed(r);
      const f = r.body;
      if (f.shortcutDetails && !opt.followed) return drive(cmd, f.shortcutDetails.targetId, { ...opt, followed: true });
      return { value: { ...row(f), download: download(f) } };
    }
    case 'text': {
      const path = 'files/' + encodeURIComponent(arg);
      const r = await call(key, path, { supportsAllDrives: true, fields: FILE + ',shortcutDetails' });
      if (!r.ok) return failed(r);
      const f = r.body;
      if (f.shortcutDetails && !opt.followed) return drive(cmd, f.shortcutDetails.targetId, { ...opt, followed: true });
      if (f.mimeType !== 'application/vnd.google-apps.document') return { error: f.name + ' is not a Google document. Read it with download_file of Google Drive.' };
      const doc = await call(key, path + '/export', { mimeType: 'text/markdown' });
      if (!doc.ok) return { error: failed(doc).error + '. download_file of Google Drive may still get it.' };
      // Pictures come as long lines of data, which say nothing here.
      const text = doc.text.replace(/<?data:image\/[^\s>)]+>?/g, 'picture');
      return { value: { title: f.name, modified: f.modifiedTime, link: f.webViewLink, text } };
    }
    case 'changes': {
      if (!arg) {
        const r = await call(key, 'changes/startPageToken', { supportsAllDrives: true });
        return r.ok ? { value: { changes: [], token: r.body.startPageToken } } : failed(r);
      }
      const out = [];
      for (let token = arg, pages = 0; ; pages++) {
        const r = await call(key, 'changes', { ...all, pageToken: token, pageSize: 1000, fields: 'nextPageToken,newStartPageToken,changes(fileId,removed,file(' + FILE + '))' });
        if (!r.ok) return failed(r);
        for (const c of r.body.changes || []) out.push(c.removed || !c.file ? { id: c.fileId, removed: true } : { ...row(c.file), removed: c.file.trashed || undefined });
        token = r.body.newStartPageToken || r.body.nextPageToken;
        if (r.body.newStartPageToken || !token || pages > 20) return { value: { changes: out, token } };
      }
    }
  }
  return { error: 'unknown command ' + cmd };
})
