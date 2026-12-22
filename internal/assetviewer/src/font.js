import { t, ready, fetchBuffer, element } from './shell.js';

export async function show(ctx) {
  const face = new FontFace('asset', await fetchBuffer(ctx.url));
  await face.load();
  document.fonts.add(face);

  const page = element('div', 'specimen');
  const input = element('textarea');
  input.rows = 2;
  input.value = t('sample');
  const lines = [14, 20, 32, 48, 72].map((size) => {
    const line = element('div', 'line');
    const text = element('div');
    text.style.font = `${size}px asset`;
    line.append(element('small', '', `${size} px`), text);
    return { line, text };
  });
  const update = () => lines.forEach(({ text }) => { text.textContent = input.value; });
  input.addEventListener('input', update);
  update();

  const glyphs = element('div', 'glyphs');
  glyphs.style.fontFamily = 'asset';
  for (let code = 0x21; code <= 0x7e; code++) glyphs.append(element('span', '', String.fromCharCode(code)));

  page.append(input, ...lines.map(({ line }) => line), glyphs);
  ctx.stage.append(page);
  ready();
}
