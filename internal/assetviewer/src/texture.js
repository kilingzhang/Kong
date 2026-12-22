import * as THREE from 'three';
import { TGALoader } from 'three/addons/loaders/TGALoader.js';
import { HDRLoader } from 'three/addons/loaders/HDRLoader.js';
import { EXRLoader } from 'three/addons/loaders/EXRLoader.js';
import { DDSLoader } from 'three/addons/loaders/DDSLoader.js';
import { KTXLoader } from 'three/addons/loaders/KTXLoader.js';
import { KTX2Loader } from 'three/addons/loaders/KTX2Loader.js';
import { readPsd } from 'ag-psd';
import { t, progress, ready, fetchBuffer, button, control, element, showInfo, toggleInfo } from './shell.js';

const maxPixels = 8192 * 8192;

export async function show(ctx) {
  const buffer = await fetchBuffer(ctx.url);
  progress(1, t('parsing'));
  const image = await decode(ctx.ext, buffer);
  present(ctx, image);
  ready();
}

// decode returns { width, height, data, hdr, format }: top-down RGBA, bytes
// for ordinary pictures and linear floats for high dynamic range ones.
async function decode(ext, buffer) {
  switch (ext) {
    case 'ico':
    case 'cur':
    case 'avif':
    case 'heic':
    case 'heif':
      return decodeNative(buffer, ext);
    case 'icns':
      return decodeICNS(buffer);
    case 'pbm':
    case 'pgm':
    case 'ppm':
    case 'pnm':
      return decodePNM(new Uint8Array(buffer));
    case 'pcx':
      return decodePCX(new Uint8Array(buffer));
    case 'tga':
      return { ...dataImage(new TGALoader().parse(buffer), false), format: 'TGA' };
    case 'hdr':
      return { ...dataImage(new HDRLoader().setDataType(THREE.FloatType).parse(buffer), false), hdr: true, format: 'Radiance HDR' };
    case 'exr':
      return { ...dataImage(new EXRLoader().setDataType(THREE.FloatType).parse(buffer), true), hdr: true, format: 'OpenEXR' };
    case 'qoi':
      return decodeQOI(new Uint8Array(buffer));
    case 'psd':
    case 'psb':
      return decodePSD(buffer);
    case 'dds':
      return decodeGPU(new DDSLoader().parse(buffer, false), 'DDS');
    case 'ktx':
      return decodeGPU(new KTXLoader().parse(buffer, false), 'KTX');
    case 'ktx2': {
      const renderer = new THREE.WebGLRenderer();
      const loader = new KTX2Loader()
        .setTranscoderPath(new URL('basis/', import.meta.url).href)
        .detectSupport(renderer);
      const texture = await new Promise((resolve, reject) => loader.parse(buffer, resolve, reject));
      return readTexture(renderer, texture, 'KTX2');
    }
    default:
      throw new Error(t('unsupported'));
  }
}

// decodeNative hands the picture to the system's own decoders. HEIC needs one
// that Apple devices have and most others lack.
async function decodeNative(buffer, ext) {
  const types = { ico: 'image/x-icon', cur: 'image/x-icon', avif: 'image/avif', heic: 'image/heic', heif: 'image/heif', png: 'image/png' };
  const url = URL.createObjectURL(new Blob([buffer], { type: types[ext] }));
  const img = new Image();
  img.src = url;
  try {
    await img.decode();
  } catch {
    throw new Error(t('noCodec'));
  } finally {
    URL.revokeObjectURL(url);
  }
  const { naturalWidth: width, naturalHeight: height } = img;
  checkSize(width, height);
  const canvas = new OffscreenCanvas(width, height);
  const painter = canvas.getContext('2d');
  painter.drawImage(img, 0, 0);
  return { width, height, data: painter.getImageData(0, 0, width, height).data, format: ext.toUpperCase(), transparent: true };
}

// An icns file is a list of pictures; the largest PNG one is shown.
async function decodeICNS(buffer) {
  const view = new DataView(buffer);
  let best = null;
  for (let at = 8; at + 8 <= view.byteLength;) {
    const length = view.getUint32(at + 4);
    if (length < 8) break;
    const body = new Uint8Array(buffer, at + 8, Math.min(length - 8, view.byteLength - at - 8));
    if (body[0] === 0x89 && body[1] === 0x50 && (!best || body.length > best.length)) best = body;
    at += length;
  }
  if (!best) throw new Error(t('unsupported'));
  return { ...(await decodeNative(best.slice(), 'png')), format: 'ICNS' };
}

function decodePNM(bytes) {
  let at = 0;
  const token = () => {
    for (;;) {
      while (at < bytes.length && bytes[at] <= 32) at++;
      if (bytes[at] !== 35) break;
      while (at < bytes.length && bytes[at] !== 10) at++;
    }
    let out = '';
    while (at < bytes.length && bytes[at] > 32) out += String.fromCharCode(bytes[at++]);
    return out;
  };
  const magic = token();
  const type = Number(magic[1]);
  if (magic[0] !== 'P' || !(type >= 1 && type <= 6)) throw new Error(t('unsupported'));
  const width = Number(token());
  const height = Number(token());
  checkSize(width, height);
  const bitmap = type === 1 || type === 4;
  const max = bitmap ? 1 : Number(token());
  const channels = type === 3 || type === 6 ? 3 : 1;
  const data = new Uint8Array(width * height * 4);
  if (type > 3) at++;
  const sample = (x, y, c) => {
    if (type === 4) return 1 - ((bytes[at + y * Math.ceil(width / 8) + (x >> 3)] >> (7 - (x % 8))) & 1);
    if (type > 3) {
      const step = max > 255 ? 2 : 1;
      return bytes[at + ((y * width + x) * channels + c) * step];
    }
    if (type === 1) {
      while (bytes[at] !== 48 && bytes[at] !== 49 && at < bytes.length) at++;
      return 49 - bytes[at++];
    }
    return Number(token());
  };
  const scale = 255 / (max > 255 && type > 3 ? 255 : max);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const d = (y * width + x) * 4;
      for (let c = 0; c < channels; c++) data[d + c] = sample(x, y, c) * scale;
      if (channels === 1) data[d + 1] = data[d + 2] = data[d];
      data[d + 3] = 255;
    }
  }
  return { width, height, data, format: magic };
}

function decodePCX(bytes) {
  const view = new DataView(bytes.buffer);
  if (bytes[0] !== 10) throw new Error(t('unsupported'));
  const depth = bytes[3];
  const planes = bytes[65];
  const width = view.getUint16(8, true) - view.getUint16(4, true) + 1;
  const height = view.getUint16(10, true) - view.getUint16(6, true) + 1;
  const stride = view.getUint16(66, true);
  checkSize(width, height);
  if (depth !== 8 || (planes !== 1 && planes !== 3 && planes !== 4)) throw new Error(t('unsupported'));
  const raw = new Uint8Array(stride * planes * height);
  for (let at = 128, out = 0; out < raw.length;) {
    if (at >= bytes.length) throw new Error(t('truncated'));
    let value = bytes[at++];
    let run = 1;
    if (value >= 192) {
      run = value - 192;
      value = bytes[at++];
    }
    raw.fill(value, out, out + run);
    out += run;
  }
  const palette = bytes.length >= 897 && bytes[bytes.length - 769] === 12 ? bytes.subarray(bytes.length - 768) : null;
  const data = new Uint8Array(width * height * 4);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const row = y * stride * planes + x;
      const d = (y * width + x) * 4;
      if (planes === 1) {
        const i = raw[row];
        data[d] = palette ? palette[i * 3] : i;
        data[d + 1] = palette ? palette[i * 3 + 1] : i;
        data[d + 2] = palette ? palette[i * 3 + 2] : i;
        data[d + 3] = 255;
      } else {
        for (let c = 0; c < 4; c++) data[d + c] = c < planes ? raw[row + c * stride] : 255;
      }
    }
  }
  return { width, height, data, format: 'PCX' };
}

function dataImage({ width, height, data }, bottomUp) {
  checkSize(width, height);
  const channels = data.length / (width * height);
  if (channels === 4 && !bottomUp) return { width, height, data };
  const out = new data.constructor(width * height * 4);
  const opaque = data instanceof Float32Array ? 1 : 255;
  for (let y = 0; y < height; y++) {
    const from = (bottomUp ? height - 1 - y : y) * width;
    for (let x = 0; x < width; x++) {
      const s = (from + x) * channels;
      const d = (y * width + x) * 4;
      out[d] = data[s];
      out[d + 1] = channels > 2 ? data[s + 1] : data[s];
      out[d + 2] = channels > 2 ? data[s + 2] : data[s];
      out[d + 3] = channels === 4 ? data[s + 3] : channels === 2 ? data[s + 1] : opaque;
    }
  }
  return { width, height, data: out };
}

function checkSize(width, height) {
  if (!(width > 0 && height > 0) || width * height > maxPixels) throw new Error(t('tooLarge'));
}

// decodeGPU lets the graphics card unpack block compressed formats.
function decodeGPU(parsed, format) {
  checkSize(parsed.width, parsed.height);
  // The first entry is the largest level of the first face.
  const top = parsed.mipmaps[0];
  if (parsed.format === THREE.RGBAFormat) return { ...dataImage(top, false), format };
  const texture = new THREE.CompressedTexture([top], parsed.width, parsed.height, parsed.format);
  texture.minFilter = THREE.LinearFilter;
  texture.needsUpdate = true;
  return readTexture(new THREE.WebGLRenderer(), texture, format);
}

function readTexture(renderer, texture, format) {
  const width = texture.image.width;
  const height = texture.image.height;
  checkSize(width, height);
  const target = new THREE.WebGLRenderTarget(width, height);
  const material = new THREE.ShaderMaterial({
    uniforms: { map: { value: texture } },
    // The first row read back is the picture's first row.
    vertexShader: 'varying vec2 vUv; void main() { vUv = uv; gl_Position = vec4(position.xy, 0.0, 1.0); }',
    fragmentShader: 'uniform sampler2D map; varying vec2 vUv; void main() { gl_FragColor = linearToOutputTexel(texture2D(map, vUv)); }',
  });
  target.texture.colorSpace = texture.colorSpace;
  const scene = new THREE.Scene();
  scene.add(new THREE.Mesh(new THREE.PlaneGeometry(2, 2), material));
  renderer.setRenderTarget(target);
  renderer.render(scene, new THREE.Camera());
  const data = new Uint8Array(width * height * 4);
  renderer.readRenderTargetPixels(target, 0, 0, width, height, data);
  const failed = renderer.getContext().getError() !== 0;
  renderer.dispose();
  renderer.forceContextLoss();
  if (failed) throw new Error(t('gpuFormat'));
  return { width, height, data, format };
}

function decodePSD(buffer) {
  const psd = readPsd(buffer, { skipLayerImageData: true, skipThumbnail: true, skipLinkedFilesData: true, useImageData: true });
  if (!psd.imageData) throw new Error(t('noComposite'));
  const { width, height } = psd;
  checkSize(width, height);
  let { data } = psd.imageData;
  if (data instanceof Uint16Array) data = Uint8Array.from(data, (v) => v >> 8);
  else if (data instanceof Float32Array) data = Uint8Array.from(data, (v) => Math.round(Math.min(1, Math.max(0, v)) * 255));
  const layers = countLayers(psd.children);
  return { width, height, data, format: 'PSD', layers, transparent: true };
}

function countLayers(children) {
  return (children || []).reduce((sum, layer) => sum + (layer.children ? countLayers(layer.children) : 1), 0);
}

function decodeQOI(bytes) {
  const view = new DataView(bytes.buffer);
  if (view.getUint32(0) !== 0x716f6966) throw new Error(t('unsupported'));
  const width = view.getUint32(4);
  const height = view.getUint32(8);
  checkSize(width, height);
  const data = new Uint8Array(width * height * 4);
  const seen = new Uint8Array(64 * 4);
  let r = 0, g = 0, b = 0, a = 255, p = 14, run = 0;
  for (let d = 0; d < data.length; d += 4) {
    if (run > 0) {
      run -= 1;
    } else {
      if (p >= bytes.length) throw new Error(t('truncated'));
      const op = bytes[p++];
      if (op === 0xfe || op === 0xff) {
        r = bytes[p++]; g = bytes[p++]; b = bytes[p++];
        if (op === 0xff) a = bytes[p++];
      } else if (op >> 6 === 0) {
        const i = op * 4;
        r = seen[i]; g = seen[i + 1]; b = seen[i + 2]; a = seen[i + 3];
      } else if (op >> 6 === 1) {
        r = (r + ((op >> 4) & 3) - 2) & 255;
        g = (g + ((op >> 2) & 3) - 2) & 255;
        b = (b + (op & 3) - 2) & 255;
      } else if (op >> 6 === 2) {
        const next = bytes[p++];
        const dg = (op & 63) - 32;
        r = (r + dg - 8 + (next >> 4)) & 255;
        g = (g + dg) & 255;
        b = (b + dg - 8 + (next & 15)) & 255;
      } else {
        run = op & 63;
      }
      const i = ((r * 3 + g * 5 + b * 7 + a * 11) % 64) * 4;
      seen[i] = r; seen[i + 1] = g; seen[i + 2] = b; seen[i + 3] = a;
    }
    data[d] = r; data[d + 1] = g; data[d + 2] = b; data[d + 3] = a;
  }
  return { width, height, data, format: 'QOI', transparent: true };
}

// present draws the picture with zoom, pan, channel and exposure controls.
export function present(ctx, image) {
  const { width, height } = image;
  const canvas = element('canvas', 'picture');
  canvas.width = width;
  canvas.height = height;
  const painter = canvas.getContext('2d');
  const pixels = painter.createImageData(width, height);
  ctx.stage.append(canvas);

  // Icons and layered pictures use alpha as transparency; engine textures
  // often pack other data there, so they start without it.
  let channel = image.transparent ? 'rgba' : 'rgb';
  let exposure = 0;
  const paint = () => {
    const out = pixels.data;
    const source = image.data;
    const only = { r: 0, g: 1, b: 2, a: 3 }[channel];
    const gain = Math.pow(2, exposure);
    for (let i = 0; i < out.length; i += 4) {
      for (let c = 0; c < 4; c++) {
        let v = source[i + c];
        if (image.hdr) {
          if (c < 3) {
            const lit = Math.max(0, v * gain);
            v = Math.pow(lit / (1 + lit), 1 / 2.2) * 255;
          } else {
            v *= 255;
          }
        }
        out[i + c] = v;
      }
      if (only !== undefined) {
        out[i] = out[i + 1] = out[i + 2] = out[i + only];
        out[i + 3] = 255;
      } else if (channel === 'rgb') {
        out[i + 3] = 255;
      }
    }
    painter.putImageData(pixels, 0, 0);
  };
  paint();

  let scale = 1, x = 0, y = 0, fitted = true;
  const place = () => {
    canvas.style.transform = `translate(${x}px, ${y}px) scale(${scale})`;
    canvas.classList.toggle('pixels', scale >= 2);
  };
  const centre = (next) => {
    scale = next;
    x = (ctx.stage.clientWidth - width * scale) / 2;
    y = (ctx.stage.clientHeight - height * scale) / 2;
    place();
  };
  const fit = () => {
    fitted = true;
    centre(Math.min((ctx.stage.clientWidth - 24) / width, (ctx.stage.clientHeight - 24) / height, 8));
  };
  const zoom = (factor, at, down) => {
    fitted = false;
    const next = Math.min(64, Math.max(0.02, scale * factor));
    x = at - ((at - x) * next) / scale;
    y = down - ((down - y) * next) / scale;
    scale = next;
    place();
  };
  new ResizeObserver(() => (fitted ? fit() : place())).observe(ctx.stage);
  fit();

  ctx.stage.addEventListener('wheel', (event) => {
    event.preventDefault();
    const box = ctx.stage.getBoundingClientRect();
    zoom(Math.exp(-event.deltaY / 300), event.clientX - box.left, event.clientY - box.top);
  }, { passive: false });
  const pointers = new Map();
  ctx.stage.addEventListener('pointerdown', (event) => {
    ctx.stage.setPointerCapture(event.pointerId);
    pointers.set(event.pointerId, event);
  });
  const release = (event) => pointers.delete(event.pointerId);
  ctx.stage.addEventListener('pointerup', release);
  ctx.stage.addEventListener('pointercancel', release);
  ctx.stage.addEventListener('pointermove', (event) => {
    const last = pointers.get(event.pointerId);
    if (!last) return;
    pointers.set(event.pointerId, event);
    const other = [...pointers.values()].find((p) => p.pointerId !== event.pointerId);
    if (other) {
      const before = Math.hypot(last.clientX - other.clientX, last.clientY - other.clientY);
      const after = Math.hypot(event.clientX - other.clientX, event.clientY - other.clientY);
      const box = ctx.stage.getBoundingClientRect();
      if (before > 0) zoom(after / before, (event.clientX + other.clientX) / 2 - box.left, (event.clientY + other.clientY) / 2 - box.top);
      return;
    }
    fitted = false;
    x += event.clientX - last.clientX;
    y += event.clientY - last.clientY;
    place();
  });

  const rows = [[t('format'), image.format], [t('size'), `${width} × ${height}`]];
  if (image.layers) rows.push([t('layers'), String(image.layers)]);
  showInfo(rows);
  if (ctx.stage.clientWidth < 420) toggleInfo();

  button(t('fit'), fit);
  button('1:1', () => { fitted = false; centre(1); });
  const channels = ['rgba', 'rgb', 'r', 'g', 'b', 'a'].map((name) => button(name.toUpperCase(), () => {
    channel = name;
    channels.forEach((el) => el.classList.toggle('on', el.textContent === name.toUpperCase()));
    paint();
  }, name === channel));
  if (image.hdr) {
    control(element('span', 'label', t('exposure')));
    const slider = element('input');
    slider.type = 'range';
    slider.min = '-8';
    slider.max = '8';
    slider.step = '0.25';
    slider.value = '0';
    slider.addEventListener('input', () => { exposure = Number(slider.value); paint(); });
    control(slider);
  }
  button(t('info'), toggleInfo);
}
