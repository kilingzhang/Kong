// A .blend file keeps a small picture of its scene near the start. Blender
// itself is the only full reader of the format, so that picture is what shows.
import { Decompress } from 'fzstd';
import { t, ready } from './shell.js';
import { present } from './texture.js';

// Enough to hold the thumbnail, which sits in the first blocks.
const headBytes = 4 << 20;

export async function show(ctx) {
  const response = await fetch(ctx.url, { headers: { Range: `bytes=0-${headBytes - 1}` } });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  let bytes = await readHead(response.body, headBytes);
  if (bytes[0] === 0x1f && bytes[1] === 0x8b) {
    const stream = new Blob([bytes]).stream().pipeThrough(new DecompressionStream('gzip'));
    bytes = await readHead(stream, headBytes);
  } else if (bytes[0] === 0x28 && bytes[1] === 0xb5 && bytes[2] === 0x2f && bytes[3] === 0xfd) {
    bytes = unzstd(bytes);
  }
  const image = thumbnail(bytes);
  if (!image) throw new Error(t('noThumbnail'));
  present(ctx, image);
  ready();
}

// readHead collects up to limit bytes. A compressed file cut at the limit
// ends in an error, after everything before it came through.
async function readHead(stream, limit) {
  const reader = stream.getReader();
  const chunks = [];
  let length = 0;
  try {
    while (length < limit) {
      const { done, value } = await reader.read();
      if (done) break;
      chunks.push(value);
      length += value.length;
    }
  } catch (error) {
    if (!length) throw error;
  }
  reader.cancel().catch(() => {});
  return join(chunks, length);
}

function join(chunks, length) {
  const out = new Uint8Array(length);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.length;
  }
  return out;
}

function unzstd(bytes) {
  const chunks = [];
  let length = 0;
  const stream = new Decompress((chunk) => {
    chunks.push(chunk.slice());
    length += chunk.length;
  });
  try {
    for (let at = 0; at < bytes.length && length < headBytes; at += 1 << 16) {
      stream.push(bytes.subarray(at, at + (1 << 16)));
    }
  } catch (error) {
    if (!length) throw error;
  }
  return join(chunks, length);
}

function thumbnail(bytes) {
  const ascii = (from, to) => String.fromCharCode(...bytes.subarray(from, to));
  if (ascii(0, 7) !== 'BLENDER') throw new Error(t('unsupported'));
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  // Blender 5 writes "BLENDER17-01v0500" and wider block headers.
  const modern = ascii(7, 9) === '17';
  const little = modern ? bytes[12] === 0x76 : bytes[8] === 0x76;
  const pointer = modern || bytes[7] === 0x2d ? 8 : 4;
  const headerSize = modern ? 32 : 16 + pointer;
  let at = modern ? 17 : 12;
  while (at + headerSize <= bytes.length) {
    const code = ascii(at, at + 4);
    const length = modern ? Number(view.getBigInt64(at + 16, little)) : view.getInt32(at + 4, little);
    const data = at + headerSize;
    if (code === 'TEST') {
      const width = view.getInt32(data, little);
      const height = view.getInt32(data + 4, little);
      const row = width * 4;
      if (width <= 0 || height <= 0 || width > 1024 || height > 1024 || data + 8 + row * height > bytes.length) return null;
      const pixels = new Uint8Array(row * height);
      // Stored bottom row first.
      for (let y = 0; y < height; y++) {
        const from = data + 8 + (height - 1 - y) * row;
        pixels.set(bytes.subarray(from, from + row), y * row);
      }
      return { width, height, data: pixels, format: `Blender ${ascii(modern ? 13 : 9, modern ? 17 : 12)}` };
    }
    if (code === 'ENDB' || length < 0) return null;
    at = data + length;
  }
  return null;
}
