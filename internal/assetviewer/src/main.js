// Kong's offline asset viewer. The host opens
// index.html?file=<relative path>&kind=<kind>&size=<bytes>&cfg=<json> from the
// same origin that serves the project files, so a model finds the textures and
// buffers next to it. Each kind loads only the code it needs.
import { setup, fail } from './shell.js';

const views = {
  model: () => import('./model.js'),
  cad: () => import('./cad.js'),
  texture: () => import('./texture.js'),
  font: () => import('./font.js'),
  blend: () => import('./blend.js'),
  archive: () => import('./archive.js'),
  document: () => import('./document.js'),
  sheet: () => import('./sheet.js'),
  data: () => import('./data.js'),
  midi: () => import('./midi.js'),
  hex: () => import('./hex.js'),
};

const query = new URLSearchParams(location.search);
const context = setup(query);

// An error in a frame stops the drawing loop: say so instead of freezing.
window.addEventListener('error', (event) => { if (event.error) fail(event.error); });
window.addEventListener('unhandledrejection', (event) => fail(event.reason));

views[query.get('kind')]()
  .then((view) => view.show(context))
  .catch(fail);
