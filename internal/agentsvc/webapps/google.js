// What Google's own pages send to its interfaces: a proof of the sign-in made
// from the page's cookie. Undefined when the browser is not signed in.
//
// Adapted from Alma (github.com/yetone/alma, MIT, see third_party/alma/LICENSE).
(async function google(account) {
  const sapisid = (document.cookie.match(/(?:^|; )SAPISID=([^;]+)/) || [])[1];
  if (!sapisid) return undefined;
  const ts = Math.floor(Date.now() / 1000);
  const sum = await crypto.subtle.digest('SHA-1', new TextEncoder().encode(ts + ' ' + sapisid + ' ' + location.origin));
  const hex = [...new Uint8Array(sum)].map((b) => b.toString(16).padStart(2, '0')).join('');
  return { Authorization: 'SAPISIDHASH ' + ts + '_' + hex, 'X-Goog-AuthUser': String(account) };
})
