// Data and machine learning files: tables where the file holds rows, and the
// header where it holds weights.
import { parquetMetadataAsync, parquetReadObjects, parquetSchema } from 'hyparquet';
import { compressors } from 'hyparquet-compressors';
import { unzipSync } from 'fflate';
import { t, progress, ready, fetchBuffer, element, button, showInfo, toggleInfo } from './shell.js';
import { table, bytes } from './table.js';

const rowLimit = 1000;

export async function show(ctx) {
  const holder = element('div', 'column');
  ctx.stage.append(holder);
  switch (ctx.ext) {
    case 'parquet':
      await parquet(ctx, holder);
      break;
    case 'npy':
      array(ctx, holder, new Uint8Array(await fetchBuffer(ctx.url)));
      break;
    case 'npz':
      archiveOfArrays(ctx, holder, new Uint8Array(await fetchBuffer(ctx.url)));
      break;
    case 'safetensors':
      await safetensors(ctx, holder);
      break;
    case 'gguf':
      await gguf(ctx, holder);
      break;
    default:
      throw new Error(t('unsupported'));
  }
  ready();
}

// slice reads part of the file, so a large one is never loaded whole.
async function slice(ctx, start, end) {
  const response = await fetch(ctx.url, { headers: { Range: `bytes=${start}-${end - 1}` } });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  const buffer = await response.arrayBuffer();
  return response.status === 206 ? buffer : buffer.slice(start, end);
}

const plain = (value) => JSON.stringify(value, (_, v) => (typeof v === 'bigint' ? v.toString() : v));
const cell = (value) => {
  if (value === null || value === undefined) return '';
  if (value instanceof Date) return value.toISOString();
  return typeof value === 'object' ? plain(value) : String(value);
};

async function parquet(ctx, holder) {
  const file = { byteLength: ctx.size, slice: (start, end = ctx.size) => slice(ctx, start, end) };
  const metadata = await parquetMetadataAsync(file);
  const columns = parquetSchema(metadata).children.map((c) => c.element.name);
  const rows = await parquetReadObjects({ file, metadata, compressors, rowStart: 0, rowEnd: Math.min(rowLimit, Number(metadata.num_rows)) });
  table(holder, { columns: ['', ...columns], rows: rows.map((row, i) => [i + 1, ...columns.map((c) => cell(row[c]))]) });
  summary(ctx, [[t('rows'), Number(metadata.num_rows).toLocaleString()], [t('columns'), String(columns.length)]]);
}

function summary(ctx, rows) {
  showInfo(rows);
  toggleInfo();
  button(t('info'), toggleInfo);
}

const numberTypes = { f4: Float32Array, f8: Float64Array, i1: Int8Array, i2: Int16Array, i4: Int32Array, i8: BigInt64Array, u1: Uint8Array, u2: Uint16Array, u4: Uint32Array, u8: BigUint64Array, b1: Uint8Array };

function parseArray(data) {
  if (data[0] !== 0x93 || String.fromCharCode(...data.subarray(1, 6)) !== 'NUMPY') throw new Error(t('unsupported'));
  const view = new DataView(data.buffer, data.byteOffset);
  const long = data[6] > 1;
  const length = long ? view.getUint32(8, true) : view.getUint16(8, true);
  const start = (long ? 12 : 10) + length;
  const header = new TextDecoder().decode(data.subarray(start - length, start));
  const type = /'descr':\s*'([^']+)'/.exec(header)?.[1] || '';
  const shape = (/'shape':\s*\(([^)]*)\)/.exec(header)?.[1] || '').split(',').map((s) => s.trim()).filter(Boolean).map(Number);
  const Kind = type[0] !== '>' && numberTypes[type.slice(1)];
  let values = null;
  if (Kind) {
    const count = Math.min(Math.floor((data.length - start) / Kind.BYTES_PER_ELEMENT), rowLimit * 64);
    values = new Kind(data.slice(start, start + count * Kind.BYTES_PER_ELEMENT).buffer);
  }
  return { type, shape, values };
}

function showArray(holder, { shape, values }) {
  holder.replaceChildren();
  if (!values) {
    holder.append(element('p', 'note', t('noText')));
    return;
  }
  const width = shape.length > 1 ? Math.min(64, shape.slice(1).reduce((a, b) => a * b, 1)) : 1;
  const stride = shape.length > 1 ? shape.slice(1).reduce((a, b) => a * b, 1) : 1;
  const count = Math.min(rowLimit, shape[0] ?? 1);
  const rows = [];
  for (let i = 0; i < count && i * stride < values.length; i++) {
    rows.push([i, ...Array.from(values.subarray(i * stride, i * stride + width), String)]);
  }
  table(holder, { columns: ['', ...Array.from({ length: width }, (_, i) => i)], rows });
}

function array(ctx, holder, data) {
  const parsed = parseArray(data);
  showArray(holder, parsed);
  summary(ctx, [[t('type'), parsed.type], [t('shape'), parsed.shape.join(' × ') || '1']]);
}

function archiveOfArrays(ctx, holder, data) {
  const files = unzipSync(data);
  const names = Object.keys(files);
  const open = (name) => {
    const parsed = parseArray(files[name]);
    showArray(holder, parsed);
    showInfo([[t('type'), parsed.type], [t('shape'), parsed.shape.join(' × ') || '1']]);
    toggleInfo();
  };
  const tabs = names.map((name, i) => button(name.replace(/\.npy$/, ''), () => {
    tabs.forEach((tab, j) => tab.classList.toggle('on', i === j));
    open(name);
  }, i === 0));
  button(t('info'), toggleInfo);
  open(names[0]);
}

async function safetensors(ctx, holder) {
  const length = Number(new DataView(await slice(ctx, 0, 8)).getBigUint64(0, true));
  if (!(length > 0 && length < 100 << 20)) throw new Error(t('unsupported'));
  const header = JSON.parse(new TextDecoder().decode(await slice(ctx, 8, 8 + length)));
  delete header.__metadata__;
  const rows = Object.entries(header).map(([name, info]) => [name, info.dtype, info.shape.join(' × '), bytes(info.data_offsets[1] - info.data_offsets[0])]);
  table(holder, { columns: [t('name'), t('type'), t('shape'), t('size')], rows });
  const parameters = Object.values(header).reduce((sum, info) => sum + info.shape.reduce((a, b) => a * b, 1), 0);
  summary(ctx, [['Tensors', rows.length.toLocaleString()], ['Parameters', parameters.toLocaleString()]]);
}

// The key and value pairs at the start of a GGUF model.
async function gguf(ctx, holder) {
  const view = new DataView(await slice(ctx, 0, Math.min(ctx.size, 16 << 20)));
  if (view.getUint32(0, true) !== 0x46554747) throw new Error(t('unsupported'));
  const tensors = Number(view.getBigUint64(8, true));
  const count = Number(view.getBigUint64(16, true));
  let at = 24;
  const number = (size, read) => {
    const value = view[read](at, true);
    at += size;
    return value;
  };
  const text = () => {
    const length = Number(number(8, 'getBigUint64'));
    const out = new TextDecoder().decode(new Uint8Array(view.buffer, at, length));
    at += length;
    return out;
  };
  const readers = [[1, 'getUint8'], [1, 'getInt8'], [2, 'getUint16'], [2, 'getInt16'], [4, 'getUint32'], [4, 'getInt32'], [4, 'getFloat32'], [1, 'getUint8'], null, null, [8, 'getBigUint64'], [8, 'getBigInt64'], [8, 'getFloat64']];
  const value = (type) => {
    if (type === 8) return text();
    if (type === 9) {
      const inner = number(4, 'getUint32');
      const length = Number(number(8, 'getBigUint64'));
      const first = [];
      for (let i = 0; i < length; i++) {
        const item = value(inner);
        if (i < 8) first.push(item);
      }
      return `[${length}] ${first.join(', ')}${length > 8 ? '…' : ''}`;
    }
    return number(...readers[type]);
  };
  const rows = [];
  try {
    for (let i = 0; i < count; i++) {
      const key = text();
      rows.push([key, String(value(number(4, 'getUint32'))).slice(0, 400)]);
    }
  } catch (error) {
    // The list runs past what was read: show what did fit.
    if (!rows.length) throw error;
  }
  table(holder, { columns: [t('name'), t('value')], rows });
  progress(1);
  summary(ctx, [['Tensors', tensors.toLocaleString()]]);
}
